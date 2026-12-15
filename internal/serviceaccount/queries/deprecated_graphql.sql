-- name: RecordDeprecatedGraphQLUsage :exec
INSERT INTO
	deprecated_graphql_usage (service_account_id, field, last_seen)
SELECT
	o.account_id,
	o.field,
	o.last_seen
FROM
	(
		SELECT
			UNNEST(sqlc.arg(account_ids)::UUID[]) AS account_id,
			UNNEST(sqlc.arg(fields)::TEXT[]) AS field,
			UNNEST(sqlc.arg(seen_at)::TIMESTAMPTZ[]) AS last_seen
	) o
	JOIN service_accounts sa ON sa.id = o.account_id
WHERE
	sa.team_slug IS NOT NULL
ON CONFLICT (service_account_id, field) DO UPDATE
SET
	last_seen = GREATEST(
		deprecated_graphql_usage.last_seen,
		EXCLUDED.last_seen
	)
;

-- name: PruneDeprecatedGraphQLUsage :exec
DELETE FROM deprecated_graphql_usage
WHERE
	last_seen <= sqlc.arg(cutoff)::TIMESTAMPTZ
;

-- name: ListDeprecatedGraphQLUsage :many
SELECT
	service_account_id,
	field,
	last_seen
FROM
	deprecated_graphql_usage
WHERE
	service_account_id = ANY (sqlc.arg(account_ids)::UUID[])
	AND last_seen > sqlc.arg(cutoff)::TIMESTAMPTZ
	AND field = ANY (sqlc.arg(active_fields)::TEXT[])
ORDER BY
	service_account_id,
	field
;
