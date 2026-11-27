-- name: GetCustomRoleByID :one
SELECT
	*
FROM
	iam_custom_roles
WHERE
	id = @id
;

-- name: GetTenantCustomRoleByName :one
SELECT
	*
FROM
	iam_custom_roles
WHERE
	owner_scope = 'TENANT'
	AND LOWER(name) = LOWER(@name)
;

-- name: GetTeamCustomRoleByName :one
SELECT
	*
FROM
	iam_custom_roles
WHERE
	owner_scope = 'TEAM'
	AND owner_team_slug = @owner_team_slug::slug
	AND LOWER(name) = LOWER(@name)
;

-- name: ListCustomRolesByIDs :many
SELECT
	*
FROM
	iam_custom_roles
WHERE
	id = ANY (@role_ids::UUID[])
ORDER BY
	id ASC
;

-- name: ListVisibleCustomRoles :many
SELECT
	*
FROM
	iam_custom_roles
WHERE
	owner_scope = 'TENANT'
	OR (
		sqlc.narg('team_slug')::slug IS NOT NULL
		AND owner_scope = 'TEAM'
		AND owner_team_slug = sqlc.narg('team_slug')::slug
	)
ORDER BY
	CASE owner_scope
		WHEN 'TENANT' THEN 1
		ELSE 2
	END ASC,
	LOWER(name) ASC,
	id ASC
;

-- name: ListCustomRolePermissions :many
SELECT
	*
FROM
	iam_custom_role_permissions
WHERE
	role_id = @role_id
ORDER BY
	permission ASC
;

-- name: ListPermissionsForCustomRoles :many
SELECT
	*
FROM
	iam_custom_role_permissions
WHERE
	role_id = ANY (@role_ids::UUID[])
ORDER BY
	role_id ASC,
	permission ASC
;

-- name: CreateCustomRole :one
INSERT INTO
	iam_custom_roles (owner_scope, owner_team_slug, name, description)
VALUES
	(
		@owner_scope,
		sqlc.narg('owner_team_slug'),
		@name,
		@description
	)
RETURNING
	*
;

-- name: UpdateCustomRole :one
UPDATE iam_custom_roles
SET
	name = COALESCE(sqlc.narg('name'), name),
	description = COALESCE(sqlc.narg('description'), description),
	revision = revision + 1
WHERE
	id = @id
RETURNING
	*
;

-- name: DeleteCustomRole :execrows
DELETE FROM iam_custom_roles
WHERE
	id = @id
;

-- name: UpsertCustomRolePermission :exec
INSERT INTO
	iam_custom_role_permissions (role_id, permission, can_delegate)
VALUES
	(@role_id, @permission, @can_delegate)
ON CONFLICT (role_id, permission) DO UPDATE
SET
	can_delegate = EXCLUDED.can_delegate
;

-- name: DeleteCustomRolePermissionsExcept :exec
DELETE FROM iam_custom_role_permissions
WHERE
	role_id = @role_id
	AND NOT (permission = ANY (@keep_permissions::TEXT[]))
;

-- name: GetBindingByID :one
SELECT
	*
FROM
	iam_bindings
WHERE
	id = @id
;

-- name: FindActiveAutomatedBinding :one
SELECT
	*
FROM
	iam_bindings
WHERE
	revoked_at IS NULL
	AND source = @source
	AND source_key = @source_key
	AND principal_kind = @principal_kind
	AND COALESCE(
		user_id::TEXT,
		service_account_id::TEXT,
		LOWER(github_repository_name)
	) = COALESCE(
		(sqlc.narg('user_id')::UUID)::TEXT,
		(sqlc.narg('service_account_id')::UUID)::TEXT,
		LOWER(sqlc.narg('github_repository_name')::TEXT)
	)
	AND role_id = @role_id
	AND scope_type = @scope_type
	AND COALESCE(scope_team_slug::TEXT, '') = COALESCE((sqlc.narg('scope_team_slug')::slug)::TEXT, '')
;

-- name: CreateBinding :one
INSERT INTO
	iam_bindings (
		principal_kind,
		user_id,
		service_account_id,
		github_repository_name,
		github_repository_id,
		role_id,
		scope_type,
		scope_team_slug,
		condition_cel,
		expires_at,
		sync_external,
		source,
		source_key,
		issued_by_kind,
		issued_by_identity,
		issued_by_user_id
	)
VALUES
	(
		@principal_kind,
		sqlc.narg('user_id'),
		sqlc.narg('service_account_id'),
		sqlc.narg('github_repository_name'),
		sqlc.narg('github_repository_id'),
		@role_id,
		@scope_type,
		sqlc.narg('scope_team_slug'),
		sqlc.narg('condition_cel'),
		sqlc.narg('expires_at'),
		@sync_external,
		@source,
		@source_key,
		@issued_by_kind,
		@issued_by_identity,
		sqlc.narg('issued_by_user_id')
	)
RETURNING
	*
;

-- name: InsertBindingLimit :one
INSERT INTO
	iam_binding_limits (
		binding_id,
		permission,
		source_binding_id,
		limit_scope_type,
		limit_team_slug,
		limit_condition_cel,
		max_expires_at
	)
VALUES
	(
		@binding_id,
		@permission,
		sqlc.narg('source_binding_id'),
		@limit_scope_type,
		sqlc.narg('limit_team_slug'),
		sqlc.narg('limit_condition_cel'),
		sqlc.narg('max_expires_at')
	)
RETURNING
	*
;

-- name: DeleteBindingLimits :exec
DELETE FROM iam_binding_limits
WHERE
	binding_id = @binding_id
;

-- name: ListLimitsForBindings :many
SELECT
	*
FROM
	iam_binding_limits
WHERE
	binding_id = ANY (@binding_ids::UUID[])
ORDER BY
	binding_id ASC,
	permission ASC,
	id ASC
;

-- name: UpdateBindingConditionAndExpiry :one
UPDATE iam_bindings
SET
	condition_cel = sqlc.narg('condition_cel'),
	expires_at = sqlc.narg('expires_at'),
	sync_external = @sync_external,
	issued_by_kind = @issued_by_kind,
	issued_by_identity = @issued_by_identity,
	issued_by_user_id = sqlc.narg('issued_by_user_id'),
	revision = revision + 1
WHERE
	id = @id
	AND revoked_at IS NULL
RETURNING
	*
;

-- name: RevokeBinding :one
UPDATE iam_bindings
SET
	revoked_at = @revoked_at,
	revoked_by_kind = @revoked_by_kind,
	revoked_by_identity = @revoked_by_identity,
	revoke_reason = sqlc.narg('revoke_reason'),
	revision = revision + 1
WHERE
	id = @id
	AND revoked_at IS NULL
RETURNING
	*
;

-- name: RevokeAutomatedUserBindingsNotInSet :many
WITH
	revoked AS (
		UPDATE iam_bindings
		SET
			revoked_at = @revoked_at,
			revoked_by_kind = 'SYSTEM',
			revoked_by_identity = @actor_identity::TEXT,
			revoke_reason = @revoke_reason,
			revision = revision + 1
		WHERE
			revoked_at IS NULL
			AND source = @source
			AND source_key = @source_key
			AND principal_kind = 'USER'
			AND role_id = @role_id
			AND scope_type = @scope_type
			AND COALESCE(scope_team_slug::TEXT, '') = COALESCE((sqlc.narg('scope_team_slug')::slug)::TEXT, '')
			AND NOT (user_id = ANY (@keep_user_ids::UUID[]))
		RETURNING
			*
	)
SELECT
	*
FROM
	revoked
ORDER BY
	id ASC
;

-- name: PinRepositoryIDOnBindings :exec
UPDATE iam_bindings
SET
	github_repository_id = @github_repository_id,
	revision = revision + 1
WHERE
	principal_kind = 'GITHUB_REPOSITORY'
	AND LOWER(github_repository_name) = LOWER(@github_repository_name)
	AND github_repository_id IS NULL
	AND NOT EXISTS (
		SELECT
			1
		FROM
			iam_bindings existing
		WHERE
			existing.principal_kind = 'GITHUB_REPOSITORY'
			AND LOWER(existing.github_repository_name) = LOWER(@github_repository_name)
			AND existing.github_repository_id IS NOT NULL
			AND existing.github_repository_id <> @github_repository_id
	)
;

-- name: ListApplicableBindingsForUser :many
SELECT
	*
FROM
	iam_bindings
WHERE
	principal_kind = 'USER'
	AND user_id = @user_id
	AND revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
	AND (
		scope_type = 'TENANT'
		OR (
			scope_type = 'TEAM'
			AND scope_team_slug = ANY (@team_slugs::slug[])
		)
	)
ORDER BY
	created_at ASC,
	id ASC
;

-- name: ListApplicableBindingsForServiceAccount :many
SELECT
	*
FROM
	iam_bindings
WHERE
	principal_kind = 'SERVICE_ACCOUNT'
	AND service_account_id = @service_account_id
	AND revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
	AND (
		scope_type = 'TENANT'
		OR (
			scope_type = 'TEAM'
			AND scope_team_slug = ANY (@team_slugs::slug[])
		)
	)
ORDER BY
	created_at ASC,
	id ASC
;

-- name: ListApplicableBindingsForRepository :many
SELECT
	*
FROM
	iam_bindings
WHERE
	principal_kind = 'GITHUB_REPOSITORY'
	AND revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
	AND (
		(
			@github_repository_id::TEXT <> ''
			AND github_repository_id = @github_repository_id::TEXT
		)
		OR (
			github_repository_id IS NULL
			AND LOWER(github_repository_name) = LOWER(@github_repository_name::TEXT)
		)
	)
	AND (
		scope_type = 'TENANT'
		OR (
			scope_type = 'TEAM'
			AND scope_team_slug = ANY (@team_slugs::slug[])
		)
	)
ORDER BY
	created_at ASC,
	id ASC
;

-- name: ListAllActiveBindingsForUser :many
SELECT
	*
FROM
	iam_bindings
WHERE
	principal_kind = 'USER'
	AND user_id = @user_id
	AND revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
ORDER BY
	created_at ASC,
	id ASC
;

-- name: ListAllActiveBindingsForServiceAccount :many
SELECT
	*
FROM
	iam_bindings
WHERE
	principal_kind = 'SERVICE_ACCOUNT'
	AND service_account_id = @service_account_id
	AND revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
ORDER BY
	created_at ASC,
	id ASC
;

-- name: HasActiveDirectTeamAccess :one
SELECT
	EXISTS (
		SELECT
			1
		FROM
			iam_bindings
		WHERE
			scope_type = 'TEAM'
			AND scope_team_slug = @team_slug::slug
			AND revoked_at IS NULL
			AND (
				expires_at IS NULL
				OR @eval_time::TIMESTAMPTZ < expires_at
			)
			AND (
				(
					@principal_kind::TEXT = 'USER'
					AND principal_kind = 'USER'
					AND user_id = sqlc.narg('user_id')
				)
				OR (
					@principal_kind::TEXT = 'SERVICE_ACCOUNT'
					AND principal_kind = 'SERVICE_ACCOUNT'
					AND service_account_id = sqlc.narg('service_account_id')
				)
				OR (
					@principal_kind::TEXT = 'GITHUB_REPOSITORY'
					AND principal_kind = 'GITHUB_REPOSITORY'
					AND (
						(
							sqlc.narg('github_repository_id')::TEXT IS NOT NULL
							AND github_repository_id = sqlc.narg('github_repository_id')
						)
						OR (
							github_repository_id IS NULL
							AND LOWER(github_repository_name) = LOWER(sqlc.narg('github_repository_name'))
						)
					)
				)
			)
	)::BOOLEAN
;

-- name: ListDistinctDirectTeamMemberUsers :many
SELECT DISTINCT
	u.id,
	u.email,
	u.name,
	BOOL_OR(b.sync_external)::BOOLEAN AS sync_external
FROM
	iam_bindings b
	JOIN users u ON u.id = b.user_id
WHERE
	b.principal_kind = 'USER'
	AND b.scope_type = 'TEAM'
	AND b.scope_team_slug = @team_slug::slug
	AND b.revoked_at IS NULL
	AND (
		b.expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < b.expires_at
	)
GROUP BY
	u.id,
	u.email,
	u.name
ORDER BY
	u.email ASC,
	u.id ASC
;

-- name: ListBindingsInScope :many
SELECT
	*
FROM
	iam_bindings
WHERE
	scope_type = @scope_type
	AND COALESCE(scope_team_slug::TEXT, '') = COALESCE((sqlc.narg('scope_team_slug')::slug)::TEXT, '')
	AND (
		@include_historical::BOOLEAN
		OR (
			revoked_at IS NULL
			AND (
				expires_at IS NULL
				OR @eval_time::TIMESTAMPTZ < expires_at
			)
		)
	)
ORDER BY
	created_at DESC,
	id ASC
;

-- name: InsertAuditEntry :one
INSERT INTO
	iam_audit_entries (
		actor_kind,
		actor_identity,
		action,
		scope_type,
		scope_team_slug,
		target_role_id,
		target_binding_id,
		details
	)
VALUES
	(
		@actor_kind,
		@actor_identity,
		@action,
		@scope_type,
		sqlc.narg('scope_team_slug'),
		sqlc.narg('target_role_id'),
		sqlc.narg('target_binding_id'),
		@details
	)
RETURNING
	*
;

-- name: ListAuditEntries :many
SELECT
	*
FROM
	iam_audit_entries
WHERE
	sqlc.narg('scope_team_slug')::slug IS NULL
	OR scope_team_slug = sqlc.narg('scope_team_slug')::slug
ORDER BY
	created_at DESC,
	id ASC
LIMIT
	sqlc.arg('limit')
OFFSET
	sqlc.arg('offset')
;
