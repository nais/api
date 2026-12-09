-- +goose Up
DELETE FROM activity_log_entries
WHERE
	resource_type = 'TUNNEL'
;

DELETE FROM role_authorizations
WHERE
	authorization_name = 'tunnels:create'
;

DELETE FROM authorizations
WHERE
	name = 'tunnels:create'
;

-- +goose Down
-- +goose StatementBegin
SELECT
	1
;

-- +goose StatementEnd
