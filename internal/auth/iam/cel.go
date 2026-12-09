package iam

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/ext"
	"github.com/nais/api/internal/slug"
)

const (
	MaxCELExpressionBytes = 2048
	MaxCELASTNodes        = 128
	MaxCELASTDepth        = 20
	MaxCELRuntimeCost     = 1000
	MaxTargetLabels       = 64
	maxProgramCacheSize   = 1024
)

var (
	ErrInvalidCondition = errors.New("invalid CEL condition")
	ErrEvaluationFailed = errors.New("policy condition evaluation failed")
)

type celResourceV1 struct {
	Team        string            `cel:"team"`
	Environment string            `cel:"environment"`
	Kind        string            `cel:"kind"`
	Name        string            `cel:"name"`
	Labels      map[string]string `cel:"labels"`
}

type compiledCondition struct {
	source     string
	program    cel.Program
	usesLabels bool
}

var (
	celEnvOnce sync.Once
	celEnv     *cel.Env
	celEnvErr  error

	programCacheMu sync.RWMutex
	programCache   = make(map[string]*compiledCondition, 64)
)

func getCELEnv() (*cel.Env, error) {
	celEnvOnce.Do(func() {
		celEnv, celEnvErr = cel.NewEnv(
			ext.NativeTypes(
				ext.ParseStructTags(true),
				reflect.TypeFor[celResourceV1](),
			),
			cel.Variable("resource", cel.ObjectType("iam.celResourceV1")),
			cel.ParserExpressionSizeLimit(MaxCELExpressionBytes),
			cel.ParserRecursionLimit(MaxCELASTDepth),
		)
	})
	return celEnv, celEnvErr
}

func ValidateCondition(expr string) error {
	_, err := compileCondition(expr)
	return err
}

func getOrCompileCondition(expr string) (*compiledCondition, error) {
	programCacheMu.RLock()
	cached, ok := programCache[expr]
	programCacheMu.RUnlock()
	if ok {
		return cached, nil
	}

	compiled, err := compileCondition(expr)
	if err != nil {
		return nil, err
	}

	programCacheMu.Lock()
	if len(programCache) >= maxProgramCacheSize {
		clear(programCache)
	}
	programCache[expr] = compiled
	programCacheMu.Unlock()

	return compiled, nil
}

func compileCondition(expr string) (*compiledCondition, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: condition expression must not be empty", ErrInvalidCondition)
	}
	if len(expr) > MaxCELExpressionBytes {
		return nil, fmt.Errorf("%w: condition exceeds maximum size of %d bytes", ErrInvalidCondition, MaxCELExpressionBytes)
	}

	env, err := getCELEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: initialize CEL environment: %w", ErrEvaluationFailed, err)
	}

	parsedAst, issues := env.Compile(trimmed)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCondition, issues.Err())
	}

	if !reflect.DeepEqual(parsedAst.OutputType(), cel.BoolType) {
		return nil, fmt.Errorf("%w: condition must evaluate to bool, got %s", ErrInvalidCondition, parsedAst.OutputType())
	}

	var stats astStats
	inspectAST(parsedAst.NativeRep().Expr(), 1, &stats)
	if stats.nodes > MaxCELASTNodes {
		return nil, fmt.Errorf("%w: condition AST complexity (%d nodes) exceeds limit (%d)", ErrInvalidCondition, stats.nodes, MaxCELASTNodes)
	}
	if stats.maxDepth > MaxCELASTDepth {
		return nil, fmt.Errorf("%w: condition AST nesting depth (%d) exceeds limit (%d)", ErrInvalidCondition, stats.maxDepth, MaxCELASTDepth)
	}

	prog, err := env.Program(
		parsedAst,
		cel.EvalOptions(cel.OptPartialEval),
		cel.CostLimit(MaxCELRuntimeCost),
		cel.InterruptCheckFrequency(10),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: build CEL program: %w", ErrInvalidCondition, err)
	}

	return &compiledCondition{
		source:     trimmed,
		program:    prog,
		usesLabels: stats.usesLabels,
	}, nil
}

type astStats struct {
	nodes      int
	maxDepth   int
	usesLabels bool
}

func inspectAST(e celast.Expr, depth int, stats *astStats) {
	if e == nil || e.Kind() == celast.UnspecifiedExprKind {
		return
	}
	stats.nodes++
	if depth > stats.maxDepth {
		stats.maxDepth = depth
	}

	switch e.Kind() {
	case celast.SelectKind:
		sel := e.AsSelect()
		if sel.FieldName() == "labels" && sel.Operand() != nil && sel.Operand().Kind() == celast.IdentKind && sel.Operand().AsIdent() == "resource" {
			stats.usesLabels = true
		}
		inspectAST(sel.Operand(), depth+1, stats)
	case celast.CallKind:
		call := e.AsCall()
		if call.IsMemberFunction() {
			inspectAST(call.Target(), depth+1, stats)
		}
		for _, arg := range call.Args() {
			inspectAST(arg, depth+1, stats)
		}
	case celast.ListKind:
		for _, el := range e.AsList().Elements() {
			inspectAST(el, depth+1, stats)
		}
	case celast.MapKind:
		for _, entry := range e.AsMap().Entries() {
			if entry.Kind() == celast.MapEntryKind {
				me := entry.AsMapEntry()
				inspectAST(me.Key(), depth+1, stats)
				inspectAST(me.Value(), depth+1, stats)
			}
		}
	case celast.StructKind:
		for _, f := range e.AsStruct().Fields() {
			if f.Kind() == celast.StructFieldKind {
				inspectAST(f.AsStructField().Value(), depth+1, stats)
			}
		}
	case celast.ComprehensionKind:
		comp := e.AsComprehension()
		inspectAST(comp.IterRange(), depth+1, stats)
		inspectAST(comp.AccuInit(), depth+1, stats)
		inspectAST(comp.LoopCondition(), depth+1, stats)
		inspectAST(comp.LoopStep(), depth+1, stats)
		inspectAST(comp.Result(), depth+1, stats)
	}
}

func evalCondition(ctx context.Context, expr string, attrs ResourceAttributes) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}

	compiled, err := getOrCompileCondition(expr)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}

	if compiled.usesLabels && !attrs.LabelsResolved {
		return false, fmt.Errorf("%w: condition references resource.labels on target with unresolved labels", ErrUnresolvedTarget)
	}
	return evaluateConditionProgram(ctx, compiled, attrs, nil)
}

func evalPartialCreationCondition(ctx context.Context, expr string, attrs ResourceAttributes) (bool, error) {
	compiled, err := getOrCompileCondition(expr)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	unknowns := []*cel.AttributePatternType{cel.AttributePattern("resource").QualString("name")}
	if !attrs.LabelsResolved {
		unknowns = append(unknowns, cel.AttributePattern("resource").QualString("labels"))
	}
	return evaluateConditionProgram(ctx, compiled, attrs, unknowns)
}

func conditionMayMatchTeam(ctx context.Context, expr string, team slug.Slug) bool {
	compiled, err := getOrCompileCondition(expr)
	if err != nil {
		return false
	}
	// Only the team is known. Resource-dependent conditions remain conditional in the listing.
	matched, err := evaluateConditionProgram(ctx, compiled, ResourceAttributes{Team: team}, []*cel.AttributePatternType{
		cel.AttributePattern("resource").QualString("environment"),
		cel.AttributePattern("resource").QualString("kind"),
		cel.AttributePattern("resource").QualString("name"),
		cel.AttributePattern("resource").QualString("labels"),
	})
	return matched || errors.Is(err, ErrUnresolvedTarget)
}

func evaluateConditionProgram(ctx context.Context, compiled *compiledCondition, attrs ResourceAttributes, unknowns []*cel.AttributePatternType) (bool, error) {
	if len(attrs.Labels) > MaxTargetLabels {
		return false, fmt.Errorf("%w: target label count (%d) exceeds limit (%d)", ErrEvaluationFailed, len(attrs.Labels), MaxTargetLabels)
	}

	labels := attrs.Labels
	if labels == nil {
		labels = map[string]string{}
	}

	var vars any = map[string]any{
		"resource": celResourceV1{
			Team:        attrs.Team.String(),
			Environment: attrs.Environment,
			Kind:        string(attrs.Kind),
			Name:        attrs.Name,
			Labels:      labels,
		},
	}
	if len(unknowns) > 0 {
		partial, err := cel.PartialVars(vars, unknowns...)
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
		}
		vars = partial
	}
	out, _, err := compiled.program.ContextEval(ctx, vars)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	if types.IsUnknown(out) {
		return false, ErrUnresolvedTarget
	}

	matched, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: non-boolean evaluation result %T", ErrEvaluationFailed, out.Value())
	}
	return matched, nil
}
