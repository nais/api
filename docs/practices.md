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

Raw REST apply requires a direct IAM grant on the target team that covers the resource's action and attributes. A tenant-wide role alone does not authorize raw manifests, even when it authorizes the corresponding GraphQL operation.

Grant administrators can grant, renew, and revoke ordinary role bindings within their tenant or team scope. A tenant Grant Administrator can also manage ordinary team grants, but permissions available only at team scope require a direct grant administrator or Team owner binding on that team. Grant Administrator does not itself confer resource access or the ability to appoint other grant administrators. Tenant administrators manage tenant Grant Administrators, and Team owners manage their team's Grant Administrators. A tenant administrator can appoint another user as Team owner through an audited grant, but cannot use tenant authority to appoint themselves.

Administrative bindings are for users and cannot have CEL conditions. A Grant Administrator cannot be restricted to dev, but can issue a dev-only writer grant. An expiring administrator binding can authorize grants only up to its own expiry. Grants already issued survive the loss of the issuer's authority.

A binding authorizes only permissions both recorded at issuance and still present in the role. Removing a permission from a role takes effect immediately; adding a permission not previously approved for a binding requires an authorized renewal.

Clients use `viewerAccess` to check a batch of permissions for the caller against the targets and proposed changes on the page. A result marked `preview` describes the IAM policy while legacy checks are still in effect; do not use it to replace existing access controls. `UNRESOLVED_ATTRIBUTES` means more target information is needed, not that the action would be allowed. The query checks individual permissions, not operation-specific prerequisites or secondary writes. Every operation must check authorization again when it runs.

For resource apply, send `requireDirectTeamGrant: true` for the create or update permission of each submitted resource. Provide the resource name, environment, team, and proposed labels. Omit proposed labels if they are unknown; send an empty list if no labels are proposed.

The `accessPermissions` catalog describes actions rather than effective access. `accessRoles` and `accessGrants` are for administration, with the latter listing assignments issued at the selected scope, not inherited access. Access management mutations are disabled in shadow mode. Source-managed grants must be changed through their owning source.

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
