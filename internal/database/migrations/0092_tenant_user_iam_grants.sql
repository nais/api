-- +goose Up
ALTER TABLE iam_bindings
DROP CONSTRAINT iam_bindings_principal_check,
ADD CONSTRAINT iam_bindings_principal_check CHECK (
	(
		principal_kind = 'USER'
		AND user_id IS NOT NULL
		AND service_account_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
	OR (
		principal_kind = 'SERVICE_ACCOUNT'
		AND service_account_id IS NOT NULL
		AND user_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
	OR (
		principal_kind = 'GITHUB_REPOSITORY'
		AND github_repository_name IS NOT NULL
		AND BTRIM(github_repository_name) <> ''
		AND (
			github_repository_id IS NULL
			OR BTRIM(github_repository_id) <> ''
		)
		AND user_id IS NULL
		AND service_account_id IS NULL
	)
	OR (
		(
			principal_kind = 'ALL_USERS'
			OR (
				principal_kind IN ('TEAM_OWNERS', 'TEAM_MEMBERS')
				AND scope_type = 'TEAM'
			)
			OR (
				principal_kind = 'TENANT_USERS'
				AND scope_type = 'TENANT'
			)
		)
		AND user_id IS NULL
		AND service_account_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
)
;

-- Keep explicit grants unchanged and replace only the automated personal defaults.
UPDATE iam_bindings
SET
	revoked_at = NOW(),
	revoked_by_kind = 'SYSTEM',
	revoked_by_identity = 'tenant-grant-migration',
	revoke_reason = 'replaced by the tenant user group grant',
	revision = revision + 1
WHERE
	revoked_at IS NULL
	AND source = 'MIGRATION_BACKFILL'
	AND source_key = 'legacy_user_roles'
	AND principal_kind = 'USER'
	AND scope_type = 'TENANT'
	AND role_id = '00000000-0000-4000-8000-000000000007'
;

INSERT INTO
	iam_bindings (
		principal_kind,
		role_id,
		granted_permissions,
		scope_type,
		source,
		source_key,
		issued_by_kind,
		issued_by_identity
	)
VALUES
	(
		'TENANT_USERS',
		'00000000-0000-4000-8000-000000000007',
		ARRAY['teams.create'],
		'TENANT',
		'MANUAL',
		'tenant_defaults',
		'SYSTEM',
		'tenant-defaults'
	)
;

-- +goose Down
DELETE FROM iam_bindings
WHERE
	principal_kind = 'TENANT_USERS'
;

UPDATE iam_bindings
SET
	revoked_at = NULL,
	revoked_by_kind = NULL,
	revoked_by_identity = NULL,
	revoke_reason = NULL,
	revision = revision + 1
WHERE
	revoked_by_identity = 'tenant-grant-migration'
	AND revoke_reason = 'replaced by the tenant user group grant'
	AND EXISTS (
		SELECT
			1
		FROM
			user_roles
		WHERE
			user_roles.user_id = iam_bindings.user_id
			AND user_roles.role_name = 'Team creator'
			AND user_roles.target_team_slug IS NULL
	)
;

ALTER TABLE iam_bindings
DROP CONSTRAINT iam_bindings_principal_check,
ADD CONSTRAINT iam_bindings_principal_check CHECK (
	(
		principal_kind = 'USER'
		AND user_id IS NOT NULL
		AND service_account_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
	OR (
		principal_kind = 'SERVICE_ACCOUNT'
		AND service_account_id IS NOT NULL
		AND user_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
	OR (
		principal_kind = 'GITHUB_REPOSITORY'
		AND github_repository_name IS NOT NULL
		AND BTRIM(github_repository_name) <> ''
		AND (
			github_repository_id IS NULL
			OR BTRIM(github_repository_id) <> ''
		)
		AND user_id IS NULL
		AND service_account_id IS NULL
	)
	OR (
		(
			principal_kind = 'ALL_USERS'
			OR (
				principal_kind IN ('TEAM_OWNERS', 'TEAM_MEMBERS')
				AND scope_type = 'TEAM'
			)
		)
		AND user_id IS NULL
		AND service_account_id IS NULL
		AND github_repository_name IS NULL
		AND github_repository_id IS NULL
	)
)
;
