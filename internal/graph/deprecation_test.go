package graph

import (
	"context"
	"sync"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/vektah/gqlparser/v2/ast"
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

	if diff := cmp.Diff([]string{"Example/old", "Example/old"}, observations); diff != "" {
		t.Errorf("service-account observations (-want +got):\n%s", diff)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	type series struct{ field, method string }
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
				got[series{field.AsString(), method.AsString()}] = point.Value
			}
		}
	}
	want := map[series]int64{
		{"Example/old", "service_account"}: 2,
		{"Example/old", "unknown"}:         1,
		{"Example/otherOld", "unknown"}:    1,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("deprecated field counters (-want +got):\n%s", diff)
	}
}
