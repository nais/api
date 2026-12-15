package graph

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/vektah/gqlparser/v2/ast"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// DeprecatedFieldObserver queues an observation without performing request-path I/O.
type DeprecatedFieldObserver func(accountID uuid.UUID, field string)

type deprecationTracer struct {
	counter  metric.Int64Counter
	observer DeprecatedFieldObserver
	schema   *ast.Schema
	fields   map[string]serviceaccount.DeprecatedGraphQLField
}

var _ interface {
	graphql.HandlerExtension
	graphql.OperationInterceptor
	graphql.FieldInterceptor
} = (*deprecationTracer)(nil)

type deprecatedFieldsKey struct{}

type deprecatedFields struct {
	mu            sync.Mutex
	seen          map[string]struct{}
	checkedInputs map[*ast.Field]struct{}
	method        authz.AuthMethod
	accountID     uuid.UUID
}

func newDeprecationTracer(meter metric.Meter) (*deprecationTracer, error) {
	counter, err := meter.Int64Counter("nais_api_deprecated_field_requests", metric.WithDescription("Counts GraphQL requests that use each deprecated input or output field"))
	if err != nil {
		return nil, fmt.Errorf("create deprecated field request counter: %w", err)
	}
	return &deprecationTracer{counter: counter}, nil
}

func (t *deprecationTracer) ExtensionName() string { return "DeprecatedFieldRequests" }

func (t *deprecationTracer) Validate(schema graphql.ExecutableSchema) error {
	t.schema = schema.Schema()
	t.fields = make(map[string]serviceaccount.DeprecatedGraphQLField)
	for _, typ := range t.schema.Types {
		if typ.BuiltIn {
			continue
		}
		kind := serviceaccount.DeprecatedGraphQLFieldKindOutput
		if typ.Kind == ast.InputObject {
			kind = serviceaccount.DeprecatedGraphQLFieldKindInput
		}
		for _, field := range typ.Fields {
			if d := field.Directives.ForName("deprecated"); d != nil {
				reason, _ := d.ArgumentMap(nil)["reason"].(string)
				t.fields[typ.Name+"/"+field.Name] = serviceaccount.DeprecatedGraphQLField{FieldKind: kind, Reason: reason}
			}
		}
	}
	return nil
}

func (t *deprecationTracer) InterceptOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	fields := &deprecatedFields{method: authz.AuthUnknown}
	if actor := authz.ActorFromContext(ctx); actor != nil {
		switch actor.AuthMethod {
		case authz.AuthSessionCookie, authz.AuthZitadelJWT, authz.AuthServiceAccount, authz.AuthGitHubOIDC, authz.AuthDevHeader:
			fields.method = actor.AuthMethod
		}
		if fields.method == authz.AuthServiceAccount {
			if account, ok := actor.User.(*serviceaccount.ServiceAccount); ok && account.TeamSlug != nil {
				fields.accountID = account.UUID
			}
		}
	}
	ctx = serviceaccount.WithDeprecatedGraphQLFields(ctx, t.fields)
	return next(context.WithValue(ctx, deprecatedFieldsKey{}, fields))
}

func (t *deprecationTracer) InterceptField(ctx context.Context, next graphql.Resolver) (any, error) {
	fc := graphql.GetFieldContext(ctx)
	if fc != nil && fc.Field.Field != nil && fc.Field.Definition != nil {
		if fc.Field.ObjectDefinition != nil && fc.Field.Definition.Directives.ForName("deprecated") != nil {
			t.record(ctx, fc.Field.ObjectDefinition.Name+"/"+fc.Field.Name, serviceaccount.DeprecatedGraphQLFieldKindOutput)
		}
		t.recordInputs(ctx, fc.Field.Field)
	}
	return next(ctx)
}

func (t *deprecationTracer) record(ctx context.Context, field string, kind serviceaccount.DeprecatedGraphQLFieldKind) {
	fields, _ := ctx.Value(deprecatedFieldsKey{}).(*deprecatedFields)
	if fields == nil {
		return
	}
	fields.mu.Lock()
	if _, ok := fields.seen[field]; ok {
		fields.mu.Unlock()
		return
	}
	if fields.seen == nil {
		fields.seen = make(map[string]struct{})
	}
	fields.seen[field] = struct{}{}
	fields.mu.Unlock()

	// Record on first execution rather than waiting for the end of a stream.
	t.counter.Add(ctx, 1, metric.WithAttributes(attribute.String("field", field), attribute.String("auth_method", string(fields.method)), attribute.String("field_kind", strings.ToLower(string(kind)))))
	if t.observer != nil && fields.accountID != uuid.Nil {
		t.observer(fields.accountID, field)
	}
}
