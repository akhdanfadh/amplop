-- How the search index's rebuild that rebuild.sh asked for goes, as one JSON
-- object: now, the time by the database's clock, which also dates every
-- run, and run, that rebuild, or null when none was queued. Its parameter:
--   $1  the now of an earlier answer, from before the rebuild was asked for,
--       or infinity, to learn only the time
-- TestMeasureRebuild in backend/internal/mail/mailjobs holds each answer.
WITH runs AS (
	SELECT workflow_uuid AS id, name, coalesce(schedule_name, name) AS shown, status,
		to_timestamp(created_at / 1000.0) AS created, to_timestamp(completed_at / 1000.0) AS completed
	FROM dbos.workflow_status
	-- Those index.sql counts as writing to the index, but for each member's
	-- own rebuild, which every rebuild starts.
	WHERE (queue_name IN ('amplop.search', 'amplop.search-rebuild') OR schedule_name = 'amplop.search-rebuild.nightly')
	  AND name <> 'amplop.search-member-rebuild'
), asked AS (
	-- The first since then: another one that somebody asked for during it is
	-- beside it, as every other job is that wrote to the index meanwhile.
	SELECT id, status, created, completed
	FROM runs
	WHERE name = 'amplop.search-rebuild' AND created >= $1::timestamptz
	ORDER BY created LIMIT 1
)
SELECT json_build_object(
	'now', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
	'run', (SELECT json_build_object(
		'running', completed IS NULL,
		'status', status,
		-- From when it was queued: a run that amplop takes up again after a
		-- restart gets a new start.
		'seconds', round(extract(epoch FROM completed - created)),
		'beside', (SELECT string_agg(DISTINCT other.shown, ', ') FROM runs AS other
			WHERE other.id <> asked.id
			  AND other.created < coalesce(asked.completed, now()) AND coalesce(other.completed, now()) > asked.created))
		FROM asked));
