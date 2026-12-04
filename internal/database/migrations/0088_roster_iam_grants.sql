-- +goose Up
INSERT INTO
	roles (name, description)
VALUES
	(
		'Team viewer',
		'Read-only team membership without external group access.'
	)
;

ALTER TABLE iam_bindings
DROP CONSTRAINT iam_bindings_principal_kind_check,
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

-- Roster membership is resolved at evaluation time, not copied to personal grants.
UPDATE iam_bindings
SET
	revoked_at = NOW(),
	revoked_by_kind = 'SYSTEM',
	revoked_by_identity = 'roster-grant-migration',
	revoke_reason = 'replaced by roster-backed grants',
	revision = revision + 1
WHERE
	revoked_at IS NULL
	AND source = 'MIGRATION_BACKFILL'
	AND source_key = 'legacy_user_roles'
	AND principal_kind = 'USER'
	AND scope_type = 'TEAM'
	AND role_id IN (
		'00000000-0000-4000-8000-000000000002',
		'00000000-0000-4000-8000-000000000003'
	)
;

-- Permission sets come from the built-in role definitions at evaluation time.
-- +goose StatementBegin
CREATE FUNCTION seed_team_iam_grants (
	team_slug slug,
	include_member_secret_access BOOLEAN
) RETURNS VOID AS $$
BEGIN
	INSERT INTO iam_bindings (
		principal_kind, role_id, granted_permissions, scope_type, scope_team_slug,
		source, source_key, issued_by_kind, issued_by_identity
	)
	SELECT audience, role_id::UUID, permissions, 'TEAM', team_slug,
		source, 'team_defaults', 'SYSTEM', 'team-defaults'
	FROM (VALUES
		('TEAM_OWNERS', '00000000-0000-4000-8000-000000000002', ARRAY[]::TEXT[], 'BOOTSTRAP'),
		('TEAM_MEMBERS', '00000000-0000-4000-8000-000000000003', ARRAY[]::TEXT[], 'BOOTSTRAP'),
		('TEAM_OWNERS', '00000000-0000-4000-8000-000000000011', ARRAY['secrets.read_values'], 'MANUAL'),
		('TEAM_MEMBERS', '00000000-0000-4000-8000-000000000011', ARRAY['secrets.read_values'], 'MANUAL')
	) AS defaults(audience, role_id, permissions, source)
	WHERE include_member_secret_access OR audience <> 'TEAM_MEMBERS' OR source <> 'MANUAL';
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
-- Only teams that already exist retain the previous member secret-viewing default.
SELECT
	seed_team_iam_grants (slug, TRUE)
FROM
	teams
;

-- +goose StatementBegin
CREATE FUNCTION seed_new_team_iam_grants () RETURNS TRIGGER AS $$
BEGIN
	PERFORM seed_team_iam_grants(NEW.slug, FALSE);
	RETURN NEW;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
CREATE TRIGGER teams_seed_iam_grants
AFTER INSERT ON teams FOR EACH ROW
EXECUTE FUNCTION seed_new_team_iam_grants ()
;

-- +goose Down
DROP TRIGGER teams_seed_iam_grants ON teams
;

DROP FUNCTION seed_new_team_iam_grants ()
;

DROP FUNCTION seed_team_iam_grants (slug, BOOLEAN)
;

DELETE FROM iam_bindings
WHERE
	principal_kind IN ('ALL_USERS', 'TEAM_OWNERS', 'TEAM_MEMBERS')
;

DELETE FROM roles
WHERE
	name = 'Team viewer'
;

ALTER TABLE iam_bindings
DROP CONSTRAINT iam_bindings_principal_check,
ADD CONSTRAINT iam_bindings_principal_kind_check CHECK (
	principal_kind IN ('USER', 'SERVICE_ACCOUNT', 'GITHUB_REPOSITORY')
),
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
)
;
