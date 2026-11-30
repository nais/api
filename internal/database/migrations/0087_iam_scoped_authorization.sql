-- +goose Up
ALTER TABLE team_repositories
ADD COLUMN github_repository_id TEXT CHECK (
	github_repository_id IS NULL
	OR BTRIM(github_repository_id) <> ''
)
;

CREATE INDEX idx_team_repositories_repo_id ON team_repositories (github_repository_id)
WHERE
	github_repository_id IS NOT NULL
;

CREATE TABLE iam_custom_roles (
	id UUID PRIMARY KEY DEFAULT GEN_RANDOM_UUID() CHECK (
		SUBSTRING(id::TEXT, 1, 24) <> '00000000-0000-4000-8000-'
	),
	owner_scope TEXT NOT NULL CHECK (owner_scope IN ('TENANT', 'TEAM')),
	owner_team_slug slug REFERENCES teams (slug) ON DELETE CASCADE,
	name TEXT NOT NULL CHECK (
		BTRIM(name) <> ''
		AND CHAR_LENGTH(name) <= 120
	),
	description TEXT NOT NULL DEFAULT '',
	revision BIGINT NOT NULL DEFAULT 1 CHECK (revision >= 1),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	CONSTRAINT iam_custom_roles_owner_team_check CHECK (
		(
			owner_scope = 'TEAM'
			AND owner_team_slug IS NOT NULL
		)
		OR (
			owner_scope = 'TENANT'
			AND owner_team_slug IS NULL
		)
	)
)
;

CREATE UNIQUE INDEX iam_custom_roles_tenant_name_idx ON iam_custom_roles (LOWER(name))
WHERE
	owner_scope = 'TENANT'
;

CREATE UNIQUE INDEX iam_custom_roles_team_name_idx ON iam_custom_roles (owner_team_slug, LOWER(name))
WHERE
	owner_scope = 'TEAM'
;

CREATE TRIGGER iam_custom_roles_updated_at
BEFORE UPDATE ON iam_custom_roles FOR EACH ROW
EXECUTE FUNCTION set_updated_at ()
;

CREATE TABLE iam_custom_role_permissions (
	role_id UUID NOT NULL REFERENCES iam_custom_roles (id) ON DELETE CASCADE,
	permission TEXT NOT NULL CHECK (BTRIM(permission) <> ''),
	can_delegate BOOLEAN NOT NULL DEFAULT FALSE,
	PRIMARY KEY (role_id, permission)
)
;

CREATE TABLE iam_bindings (
	id UUID PRIMARY KEY DEFAULT GEN_RANDOM_UUID(),
	principal_kind TEXT NOT NULL CHECK (
		principal_kind IN ('USER', 'SERVICE_ACCOUNT', 'GITHUB_REPOSITORY')
	),
	user_id UUID REFERENCES users (id) ON DELETE CASCADE,
	service_account_id UUID REFERENCES service_accounts (id) ON DELETE CASCADE,
	github_repository_name TEXT,
	github_repository_id TEXT,
	role_id UUID NOT NULL,
	scope_type TEXT NOT NULL CHECK (scope_type IN ('TENANT', 'TEAM', 'RESOURCE')),
	scope_team_slug slug REFERENCES teams (slug) ON DELETE CASCADE,
	scope_resource_kind TEXT,
	scope_resource_uid TEXT,
	condition_cel TEXT CHECK (
		condition_cel IS NULL
		OR BTRIM(condition_cel) <> ''
	),
	expires_at TIMESTAMPTZ,
	sync_external BOOLEAN NOT NULL DEFAULT FALSE,
	source TEXT NOT NULL CHECK (
		source IN (
			'MANUAL',
			'DIRECTORY_SYNC',
			'LINKED_REPOSITORY',
			'BOOTSTRAP',
			'MIGRATION_BACKFILL'
		)
	),
	source_key TEXT NOT NULL DEFAULT '',
	issued_by_kind TEXT NOT NULL CHECK (
		issued_by_kind IN ('USER', 'SERVICE_ACCOUNT', 'SYSTEM')
	),
	issued_by_identity TEXT NOT NULL CHECK (BTRIM(issued_by_identity) <> ''),
	issued_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
	revoked_at TIMESTAMPTZ,
	revoked_by_kind TEXT CHECK (
		revoked_by_kind IS NULL
		OR revoked_by_kind IN ('USER', 'SERVICE_ACCOUNT', 'SYSTEM')
	),
	revoked_by_identity TEXT,
	revoke_reason TEXT,
	revision BIGINT NOT NULL DEFAULT 1 CHECK (revision >= 1),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	CONSTRAINT iam_bindings_principal_check CHECK (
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
	),
	CONSTRAINT iam_bindings_scope_check CHECK (
		(
			scope_type = 'TENANT'
			AND scope_team_slug IS NULL
			AND scope_resource_kind IS NULL
			AND scope_resource_uid IS NULL
		)
		OR (
			scope_type = 'TEAM'
			AND scope_team_slug IS NOT NULL
			AND scope_resource_kind IS NULL
			AND scope_resource_uid IS NULL
		)
	),
	CONSTRAINT iam_bindings_sync_external_check CHECK (
		NOT sync_external
		OR (
			principal_kind = 'USER'
			AND scope_type = 'TEAM'
			AND condition_cel IS NULL
			AND expires_at IS NULL
		)
	),
	CONSTRAINT iam_bindings_revocation_check CHECK (
		(
			revoked_at IS NULL
			AND revoked_by_kind IS NULL
			AND revoked_by_identity IS NULL
		)
		OR (
			revoked_at IS NOT NULL
			AND revoked_by_kind IS NOT NULL
			AND revoked_by_identity IS NOT NULL
			AND BTRIM(revoked_by_identity) <> ''
		)
	)
)
;

CREATE TRIGGER iam_bindings_updated_at
BEFORE UPDATE ON iam_bindings FOR EACH ROW
EXECUTE FUNCTION set_updated_at ()
;

CREATE UNIQUE INDEX iam_bindings_automated_source_idx ON iam_bindings (
	source,
	source_key,
	principal_kind,
	COALESCE(
		user_id::TEXT,
		service_account_id::TEXT,
		LOWER(github_repository_name)
	),
	role_id,
	scope_type,
	COALESCE(scope_team_slug::TEXT, '')
)
WHERE
	revoked_at IS NULL
	AND source <> 'MANUAL'
;

CREATE INDEX idx_iam_bindings_active_user ON iam_bindings (user_id, scope_type, scope_team_slug)
WHERE
	revoked_at IS NULL
	AND principal_kind = 'USER'
;

CREATE INDEX idx_iam_bindings_active_sa ON iam_bindings (service_account_id, scope_type, scope_team_slug)
WHERE
	revoked_at IS NULL
	AND principal_kind = 'SERVICE_ACCOUNT'
;

CREATE INDEX idx_iam_bindings_active_repo_id ON iam_bindings (github_repository_id, scope_type, scope_team_slug)
WHERE
	revoked_at IS NULL
	AND principal_kind = 'GITHUB_REPOSITORY'
	AND github_repository_id IS NOT NULL
;

CREATE INDEX idx_iam_bindings_active_repo_name ON iam_bindings (
	github_repository_name,
	scope_type,
	scope_team_slug
)
WHERE
	revoked_at IS NULL
	AND principal_kind = 'GITHUB_REPOSITORY'
;

CREATE INDEX idx_iam_bindings_team_roster ON iam_bindings (scope_team_slug, principal_kind)
WHERE
	revoked_at IS NULL
	AND scope_type = 'TEAM'
;

CREATE INDEX idx_iam_bindings_role_id ON iam_bindings (role_id)
WHERE
	revoked_at IS NULL
;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION validate_iam_binding () RETURNS TRIGGER AS $$
DECLARE
	role_owner_scope TEXT;
	role_owner_team slug;
	sa_team slug;
BEGIN
	IF SUBSTRING(NEW.role_id::TEXT, 1, 24) <> '00000000-0000-4000-8000-' THEN
		SELECT owner_scope, owner_team_slug
		INTO role_owner_scope, role_owner_team
		FROM iam_custom_roles
		WHERE id = NEW.role_id;

		IF NOT FOUND THEN
			RAISE EXCEPTION 'IAM custom role % does not exist', NEW.role_id;
		END IF;

		IF role_owner_scope = 'TEAM' THEN
			IF NEW.scope_type <> 'TEAM' OR NEW.scope_team_slug IS DISTINCT FROM role_owner_team THEN
				RAISE EXCEPTION 'Team role % owned by % cannot be bound at scope % (%)',
					NEW.role_id, role_owner_team, NEW.scope_type, NEW.scope_team_slug;
			END IF;
		END IF;
	END IF;

	IF NEW.principal_kind = 'SERVICE_ACCOUNT' THEN
		SELECT team_slug INTO sa_team
		FROM service_accounts
		WHERE id = NEW.service_account_id;

		IF sa_team IS NOT NULL AND (NEW.scope_type <> 'TEAM' OR NEW.scope_team_slug IS DISTINCT FROM sa_team) THEN
			RAISE EXCEPTION 'Team service account % owned by % cannot be bound outside its team',
				NEW.service_account_id, sa_team;
		END IF;
	END IF;

	RETURN NEW;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
CREATE TRIGGER iam_bindings_validate_trigger
BEFORE INSERT OR UPDATE ON iam_bindings FOR EACH ROW
EXECUTE FUNCTION validate_iam_binding ()
;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION prevent_bound_custom_role_delete () RETURNS TRIGGER AS $$
BEGIN
	IF EXISTS (
		SELECT 1
		FROM iam_bindings
		WHERE role_id = OLD.id
			AND revoked_at IS NULL
	) THEN
		RAISE EXCEPTION 'Custom role % cannot be deleted while active bindings reference it', OLD.id;
	END IF;

	RETURN OLD;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
CREATE TRIGGER iam_custom_roles_prevent_bound_delete_trigger
BEFORE DELETE ON iam_custom_roles FOR EACH ROW
EXECUTE FUNCTION prevent_bound_custom_role_delete ()
;

CREATE TABLE iam_binding_limits (
	id UUID PRIMARY KEY DEFAULT GEN_RANDOM_UUID(),
	binding_id UUID NOT NULL REFERENCES iam_bindings (id) ON DELETE CASCADE,
	permission TEXT NOT NULL CHECK (BTRIM(permission) <> ''),
	can_delegate BOOLEAN NOT NULL DEFAULT FALSE,
	source_binding_id UUID REFERENCES iam_bindings (id) ON DELETE SET NULL,
	limit_scope_type TEXT NOT NULL CHECK (limit_scope_type IN ('TENANT', 'TEAM')),
	limit_team_slug slug REFERENCES teams (slug) ON DELETE CASCADE,
	limit_condition_cel TEXT CHECK (
		limit_condition_cel IS NULL
		OR BTRIM(limit_condition_cel) <> ''
	),
	max_expires_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	CONSTRAINT iam_binding_limits_scope_check CHECK (
		(
			limit_scope_type = 'TENANT'
			AND limit_team_slug IS NULL
		)
		OR (
			limit_scope_type = 'TEAM'
			AND limit_team_slug IS NOT NULL
		)
	)
)
;

CREATE INDEX idx_iam_binding_limits_binding_perm ON iam_binding_limits (binding_id, permission)
;

CREATE TABLE iam_audit_entries (
	id UUID PRIMARY KEY DEFAULT GEN_RANDOM_UUID(),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	actor_kind TEXT NOT NULL CHECK (
		actor_kind IN ('USER', 'SERVICE_ACCOUNT', 'SYSTEM')
	),
	actor_identity TEXT NOT NULL CHECK (BTRIM(actor_identity) <> ''),
	action TEXT NOT NULL CHECK (BTRIM(action) <> ''),
	scope_type TEXT NOT NULL CHECK (scope_type IN ('TENANT', 'TEAM')),
	scope_team_slug slug,
	target_role_id UUID,
	target_binding_id UUID,
	details JSONB NOT NULL DEFAULT '{}'::JSONB
)
;

CREATE INDEX idx_iam_audit_entries_team ON iam_audit_entries (scope_team_slug, created_at DESC)
WHERE
	scope_team_slug IS NOT NULL
;

CREATE INDEX idx_iam_audit_entries_created_at ON iam_audit_entries (created_at DESC)
;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_user_deletion () RETURNS TRIGGER AS $$
BEGIN
	INSERT INTO activity_log_entries (actor, action, resource_type, resource_name, team_slug, data, environment)
	SELECT DISTINCT
		'system' AS actor,
		'REMOVED' AS action,
		'TEAM' AS resource_type,
		teams_for_user.team_slug AS resource_name,
		teams_for_user.team_slug AS team_slug,
		jsonb_build_object(
			'userID', OLD.id,
			'userEmail', OLD.email
		)::text::bytea AS data,
		NULL AS environment
	FROM (
		SELECT ur.target_team_slug AS team_slug
		FROM user_roles ur
		WHERE ur.user_id = OLD.id AND ur.target_team_slug IS NOT NULL
		UNION
		SELECT b.scope_team_slug AS team_slug
		FROM iam_bindings b
		WHERE b.principal_kind = 'USER'
			AND b.user_id = OLD.id
			AND b.scope_type = 'TEAM'
			AND b.scope_team_slug IS NOT NULL
			AND b.revoked_at IS NULL
			AND (b.expires_at IS NULL OR NOW() < b.expires_at)
	) AS teams_for_user;

	RETURN OLD;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_user_deletion () RETURNS TRIGGER AS $$
BEGIN
	INSERT INTO activity_log_entries (actor, action, resource_type, resource_name, team_slug, data, environment)
	SELECT DISTINCT
		'system' AS actor,
		'REMOVED' AS action,
		'TEAM' AS resource_type,
		ur.target_team_slug AS resource_name,
		ur.target_team_slug AS team_slug,
		jsonb_build_object(
			'userID', OLD.id,
			'userEmail', OLD.email
		)::text::bytea AS data,
		NULL AS environment
	FROM user_roles ur
	WHERE ur.user_id = OLD.id AND ur.target_team_slug IS NOT NULL;

	RETURN OLD;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
DROP TABLE IF EXISTS iam_audit_entries
;

DROP TABLE IF EXISTS iam_binding_limits
;

DROP TRIGGER IF EXISTS iam_custom_roles_prevent_bound_delete_trigger ON iam_custom_roles
;

DROP FUNCTION IF EXISTS prevent_bound_custom_role_delete ()
;

DROP TRIGGER IF EXISTS iam_bindings_validate_trigger ON iam_bindings
;

DROP FUNCTION IF EXISTS validate_iam_binding ()
;

DROP TABLE IF EXISTS iam_bindings
;

DROP TABLE IF EXISTS iam_custom_role_permissions
;

DROP TABLE IF EXISTS iam_custom_roles
;

DROP INDEX IF EXISTS idx_team_repositories_repo_id
;

ALTER TABLE team_repositories
DROP COLUMN IF EXISTS github_repository_id
;
