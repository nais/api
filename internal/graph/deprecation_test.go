package graph

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/validator"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestDeprecatedFieldRequests(t *testing.T) {
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	tracer, err := newDeprecationTracer(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	accountID := uuid.New()
	account := &serviceaccount.ServiceAccount{UUID: accountID, TeamSlug: new(slug.Slug("team"))}
	var observationsMu sync.Mutex
	var observations []string
	tracer.observer = func(id uuid.UUID, field string) {
		if id != accountID {
			t.Errorf("unexpected account ID %v", id)
		}
		observationsMu.Lock()
		defer observationsMu.Unlock()
		observations = append(observations, field)
	}

	run := func(ctx context.Context, fields ...*ast.Field) {
		tracer.InterceptOperation(ctx, func(ctx context.Context) graphql.ResponseHandler {
			return func(context.Context) *graphql.Response {
				var wg sync.WaitGroup
				for _, field := range fields {
					wg.Go(func() {
						fc := &graphql.FieldContext{Field: graphql.CollectedField{Field: field}}
						_, _ = tracer.InterceptField(graphql.WithFieldContext(ctx, fc), func(context.Context) (any, error) { return nil, nil })
					})
				}
				wg.Wait()
				return &graphql.Response{}
			}
		})(ctx)
	}

	field := func(name, alias string, deprecated bool) *ast.Field {
		f := &ast.Field{Name: name, Alias: alias, ObjectDefinition: &ast.Definition{Name: "Example"}, Definition: &ast.FieldDefinition{Name: name}}
		if deprecated {
			f.Definition.Directives = ast.DirectiveList{&ast.Directive{Name: "deprecated"}}
		}
		return f
	}
	ctx := t.Context()
	serviceAccountCtx := authz.ContextWithAuthenticatedActor(ctx, account, nil, authz.AuthServiceAccount)
	old := field("old", "old", true)
	run(serviceAccountCtx, old, field("old", "alias", true), old, field("current", "current", false))
	run(serviceAccountCtx, old)
	run(ctx, old, field("otherOld", "otherOld", true))

	// Use validated query arguments, not decoded resolver arguments, so omitted input
	// fields and schema defaults do not count as usages.
	tracer.schema = gqlparser.MustLoadSchema(&ast.Source{Input: `
		type Query { current(filter: Filter): String }
		input Filter { inputs: [Input!] }
		input Input {
			legacy: String @deprecated
			variableLegacy: String @deprecated
			nullable: String @deprecated
			omitted: String = "default" @deprecated
		}
	`})
	doc, errs := gqlparser.LoadQuery(tracer.schema, `
		query($filter: Filter!, $missing: String, $null: String) {
			inline: current(filter: {inputs: [{legacy: "one", omitted: $missing, nullable: $null}, {legacy: "two"}]})
			variable: current(filter: $filter)
		}
	`)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	op := doc.Operations[0]
	variables, err := validator.VariableValues(tracer.schema, op, map[string]any{
		"filter": map[string]any{"inputs": map[string]any{"legacy": "three", "variableLegacy": "four"}},
		"null":   nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	inputCtx := graphql.WithOperationContext(serviceAccountCtx, &graphql.OperationContext{Variables: variables})
	run(inputCtx, op.SelectionSet[0].(*ast.Field), op.SelectionSet[1].(*ast.Field))
	if diff := cmp.Diff([]string{"Example/old", "Example/old", "Input/legacy", "Input/nullable", "Input/variableLegacy"}, slices.Sorted(slices.Values(observations))); diff != "" {
		t.Errorf("service-account observations (-want +got):\n%s", diff)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	type series struct{ field, method, kind string }
	got := make(map[series]int64)
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "nais_api_deprecated_field_requests" {
				t.Errorf("unexpected metric %q", m.Name)
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				field, _ := point.Attributes.Value(attribute.Key("field"))
				method, _ := point.Attributes.Value(attribute.Key("auth_method"))
				kind, _ := point.Attributes.Value(attribute.Key("field_kind"))
				got[series{field.AsString(), method.AsString(), kind.AsString()}] = point.Value
			}
		}
	}
	want := map[series]int64{
		{"Example/old", "service_account", "output"}:         2,
		{"Example/old", "unknown", "output"}:                 1,
		{"Example/otherOld", "unknown", "output"}:            1,
		{"Input/legacy", "service_account", "input"}:         1,
		{"Input/nullable", "service_account", "input"}:       1,
		{"Input/variableLegacy", "service_account", "input"}: 1,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("deprecated field counters (-want +got):\n%s", diff)
	}
}
