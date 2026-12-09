-- name: GetCustomRoleByID :one
SELECT
	*
FROM
	iam_custom_roles
WHERE
	id = @id
;

-- name: LockCustomRole :one
SELECT
	*
FROM
	iam_custom_roles
WHERE
	id = @id
FOR UPDATE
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

-- name: AddCustomRolePermission :exec
INSERT INTO
	iam_custom_role_permissions (role_id, permission)
VALUES
	(@role_id, @permission)
ON CONFLICT (role_id, permission) DO NOTHING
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
		granted_permissions,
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
		@granted_permissions,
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

-- name: UpdateEditableBinding :one
UPDATE iam_bindings
SET
	granted_permissions = @granted_permissions,
	condition_cel = sqlc.narg('condition_cel'),
	expires_at = sqlc.narg('expires_at'),
	sync_external = @sync_external,
	source = 'MANUAL',
	source_key = '',
	issued_by_kind = @issued_by_kind,
	issued_by_identity = @issued_by_identity,
	issued_by_user_id = sqlc.narg('issued_by_user_id'),
	revision = revision + 1
WHERE
	id = @id
	AND revoked_at IS NULL
	AND revision = @expected_revision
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
	AND (
		sqlc.narg('expected_revision')::BIGINT IS NULL
		OR revision = sqlc.narg('expected_revision')::BIGINT
	)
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

-- name: ListApplicablePolicy :many
SELECT
	sqlc.embed(iam_bindings),
	ARRAY(
		SELECT
			rp.permission
		FROM
			iam_custom_role_permissions AS rp
		WHERE
			rp.role_id = iam_bindings.role_id
	)::TEXT[] AS custom_role_permissions
FROM
	iam_bindings
WHERE
	revoked_at IS NULL
	AND (
		expires_at IS NULL
		OR @eval_time::TIMESTAMPTZ < expires_at
	)
	AND (
		(
			@principal_kind::TEXT = 'USER'
			AND (
				(
					iam_bindings.principal_kind = 'USER'
					AND iam_bindings.user_id = sqlc.narg('user_id')
				)
				OR principal_kind = 'ALL_USERS'
				OR (
					principal_kind = 'TENANT_USERS'
					AND EXISTS (
						SELECT
							1
						FROM
							users
						WHERE
							users.id = sqlc.narg('user_id')
							AND (
								users.source IS NULL
								OR users.source = 'TENANT'
							)
					)
				)
				OR (
					principal_kind IN ('TEAM_OWNERS', 'TEAM_MEMBERS')
					AND EXISTS (
						SELECT
							1
						FROM
							user_roles
						WHERE
							user_roles.user_id = sqlc.narg('user_id')
							AND user_roles.target_team_slug = iam_bindings.scope_team_slug
							AND user_roles.role_name = CASE iam_bindings.principal_kind
								WHEN 'TEAM_OWNERS' THEN 'Team owner'
								WHEN 'TEAM_MEMBERS' THEN 'Team member'
							END
					)
				)
			)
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
					@github_repository_id::TEXT <> ''
					AND github_repository_id = @github_repository_id::TEXT
				)
				OR (
					github_repository_id IS NULL
					AND LOWER(github_repository_name) = LOWER(@github_repository_name::TEXT)
				)
			)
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
	iam_bindings.created_at ASC,
	iam_bindings.id ASC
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

-- name: AccessGrantTeamExists :one
SELECT EXISTS (
	SELECT 1 FROM teams WHERE slug = @team_slug::slug
);

-- name: ListBindingsInScope :many
SELECT
	*
FROM
	iam_bindings
WHERE
	scope_type = @scope_type
	AND COALESCE(scope_team_slug::TEXT, '') = COALESCE((sqlc.narg('scope_team_slug')::slug)::TEXT, '')
	AND (
		sqlc.narg('principal_kind')::TEXT IS NULL
		OR principal_kind = sqlc.narg('principal_kind')::TEXT
	)
	AND (
		sqlc.narg('user_id')::UUID IS NULL
		OR user_id = sqlc.narg('user_id')
	)
	AND (
		sqlc.narg('service_account_id')::UUID IS NULL
		OR service_account_id = sqlc.narg('service_account_id')
	)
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

-- name: ListAccessGrantRecipientLabels :many
SELECT
	id,
	'USER'::TEXT AS principal_kind,
	COALESCE(NULLIF(name, ''), email)::TEXT AS label,
	(
		STRPOS(
			LOWER(CONCAT_WS(' ', name, email)),
			LOWER(@search::TEXT)
		) > 0
	)::BOOLEAN AS matches_search
FROM
	users
WHERE
	id = ANY (@user_ids::UUID[])
UNION ALL
SELECT
	id,
	'SERVICE_ACCOUNT'::TEXT AS principal_kind,
	name AS label,
	(STRPOS(LOWER(name), LOWER(@search::TEXT)) > 0)::BOOLEAN AS matches_search
FROM
	service_accounts
WHERE
	id = ANY (@service_account_ids::UUID[])
ORDER BY
	principal_kind,
	id
;

-- name: LockRecipientGrants :exec
SELECT
	PG_ADVISORY_XACT_LOCK(HASHTEXTEXTENDED (@lock_key::TEXT, 0))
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
