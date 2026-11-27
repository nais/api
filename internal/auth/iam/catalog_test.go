package iam_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/apply"
	"github.com/nais/api/internal/auth/iam"
	_ "github.com/nais/api/internal/graph"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/pkg/apiclient/protoapi"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"google.golang.org/grpc"
)

func loadGraphQLSchema(t *testing.T) *ast.Schema {
	t.Helper()

	pattern := filepath.Join("..", "..", "graph", "schema", "*.graphqls")
	files, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob graphqls: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("no graphqls files matched %q", pattern)
	}
	slices.Sort(files)

	sources := make([]*ast.Source, 0, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		sources = append(sources, &ast.Source{
			Name:  filepath.Base(f),
			Input: string(b),
		})
	}

	schema, gqlErr := gqlparser.LoadSchema(sources...)
	if gqlErr != nil {
		t.Fatalf("parse graphql schema: %v", gqlErr)
	}
	return schema
}

func schemaFields(def *ast.Definition) []string {
	if def == nil {
		return nil
	}
	var names []string
	for _, f := range def.Fields {
		if strings.HasPrefix(f.Name, "__") {
			continue
		}
		names = append(names, f.Name)
	}
	slices.Sort(names)
	return names
}

func catalogOpsForTransport(t *testing.T, tr iam.Transport) []string {
	t.Helper()
	var ops []string
	seen := make(map[string]struct{})
	for _, entry := range iam.OperationCatalog() {
		if entry.Transport != tr {
			continue
		}
		if _, dup := seen[entry.Operation]; dup {
			t.Errorf("duplicate catalog operation %q for transport %q", entry.Operation, tr)
		}
		seen[entry.Operation] = struct{}{}
		ops = append(ops, entry.Operation)
	}
	slices.Sort(ops)
	return ops
}

func TestPermissionCatalogIntegrity(t *testing.T) {
	specs := iam.AllPermissions()
	if len(specs) == 0 {
		t.Fatal("permission catalog is empty")
	}

	seen := make(map[iam.Permission]struct{}, len(specs))
	for _, spec := range specs {
		if spec.Permission == "" {
			t.Error("permission spec has empty name")
		}
		if _, dup := seen[spec.Permission]; dup {
			t.Errorf("duplicate permission %q", spec.Permission)
		}
		seen[spec.Permission] = struct{}{}

		if spec.Description == "" {
			t.Errorf("permission %q missing description", spec.Permission)
		}
		if spec.TargetKind == "" {
			t.Errorf("permission %q missing TargetKind", spec.Permission)
		}
		if len(spec.AllowedScopes) == 0 {
			t.Errorf("permission %q has no AllowedScopes", spec.Permission)
		}
		if len(spec.AllowedPrincipals) == 0 {
			t.Errorf("permission %q has no AllowedPrincipals", spec.Permission)
		}
		if got, ok := iam.LookupPermission(spec.Permission); !ok {
			t.Errorf("LookupPermission(%q) returned false", spec.Permission)
		} else if diff := cmp.Diff(spec, got); diff != "" {
			t.Errorf("LookupPermission(%q) mismatch (-want +got):\n%s", spec.Permission, diff)
		}
	}

	// Sensitive team-only operations must not allow tenant scope by default during migration.
	sensitiveTeamOnly := []iam.Permission{
		iam.PermissionSecretsReadValues,
		iam.PermissionPostgresAccessGrant,
		iam.PermissionPostgresBackupsRead,
		iam.PermissionPostgresBackupsCreate,
		iam.PermissionPostgresBackupsDelete,
	}
	for _, perm := range sensitiveTeamOnly {
		spec, ok := iam.LookupPermission(perm)
		if !ok {
			t.Fatalf("missing sensitive permission %q", perm)
		}
		if spec.OpenPolicy != iam.OpenPolicySensitiveAdminAccess {
			t.Errorf("permission %q OpenPolicy = %q, want %q", perm, spec.OpenPolicy, iam.OpenPolicySensitiveAdminAccess)
		}
		if spec.SupportsScope(iam.ScopeTenant) {
			t.Errorf("sensitive permission %q must not allow tenant scope before policy sign-off", perm)
		}
	}
}

func TestGraphQLOperationsCompletelyCataloged(t *testing.T) {
	schema := loadGraphQLSchema(t)

	if diff := cmp.Diff(schemaFields(schema.Query), catalogOpsForTransport(t, iam.TransportGraphQLQuery)); diff != "" {
		t.Errorf("GraphQL Query root catalog mismatch (-schema +catalog):\n%s", diff)
	}
	if diff := cmp.Diff(schemaFields(schema.Mutation), catalogOpsForTransport(t, iam.TransportGraphQLMutation)); diff != "" {
		t.Errorf("GraphQL Mutation root catalog mismatch (-schema +catalog):\n%s", diff)
	}
	if diff := cmp.Diff(schemaFields(schema.Subscription), catalogOpsForTransport(t, iam.TransportGraphQLSubscription)); diff != "" {
		t.Errorf("GraphQL Subscription root catalog mismatch (-schema +catalog):\n%s", diff)
	}

	for _, entry := range iam.OperationCatalog() {
		if entry.EnforcementPoint == "" {
			t.Errorf("operation %s:%s missing EnforcementPoint", entry.Transport, entry.Operation)
		}
		if entry.CurrentCheck == "" {
			t.Errorf("operation %s:%s missing CurrentCheck", entry.Transport, entry.Operation)
		}
		if entry.Transport == iam.TransportGraphQLMutation && entry.Classification != iam.AccessAuthorized {
			t.Errorf("GraphQL mutation %q must require permission, got %q", entry.Operation, entry.Classification)
		}
		if entry.Classification == iam.AccessAuthorized && entry.Transport != iam.TransportHTTP && len(entry.Permissions) == 0 {
			t.Errorf("authorized operation %s:%s lists no permissions", entry.Transport, entry.Operation)
		}
		for _, perm := range entry.Permissions {
			if _, ok := iam.LookupPermission(perm); !ok {
				t.Errorf("operation %s:%s references unknown permission %q", entry.Transport, entry.Operation, perm)
			}
		}
	}
}

func TestNodeIdentTypesCompletelyCataloged(t *testing.T) {
	registered := ident.RegisteredTypeNames()
	nodes := iam.NodeCatalog()

	catalogPrefixes := make([]string, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if _, dup := seen[n.Prefix]; dup {
			t.Errorf("duplicate node prefix %q in NodeCatalog", n.Prefix)
		}
		seen[n.Prefix] = struct{}{}
		catalogPrefixes = append(catalogPrefixes, n.Prefix)

		if n.Classification == iam.AccessAuthorized && len(n.Permissions) == 0 {
			t.Errorf("node %q (%s) marked AccessAuthorized without permissions", n.Prefix, n.TypeName)
		}
		for _, perm := range n.Permissions {
			if _, ok := iam.LookupPermission(perm); !ok {
				t.Errorf("node %q references unknown permission %q", n.Prefix, perm)
			}
		}
	}
	slices.Sort(catalogPrefixes)

	if diff := cmp.Diff(registered, catalogPrefixes); diff != "" {
		t.Errorf("registered Node ident prefixes mismatch (-ident +catalog):\n%s", diff)
	}
}

func TestApplyWhitelistCompletelyCataloged(t *testing.T) {
	allowed := apply.AllowedResources()
	policies := iam.ApplyPolicies()

	gotResources := make([]apply.AllowedResource, 0, len(policies))
	for _, p := range policies {
		gotResources = append(gotResources, p.Resource)

		createSpec, ok := iam.LookupPermission(p.CreatePermission)
		if !ok {
			t.Errorf("apply %s/%s unknown CreatePermission %q", p.Resource.APIVersion, p.Resource.Kind, p.CreatePermission)
			continue
		}
		updateSpec, ok := iam.LookupPermission(p.UpdatePermission)
		if !ok {
			t.Errorf("apply %s/%s unknown UpdatePermission %q", p.Resource.APIVersion, p.Resource.Kind, p.UpdatePermission)
			continue
		}
		if createSpec.TargetKind != p.TargetKind {
			t.Errorf("apply %s/%s CreatePermission TargetKind = %q, want %q", p.Resource.APIVersion, p.Resource.Kind, createSpec.TargetKind, p.TargetKind)
		}
		if updateSpec.TargetKind != p.TargetKind {
			t.Errorf("apply %s/%s UpdatePermission TargetKind = %q, want %q", p.Resource.APIVersion, p.Resource.Kind, updateSpec.TargetKind, p.TargetKind)
		}
		if !updateSpec.TwoStateUpdate {
			t.Errorf("apply %s/%s UpdatePermission %q must require TwoStateUpdate", p.Resource.APIVersion, p.Resource.Kind, p.UpdatePermission)
		}
	}

	if diff := cmp.Diff(allowed, gotResources); diff != "" {
		t.Errorf("apply whitelist mismatch (-whitelist +catalog):\n%s", diff)
	}
}

func TestGRPCServicesCompletelyCataloged(t *testing.T) {
	services := []grpc.ServiceDesc{
		protoapi.Users_ServiceDesc,
		protoapi.Teams_ServiceDesc,
		protoapi.Reconcilers_ServiceDesc,
		protoapi.Databases_ServiceDesc,
		protoapi.Workloads_ServiceDesc,
		protoapi.Deployments_ServiceDesc,
		protoapi.ServiceAccounts_ServiceDesc,
	}

	var wantRPCs []string
	for _, svc := range services {
		for _, m := range svc.Methods {
			wantRPCs = append(wantRPCs, svc.ServiceName+"/"+m.MethodName)
		}
		for _, s := range svc.Streams {
			wantRPCs = append(wantRPCs, svc.ServiceName+"/"+s.StreamName)
		}
	}
	slices.Sort(wantRPCs)

	gotRPCs := catalogOpsForTransport(t, iam.TransportGRPC)
	if diff := cmp.Diff(wantRPCs, gotRPCs); diff != "" {
		t.Errorf("gRPC methods catalog mismatch (-proto +catalog):\n%s", diff)
	}
}

func TestLegacyAuthorizationMappingValid(t *testing.T) {
	legacy := iam.LegacyAuthorizationPermissions()
	if len(legacy) == 0 {
		t.Fatal("legacy authorization mapping is empty")
	}
	for legacyName, perms := range legacy {
		for _, perm := range perms {
			if _, ok := iam.LookupPermission(perm); !ok {
				t.Errorf("legacy authorization %q maps to unknown permission %q", legacyName, perm)
			}
		}
	}
}
