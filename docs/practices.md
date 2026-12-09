# Development practices

## Go practices

We follow the [Effective Go](https://golang.org/doc/effective_go.html) guide as well as the [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) and [Go test comments](https://go.dev/wiki/TestComments).

## Domain driven design

We strive to create packages that contain a single domain, and not packages based on what they are (e.g. `repository`, `service`, `controller`).

The main domains and packages are designed for use by the GraphQL API.
Anything used by the gRPC API will be separated into a different package.

E.g. a package for a `Team` domain should contain all the necessary code to work with `Team` entities.

Use singular names for packages, e.g. `team`, `user`, `application`.

### Creating a package

1. Create a new directory with the domain name in the `internal` directory.
   - We have some folders to group similar domains, like `internal/persistence`.
     Use them if it makes sense.
2. If the domain requires a database, update [.configs/sqlc.yaml](../.configs/sqlc.yaml) to include the new domain.
   E.g:
   ```yaml
   sql:
     # ...
     - <<: *default_domain
       name: "{{PACKAGE_NAME}} SQL"
       queries: "../internal/{{PACKAGE_NAME}}/queries"
       gen:
         go:
           <<: *default_go
           package: "{{PACKAGE_NAME}}"
           out: "../internal/{{PACKAGE_NAME}}/{{PACKAGE_NAME}}sql"
   ```
3. When you've created your model(s) in the new package, add a line to [.configs/gqlgen.yaml](../.configs/gqlgen.yaml) to automatically bind the model to the GraphQL schema.
   E.g:
   ```yaml
   autobind:
     # ...
     - "../internal/{{PACKAGE_NAME}}"
   ```
4. After you've created your dataloader, add it to [internal/cmd/api/http.go](../internal/cmd/api/http.go).

## SQL (Postgres)

We use [sqlc](https://sqlc.dev) to generate Go code from SQL queries.
Each domain should have a `queries` directory with the SQL queries for that domain.
See step 2 in the previous section for how to configure sqlc.

When a `.sql` file is changed, run `make generate-sql` to generate the necessary code.

## Dataloaders

We use`github.com/vikstrous/dataloadgen` to create dataloaders.
Dataloaders are used to batch and cache requests to the database, and are scoped to the request.

Whenever you request a single resource, and there's a way to request multiple resources at once, use a dataloader.

For an example, check the [internal/team/dataloader.go](../internal/team/dataloader.go) file.

## GraphQL practices

We have defined a set of practices for the Graph-API in the [graphql_practices.md](graphql_practices.md) file.

Whenever a `.graphqls` file is changed, run `make generate-graphql` to generate the necessary code and documentation.

## Scoped authorization

Raw REST apply uses `k8s_resources.apply` for ordinary allowlisted manifests, for both creates and updates. Secrets, access policies, and kinds that manage identities or provision credentials still require their specific create or update permission. Existing resource-specific permissions continue to authorize only their original resources and actions, and the shared permission does not authorize GraphQL mutations.

`applications.update` covers changing an application's image through GraphQL, including when the application uses a separate `Image` resource. Updating an `Image` manifest directly through REST apply requires `k8s_resources.apply`.

Grant administrators can add, update, and revoke ordinary grants within their tenant or team scope. A tenant Grant Administrator can also manage ordinary team grants. For grants carrying team-only permissions, the issuer must have Tenant administrator at tenant scope, or Team administration or team Grant Administrator for a team grant. Grant Administrator does not itself confer resource access or the ability to appoint other grant administrators. Tenant administrators manage tenant Grant Administrators, and users with Team administration manage Grant Administrators on the teams they cover. A tenant administrator can assign Team administration to another user through an audited grant, but cannot use tenant authority to assign it to themselves.

Tenant-level grants can carry both tenant and team permissions. Team permissions apply on all current and future teams, without adding roster or external group membership. Team administration and Team resource editing still grant only team permissions when assigned at tenant level. Actions such as viewing secret values keep their usual audit reason and temporary elevation.

Administrative bindings are for users and cannot have CEL conditions. A Grant Administrator cannot be restricted to dev, but can issue a dev-only writer grant. An expiring administrator binding can authorize grants only up to its own expiry. Grants already issued survive the loss of the issuer's authority.

Active grants use the role's current permissions. Adding or removing permissions takes effect without editing the grants. Adding permissions to a custom role also requires grant authority in the role's owning scope and is audited.

For personal database access without broad team access, create a team custom role named **Postgres connector** with only `postgres.access.grant`. It lets users request and retrieve their own temporary Postgres credentials without managing instances or backups. A grant condition can restrict the databases or environments; the connection flow still requires an audit reason and uses the existing access levels and credential lifetime limits.

Read all pages of a recipient's `accessGrants` at a single scope. If the revision changes between pages, start over. `setAccessGrants` atomically replaces the active editable grants (`managed: false`) for that recipient and scope. Send the revision to avoid overwriting concurrent edits, the IDs of grants to keep or change, and an audit reason if omitting any current editable grants. Each selection replaces the grant's terms: omitting the condition or expiry clears it. Managed grants, inherited access, and grant history are not replaced.

`Team.accessGrantSubjects` defaults to `TEAM_ONLY`. Use `INCLUDE_INHERITED` to show team and inherited grants together, or `INHERITED_ONLY` to show only tenant grants that can apply to the team. Both inherited views require tenant IAM read access. Recipients with both kinds of assignments appear in two rows, one per scope; filters, facet counts, and pagination operate on those rows. Inherited rows retain their `TENANT` scope. Conditions can still limit which resources they apply to; this list does not calculate any individual's effective permissions.

The team roster records each user's membership type: Owner, Member, or Viewer. Team-scoped `TEAM_OWNERS` and `TEAM_MEMBERS` match owners and regular members respectively. Nais assigns Team administration to owners and Team resource editing to regular members. These default assignments have `assignmentSource: TEAM_MEMBERSHIP`. Adding or removing ownership requires the same authority as assigning or removing Team administration directly. Creating a team as a user adds that user as an Owner; creating one as a service account does not assign ownership. Viewers have read-only access by default, don't join either group, and don't sync to external groups. Access role assignments never change roster or external group membership. `ALL_USERS` matches signed-in humans at team or tenant scope, and `TENANT_USERS` matches only the tenant's own organization at tenant scope.

Neither Team administration nor Team resource editing includes cleartext secret access. Each team starts with a separate Secret value viewer assignment for `TEAM_OWNERS`; existing teams also retain one for `TEAM_MEMBERS`. On new teams, member secret viewing is opt-in. To edit a group's assignments, read `accessGrants` with the audience and scope in the filter, then use `setAccessGrants` with the same audience and scope. Removing the regular member group's Secret value viewer assignment leaves the owners' assignment and any separate assignments intact. Changes made with `setAccessGrants` are recorded in the team or tenant activity log, with the actor, role, and recipient.

Clients use `viewerAccess` to check a batch of permissions for the caller against the targets and proposed changes on the page. `UNRESOLVED_ATTRIBUTES` means more target information is needed, not that the action would be allowed. The query checks individual permissions, not operation-specific prerequisites or secondary writes. Every operation must check authorization again when it runs.

For creation forms, opt in with `viewerAccess` using `checkAvailability: true`, a team slug, and a supported permission (`valkeys.create`, `opensearches.create`, `postgres.create`, `secrets.create`, `configs.create`, or `iam.roles.create`). Omit the team slug for tenant custom roles. Open the form on `AVAILABLE` or `NEEDS_INPUT` and disable it on `UNAVAILABLE`. `availability` is advisory and never sets `allowed`. Once form inputs are known, check the exact target before enabling Submit. For resource forms that supply no labels, such as Valkey, OpenSearch, and Secret creation, pass `proposedLabels: []`. An exact check evaluates a single permission; it does not validate the operation or check additional permissions needed for operations such as Postgres restore.

REST apply checks each submitted resource against the route's team and environment, using the resource kind, name, and visible labels. On updates, authorization must cover both the existing and desired object. Kubernetes impersonation and the resource allowlist still apply.

The `accessPermissions` catalog describes actions rather than effective access. `accessRoles` exposes role categories, assignment scopes, and whether a role can be granted manually. The GitHub repository deployment role is assigned through repository links, not granted manually. `accessGrants` lists assignments issued at the selected scope, not inherited access. Source-managed grants must be changed through their owning source.

Signed-in users can read any team's IAM roles and active grants by default, without team membership. Tenant-level IAM listings, grant history, and service-account callers still require an explicit `iam.bindings.read` grant. Default read access does not confer any IAM write permissions.

The API backfills supported legacy assignments before serving requests. IAM is the only authorization policy; the `AUTHZ_ENFORCEMENT_MODE` setting no longer has any effect.

Do not run shadow-mode and IAM-only replicas side by side during the cutover. Older replicas can change legacy assignments without updating the IAM grants that the new replicas enforce.

## Audit logging

All destructive actions as well as actions that changes permissions should be logged.

See the [audit logging practices](audit_events.md) for more information.

## Pull request workflow

All code changes must be submitted as pull requests.
The main branch is protected.

### Code review

Code review is suggested for all pull requests, but required for those described below.
If at least one participant of the pull request is familiar with the codebase, the review can be skipped.

All checks should pass before merging.

### Required code review

- Changes that affects the public API (e.g. changes to any `.graphqls` file)
- Changes that introduces or changes practices already described in this document

## Code formatting

For Go code, we use [gofumpt](https://github.com/mvdan/gofumpt), and for all other code we provide a configuration file for [Prettier](https://prettier.io/).
Code formatting is enforced by the GitHub workflow, and pull requests with incorrect formatting will fail the build.
It is recommended to configure your editor to format code on save.

### Configuring your editor

- IDEA: https://www.jetbrains.com/help/idea/prettier.html
- VS Code: https://marketplace.visualstudio.com/items?itemName=esbenp.prettier-vscode
