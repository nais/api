package graph

import (
	"context"
	"reflect"

	"github.com/99designs/gqlgen/graphql"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/vektah/gqlparser/v2/ast"
)

func (t *deprecationTracer) recordInputs(ctx context.Context, field *ast.Field) {
	if len(field.Arguments) == 0 || !graphql.HasOperationContext(ctx) {
		return
	}
	fields, _ := ctx.Value(deprecatedFieldsKey{}).(*deprecatedFields)
	if fields == nil {
		return
	}
	// The same selection can execute once per list item. Its arguments do not change.
	fields.mu.Lock()
	if _, ok := fields.checkedInputs[field]; ok {
		fields.mu.Unlock()
		return
	}
	if fields.checkedInputs == nil {
		fields.checkedInputs = make(map[*ast.Field]struct{})
	}
	fields.checkedInputs[field] = struct{}{}
	fields.mu.Unlock()

	variables := graphql.GetOperationContext(ctx).Variables
	for _, arg := range field.Arguments {
		if def := field.Definition.Arguments.ForName(arg.Name); def != nil {
			visitDeprecatedInputs(t.schema, def.Type, arg.Value, variables, func(coordinate string) {
				t.record(ctx, coordinate, serviceaccount.DeprecatedGraphQLFieldKindInput)
			})
		}
	}
}

// Walk only supplied values, not the resolver's decoded arguments, which may
// contain schema defaults. A value is either a query literal or a coerced variable.
func visitDeprecatedInputs(schema *ast.Schema, typ *ast.Type, value any, variables map[string]any, visit func(string)) {
	def := schema.Types[typ.Name()]
	if def == nil || def.Kind != ast.InputObject {
		return
	}
	if literal, ok := value.(*ast.Value); ok && literal.Kind == ast.Variable {
		value = variables[literal.Raw]
	}
	if value == nil {
		return
	}
	if typ.Elem != nil {
		if literal, ok := value.(*ast.Value); ok && literal.Kind == ast.ListValue {
			for _, child := range literal.Children {
				visitDeprecatedInputs(schema, typ.Elem, child.Value, variables, visit)
			}
			return
		}
		// Variable coercion can produce a typed slice when wrapping a singleton.
		if list := reflect.ValueOf(value); list.Kind() == reflect.Slice {
			for i := 0; i < list.Len(); i++ {
				visitDeprecatedInputs(schema, typ.Elem, list.Index(i).Interface(), variables, visit)
			}
			return
		}
		visitDeprecatedInputs(schema, typ.Elem, value, variables, visit)
		return
	}

	visitChild := func(name string, value any) {
		field := def.Fields.ForName(name)
		if field == nil {
			return
		}
		if literal, ok := value.(*ast.Value); ok && literal.Kind == ast.Variable {
			var supplied bool
			value, supplied = variables[literal.Raw]
			if !supplied {
				return
			}
		}
		if field.Directives.ForName("deprecated") != nil {
			visit(def.Name + "/" + name)
		}
		visitDeprecatedInputs(schema, field.Type, value, variables, visit)
	}
	switch value := value.(type) {
	case *ast.Value:
		if value.Kind == ast.ObjectValue {
			for _, child := range value.Children {
				visitChild(child.Name, child.Value)
			}
		}
	case map[string]any:
		for name, child := range value {
			visitChild(name, child)
		}
	}
}
