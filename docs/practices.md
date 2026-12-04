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

Raw REST apply checks the create or update permission for each resource using the same scope and attribute rules as GraphQL. No separate team grant is required when the caller already has that permission for the target.

Grant administrators can add, update, and revoke ordinary grants within their tenant or team scope. A tenant Grant Administrator can also manage ordinary team grants. For grants carrying team-only permissions, the issuer must be a Tenant administrator if issuing a tenant grant, or an Owner or team Grant Administrator if issuing a team grant. Grant Administrator does not itself confer resource access or the ability to appoint other grant administrators. Tenant administrators manage tenant Grant Administrators, and Owners manage Grant Administrators on the teams they cover. A tenant administrator can appoint another user as Owner through an audited grant, but cannot use tenant authority to appoint themselves.

Tenant-level grants can carry both tenant and team permissions. Team permissions apply on all current and future teams, without adding roster or external group membership. When granted at tenant level, Owner and Editor still grant only team access. Tenant administrators can grant these roles at tenant level to other recipients. Actions such as viewing secret values keep their usual audit reason and temporary elevation.

Administrative bindings are for users and cannot have CEL conditions. A Grant Administrator cannot be restricted to dev, but can issue a dev-only writer grant. An expiring administrator binding can authorize grants only up to its own expiry. Grants already issued survive the loss of the issuer's authority.

Active grants use the role's current permissions. Adding or removing permissions takes effect without editing the grants. Adding permissions to a custom role also requires grant authority in the role's owning scope and is audited.

For personal database access without broad team access, create a team custom role named **Postgres connector** with only `postgres.access.grant`. It lets users request and retrieve their own temporary Postgres credentials in IAM enforce mode, without managing instances or backups. A grant condition can restrict the databases or environments; the connection flow still requires an audit reason and uses the existing access levels and credential lifetime limits.

Read all pages of a recipient's `accessGrants` at a single scope. If the revision changes between pages, start over. `setAccessGrants` atomically replaces the active editable grants (`managed: false`) for that recipient and scope. Send the revision to avoid overwriting concurrent edits, the IDs of grants to keep or change, and an audit reason if omitting any current editable grants. Each selection replaces the grant's terms: omitting the condition or expiry clears it. Managed grants, inherited access, and grant history are not replaced.

Team membership stays in the roster. Team-scoped `TEAM_OWNERS` and `TEAM_MEMBERS` grants match the Owner and Member roster roles respectively, and membership changes take effect without changing individual grants. The built-in Owner and Editor grants for these groups are managed by Nais. Creating a team as a user adds that user to its Owner roster; creating one as a service account does not assign ownership. Viewers appear on the roster but do not match either group or sync to external groups. Explicit individual grants never change roster or external membership. `ALL_USERS` matches signed-in humans only, at team or tenant scope.

Owner and Editor do not include cleartext secret access. Each team starts with a separate Secret value viewer grant for `TEAM_OWNERS`; existing teams also retain one for `TEAM_MEMBERS`. On new teams, member secret viewing is opt-in. To edit an audience's grants, read `accessGrants` with the audience and scope in the filter, then use `setAccessGrants` with the same audience and scope. In IAM enforce mode, revoking the member grant removes that route to direct cleartext access without affecting the owner grant or any separate grants. Grant additions, updates, and revocations from `setAccessGrants` are recorded in the team or tenant activity log, with the actor, role, and recipient.

Clients use `viewerAccess` to check a batch of permissions for the caller against the targets and proposed changes on the page. A result marked `preview` describes the IAM policy while legacy checks are still in effect; do not use it to replace existing access controls. `UNRESOLVED_ATTRIBUTES` means more target information is needed, not that the action would be allowed. The query checks individual permissions, not operation-specific prerequisites or secondary writes. Every operation must check authorization again when it runs.

For creation forms, opt in with `viewerAccess` using `checkAvailability: true`, a team slug, and a supported permission such as `valkeys.create`. Open the form on `AVAILABLE` or `NEEDS_INPUT` and disable it on `UNAVAILABLE`. In preview mode, keep the existing behavior. `availability` is advisory and never sets `allowed`. Once form inputs are known, check the exact target before enabling Submit. Pass `proposedLabels: []` for the Valkey form, which does not set user labels.

For resource apply, check the create or update permission of each submitted resource. Provide the resource name, environment, team, and proposed labels. Omit proposed labels if they are unknown; send an empty list if no labels are proposed.

The `accessPermissions` catalog describes actions rather than effective access. `accessRoles` exposes role categories, assignment scopes, and whether a role can be granted manually. The GitHub repository deployment role is assigned through repository links, not granted manually. `accessGrants` lists assignments issued at the selected scope, not inherited access. Access management mutations are disabled in shadow mode. Source-managed grants must be changed through their owning source.

Signed-in users can read any team's IAM roles and active grants by default, without team membership. Tenant-level IAM listings, grant history, and service-account callers still require an explicit `iam.bindings.read` grant. Default read access does not confer any IAM write permissions.

Keep production in `SHADOW` until all caller-facing paths enforce scoped grants, their access checks agree with execution, and backfill and ongoing reconciliation are verified. The permission catalog alone does not establish enforcement coverage.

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
