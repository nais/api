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

-- name: ListDeprecatedGraphQLIssues :many
SELECT
	sa.id AS account_id,
	sa.name AS account_name,
	sa.team_slug,
	ARRAY_AGG(
		u.field
		ORDER BY
			u.field
	)::TEXT[] AS fields,
	ARRAY_AGG(
		u.last_seen
		ORDER BY
			u.field
	)::TIMESTAMPTZ[] AS seen_at,
	COUNT(*) OVER () AS total_count
FROM
	deprecated_graphql_usage u
	JOIN service_accounts sa ON sa.id = u.service_account_id
WHERE
	sa.team_slug IS NOT NULL
	AND (
		sqlc.narg(team_slug)::SLUG IS NULL
		OR sa.team_slug = sqlc.narg(team_slug)::SLUG
	)
	AND (
		sqlc.narg(account_id)::UUID IS NULL
		OR sa.id = sqlc.narg(account_id)::UUID
	)
	AND u.last_seen > sqlc.arg(cutoff)::TIMESTAMPTZ
	AND u.field = ANY (sqlc.arg(active_fields)::TEXT[])
GROUP BY
	sa.id
ORDER BY
	sa.name,
	sa.id
OFFSET
	sqlc.arg(row_offset)
LIMIT
	sqlc.arg(row_limit)
;
