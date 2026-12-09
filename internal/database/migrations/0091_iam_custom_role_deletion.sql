-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION validate_iam_binding () RETURNS TRIGGER AS $$
DECLARE
	role_owner_scope TEXT;
	role_owner_team slug;
	sa_team slug;
BEGIN
	IF SUBSTRING(NEW.role_id::TEXT, 1, 24) <> '00000000-0000-4000-8000-' THEN
		-- Hold the role until the grant transaction ends, so deletion cannot miss a concurrent grant.
		SELECT owner_scope, owner_team_slug
		INTO role_owner_scope, role_owner_team
		FROM iam_custom_roles
		WHERE id = NEW.role_id
		FOR KEY SHARE;

		IF NOT FOUND THEN
			-- A historical grant may outlive its role, including updates from foreign-key actions.
			IF TG_OP <> 'UPDATE' OR NEW.role_id IS DISTINCT FROM OLD.role_id OR (
				NEW.revoked_at IS NULL AND (NEW.expires_at IS NULL OR NEW.expires_at > CLOCK_TIMESTAMP())
			) THEN
				RAISE EXCEPTION 'IAM custom role % does not exist', NEW.role_id;
			END IF;
		ELSIF role_owner_scope = 'TEAM' THEN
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
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION prevent_bound_custom_role_delete () RETURNS TRIGGER AS $$
DECLARE
	checked_at TIMESTAMPTZ := CLOCK_TIMESTAMP();
BEGIN
	IF EXISTS (
		SELECT 1
		FROM iam_bindings
		WHERE role_id = OLD.id
			AND revoked_at IS NULL
			AND (expires_at IS NULL OR expires_at > checked_at)
	) THEN
		RAISE EXCEPTION 'Custom role % cannot be deleted while active bindings reference it', OLD.id
			USING ERRCODE = 'foreign_key_violation', CONSTRAINT = 'iam_custom_roles_active_grants';
	END IF;

	RETURN OLD;
END;
$$ LANGUAGE plpgsql
;

-- +goose StatementEnd
-- +goose Down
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
