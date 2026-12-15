-- +goose Up
CREATE TABLE deprecated_graphql_usage (
	service_account_id UUID NOT NULL REFERENCES service_accounts (id) ON DELETE CASCADE,
	field TEXT NOT NULL,
	last_seen TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (service_account_id, field)
)
;

CREATE INDEX deprecated_graphql_usage_last_seen_idx ON deprecated_graphql_usage (last_seen)
;

-- +goose Down
DROP TABLE deprecated_graphql_usage
;
