-- name: List :many
SELECT
	*
FROM
	users
ORDER BY
	name,
	email ASC
;

-- name: ListRoles :many
SELECT
	id,
	role_name,
	user_id,
	target_team_slug
FROM
	user_roles
ORDER BY
	role_name ASC
;

-- name: Create :one
INSERT INTO
	users (name, email, external_id, admin, source)
VALUES
	(
		@name,
		LOWER(@email),
		@external_id,
		FALSE,
		sqlc.narg('source')
	)
RETURNING
	*
;

-- name: Update :exec
UPDATE users
SET
	name = @name,
	email = LOWER(@email),
	external_id = @external_id,
	source = COALESCE(sqlc.narg('source'), source)
WHERE
	id = @id
;

-- name: Delete :exec
DELETE FROM users
WHERE
	id = @id
;

-- name: AssignGlobalRole :exec
INSERT INTO
	user_roles (user_id, role_name)
VALUES
	(@user_id, @role_name)
ON CONFLICT DO NOTHING
;

-- name: RevokeGlobalRole :exec
DELETE FROM user_roles
WHERE
	user_id = @user_id
	AND target_team_slug IS NULL
	AND role_name = @role_name
;

-- name: ListLogEntriesByIDs :many
SELECT
	*
FROM
	activity_log_entries
WHERE
	resource_type = 'USER_SYNC'
	AND id = ANY (@ids::UUID[])
ORDER BY
	created_at DESC,
	id DESC
;

-- name: ListLogEntries :many
SELECT
	*
FROM
	activity_log_entries
WHERE
	resource_type = 'USER_SYNC'
ORDER BY
	created_at DESC,
	id DESC
LIMIT
	sqlc.arg('limit')
OFFSET
	sqlc.arg('offset')
;

-- name: CountLogEntries :one
SELECT
	COUNT(*)
FROM
	activity_log_entries
WHERE
	resource_type = 'USER_SYNC'
;

-- name: CreateLogEntry :exec
INSERT INTO
	activity_log_entries (
		created_at,
		actor,
		action,
		resource_type,
		resource_name,
		data
	)
VALUES
	(
		CLOCK_TIMESTAMP(),
		@actor,
		@action,
		'USER_SYNC',
		@user_email::TEXT,
		CONVERT_TO(
			(
				JSONB_BUILD_OBJECT(
					'userID',
					@user_id::UUID,
					'userName',
					@user_name::TEXT,
					'userEmail',
					@user_email::TEXT,
					'oldUserName',
					sqlc.narg('old_user_name')::TEXT,
					'oldUserEmail',
					sqlc.narg('old_user_email')::TEXT,
					'roleName',
					sqlc.narg('role_name')::TEXT
				) || JSONB_STRIP_NULLS(
					JSONB_BUILD_OBJECT(
						'externalID',
						NULLIF(sqlc.narg('external_id')::TEXT, '')
					)
				)
			)::TEXT,
			'UTF8'
		)
	)
;

-- name: ListGlobalAdmins :many
SELECT
	u.*
FROM
	users u
WHERE
	u.admin = TRUE
ORDER BY
	u.name,
	u.email
;

-- name: AssignGlobalAdmin :exec
UPDATE users
SET
	admin = TRUE
WHERE
	id = @id
;

-- name: LockAdminUpdates :exec
SELECT
	PG_ADVISORY_XACT_LOCK(HASHTEXT ('nais-usersync'), 0)
;

-- name: SetGlobalAdmin :one
WITH
	current_user_state AS (
		SELECT
			users.id,
			users.admin
		FROM
			users
		WHERE
			users.id = @id
			AND users.external_id = @external_id
		FOR UPDATE
	)
UPDATE users
SET
	admin = @admin
FROM
	current_user_state
WHERE
	users.id = current_user_state.id
RETURNING
	users.name,
	users.email,
	(current_user_state.admin <> users.admin)::BOOLEAN AS changed
;

-- name: RevokeGlobalAdmin :exec
UPDATE users
SET
	admin = FALSE
WHERE
	id = @id
;
