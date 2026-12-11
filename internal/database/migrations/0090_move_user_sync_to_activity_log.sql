-- +goose Up
-- Serialize with user sync before locking tables it writes to.
SELECT
	PG_ADVISORY_XACT_LOCK(HASHTEXT ('nais-usersync'), 0)
;

-- Do not deliver historical user sync entries as new webhook events.
ALTER TABLE activity_log_entries DISABLE TRIGGER activity_log_webhook_notify
;

INSERT INTO
	activity_log_entries (
		id,
		created_at,
		actor,
		action,
		resource_type,
		resource_name,
		data
	)
SELECT
	id,
	created_at,
	'user-sync',
	CASE
		WHEN action = 'assign_role'
		AND LOWER(role_name) = 'admin' THEN 'GRANT_ADMIN'
		WHEN action = 'revoke_role'
		AND LOWER(role_name) = 'admin' THEN 'REVOKE_ADMIN'
		ELSE UPPER(action::TEXT)
	END,
	'USER_SYNC',
	user_email,
	CONVERT_TO(
		JSONB_BUILD_OBJECT(
			'userID',
			user_id,
			'userName',
			user_name,
			'userEmail',
			user_email,
			'oldUserName',
			old_user_name,
			'oldUserEmail',
			old_user_email,
			'roleName',
			role_name
		)::TEXT,
		'UTF8'
	)
FROM
	usersync_log_entries
;

ALTER TABLE activity_log_entries ENABLE TRIGGER activity_log_webhook_notify
;

DROP TABLE usersync_log_entries
;

DROP TYPE usersync_log_entry_action
;
