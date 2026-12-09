package iamcatalog_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/apply"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/iamcatalog"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/persistence/opensearch"
	"github.com/nais/api/internal/persistence/postgres"
	"github.com/nais/api/internal/persistence/valkey"
	"github.com/nais/api/internal/vulnerability"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/secret"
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

func catalogOpsForTransport(t *testing.T, tr iamcatalog.Transport) []string {
	t.Helper()
	var ops []string
	seen := make(map[string]struct{})
	for _, entry := range iamcatalog.OperationCatalog() {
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

	for _, spec := range specs {
		if spec.Permission == "" {
			t.Error("permission spec has empty name")
		}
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
		} else if diff := cmp.Diff(spec, got, cmp.AllowUnexported(iam.PermissionSpec{})); diff != "" {
			t.Errorf("LookupPermission(%q) mismatch (-want +got):\n%s", spec.Permission, diff)
		}
	}

	sensitiveTeamOnly := []iam.Permission{
		secret.PermissionReadValues,
		postgres.PermissionAccessGrant,
		postgres.PermissionBackupsRead,
		postgres.PermissionBackupsCreate,
		postgres.PermissionBackupsDelete,
		postgres.PermissionBackupsDownload,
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

	for _, role := range iam.PredefinedRoles() {
		if len(role.Permissions) == 0 {
			t.Errorf("predefined role %q (%s) has no permissions", role.Name, role.ID)
		}
	}
}

func TestResourceRolePermissions(t *testing.T) {
	for _, tt := range []struct {
		name        string
		permissions []iam.Permission
	}{
		{"Valkey editor", []iam.Permission{valkey.PermissionCreate, valkey.PermissionUpdate, valkey.PermissionDelete}},
		{"OpenSearch editor", []iam.Permission{opensearch.PermissionCreate, opensearch.PermissionUpdate, opensearch.PermissionDelete}},
		{"Vulnerability manager", []iam.Permission{vulnerability.PermissionUpdate}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			role, ok := iam.LookupPredefinedRoleByName(tt.name)
			if !ok {
				t.Fatal("role missing from the built-in catalog")
			}
			slices.Sort(tt.permissions)
			if diff := cmp.Diff(tt.permissions, role.Permissions); diff != "" {
				t.Errorf("role permissions (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGraphQLOperationsCompletelyCataloged(t *testing.T) {
	schema := loadGraphQLSchema(t)

	if diff := cmp.Diff(schemaFields(schema.Query), catalogOpsForTransport(t, iamcatalog.TransportGraphQLQuery)); diff != "" {
		t.Errorf("GraphQL Query root catalog mismatch (-schema +catalog):\n%s", diff)
	}
	if diff := cmp.Diff(schemaFields(schema.Mutation), catalogOpsForTransport(t, iamcatalog.TransportGraphQLMutation)); diff != "" {
		t.Errorf("GraphQL Mutation root catalog mismatch (-schema +catalog):\n%s", diff)
	}
	if diff := cmp.Diff(schemaFields(schema.Subscription), catalogOpsForTransport(t, iamcatalog.TransportGraphQLSubscription)); diff != "" {
		t.Errorf("GraphQL Subscription root catalog mismatch (-schema +catalog):\n%s", diff)
	}

	for _, entry := range iamcatalog.OperationCatalog() {
		if entry.EnforcementPoint == "" {
			t.Errorf("operation %s:%s missing EnforcementPoint", entry.Transport, entry.Operation)
		}
		if entry.CurrentCheck == "" {
			t.Errorf("operation %s:%s missing CurrentCheck", entry.Transport, entry.Operation)
		}
		if entry.Transport == iamcatalog.TransportGraphQLMutation && entry.Classification != iamcatalog.AccessAuthorized {
			t.Errorf("GraphQL mutation %q must require permission, got %q", entry.Operation, entry.Classification)
		}
		if entry.Classification == iamcatalog.AccessAuthorized && entry.Transport != iamcatalog.TransportHTTP && len(entry.Permissions) == 0 {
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
	nodes := iamcatalog.NodeCatalog()

	catalogPrefixes := make([]string, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if _, dup := seen[n.Prefix]; dup {
			t.Errorf("duplicate node prefix %q in NodeCatalog", n.Prefix)
		}
		seen[n.Prefix] = struct{}{}
		catalogPrefixes = append(catalogPrefixes, n.Prefix)

		if n.Classification == iamcatalog.AccessAuthorized && len(n.Permissions) == 0 {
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
		gotResources = append(gotResources, apply.AllowedResource{
			APIVersion: p.Resource.APIVersion,
			Kind:       p.Resource.Kind,
		})

		protected := p.Resource.Kind == "Secret" || p.IndirectPower != ""
		for _, update := range []bool{false, true} {
			perm, fallback := p.PermissionsForWrite(update)
			specific := p.CreatePermission
			if update {
				specific = p.UpdatePermission
			}
			if protected && (perm != specific || fallback != "") {
				t.Errorf("%v must use only its specific permission, got %s and fallback %s", p.Resource, perm, fallback)
			}
			if !protected && (perm != iam.PermissionKubernetesResourcesApply || fallback != specific) {
				t.Errorf("%v must use the shared permission or its specific fallback, got %s and %s", p.Resource, perm, fallback)
			}
			if specific == "" && !protected {
				continue
			}
			spec, ok := iam.LookupPermission(specific)
			if !ok {
				t.Errorf("%v uses unknown specific permission %q", p.Resource, specific)
				continue
			}
			if spec.TargetKind != p.TargetKind {
				t.Errorf("%v permission %q targets %q, want %q", p.Resource, specific, spec.TargetKind, p.TargetKind)
			}
			if update && !spec.TwoStateUpdate {
				t.Errorf("%v update permission %q must require both resource states", p.Resource, specific)
			}
		}
	}

	if diff := cmp.Diff(allowed, gotResources); diff != "" {
		t.Errorf("apply whitelist mismatch (-whitelist +catalog):\n%s", diff)
	}
}

func TestApplyPermissionPickerOffersSharedAndKeepsIndependentPermissions(t *testing.T) {
	page, err := pagination.ParsePage(new(len(iam.AllPermissions())), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := make(map[iam.Permission]bool)
	for _, edge := range iam.ListAccessPermissions(page).Edges {
		listed[iam.Permission(edge.Node.Name)] = edge.Node.CustomRoleAllowed
	}
	for _, perm := range []iam.Permission{iam.PermissionKubernetesResourcesApply, config.PermissionCreate, secret.PermissionUpdate, apply.PermissionClusterRBACUpdate, apply.PermissionCloudIAMPoliciesUpdate} {
		if !listed[perm] {
			t.Errorf("%s is missing as a custom role permission", perm)
		}
	}
	for _, perm := range []iam.Permission{apply.PermissionAPIGatewaysCreate, apply.PermissionStorageClaimsUpdate} {
		if _, ok := listed[perm]; ok {
			t.Errorf("compatibility-only permission %s is still listed", perm)
		}
	}
	if _, ok := iam.LookupPermission("workload_images.update"); ok {
		t.Error("workload_images.update is still registered")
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

	gotRPCs := catalogOpsForTransport(t, iamcatalog.TransportGRPC)
	if diff := cmp.Diff(wantRPCs, gotRPCs); diff != "" {
		t.Errorf("gRPC methods catalog mismatch (-proto +catalog):\n%s", diff)
	}
}
