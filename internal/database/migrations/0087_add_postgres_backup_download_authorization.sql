-- +goose Up
INSERT INTO
	authorizations (name, description)
VALUES
	(
		'postgres:backups:download',
		'Permission to generate temporary download URLs for standalone Postgres backups.'
	)
;

INSERT INTO
	role_authorizations (role_name, authorization_name)
VALUES
	('Team member', 'postgres:backups:download'),
	('Team owner', 'postgres:backups:download')
;

-- +goose Down
DELETE FROM role_authorizations
WHERE
	authorization_name = 'postgres:backups:download'
;

DELETE FROM authorizations
WHERE
	name = 'postgres:backups:download'
;
