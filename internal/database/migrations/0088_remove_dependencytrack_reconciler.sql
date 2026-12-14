-- +goose Up
-- The Dependency-Track reconciler was removed from api-reconcilers. Its states, errors, config
-- and opt-outs cascade from this row.
DELETE FROM reconcilers
WHERE
	name = 'nais:dependencytrack'
;
