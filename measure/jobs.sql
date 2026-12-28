-- What amplop's jobs did during a load, as one JSON object, for run.sh. Its
-- parameters:
--   $1  when the load started
--   $2  how many seconds the measured part of it took, which ends now
--   $3  when the seeded mail was last written
--   $4  when amplop's container was made
-- TestMeasureJobs in backend/internal/mail/mailjobs holds each answer.
WITH runs AS (
	SELECT name, status, queue_partition_key AS member, schedule_name,
		to_timestamp(created_at / 1000.0) AS created, to_timestamp(completed_at / 1000.0) AS completed,
		to_timestamp(started_at_epoch_ms / 1000.0) AS began
	FROM dbos.workflow_status
), indexing AS (
	SELECT member, created, completed,
		-- A change that still waits counts with its wait so far.
		round(extract(epoch FROM coalesce(completed, now()) - created), 1) AS waited
	FROM runs WHERE name = 'amplop.search-indexing' AND created > now() - make_interval(secs => $2::int)
), minutes AS (
	SELECT count(DISTINCT member) AS syncing
	FROM generate_series(1, greatest($2::int / 60, 1)) AS minute
	LEFT JOIN indexing ON created > now() - make_interval(mins => minute)
		AND created <= now() - make_interval(mins => minute - 1)
	GROUP BY minute
), failed AS (
	SELECT name FROM runs
	WHERE completed > $1::timestamptz AND status IN ('ERROR', 'MAX_RECOVERY_ATTEMPTS_EXCEEDED')
), nightly AS (
	SELECT schedule_name AS name FROM runs
	WHERE schedule_name IN ('amplop.search-rebuild.nightly', 'amplop.cleanup.unused-message-content')
	  AND coalesce(completed, now()) > $1::timestamptz
), sweep AS (
	-- The last one that found all the mail old enough to check: unusedAge in
	-- backend/internal/mail/messagecontent/unused.go.
	SELECT began, round(extract(epoch FROM completed - began), 1) AS seconds
	FROM runs
	WHERE schedule_name = 'amplop.cleanup.unused-message-content' AND status = 'SUCCESS'
	  AND began > $3::timestamptz + interval '24 hours'
	ORDER BY began DESC LIMIT 1
)
SELECT json_build_object(
	'syncing', (SELECT min(syncing) FROM minutes),
	'changes', (SELECT count(*) FROM indexing),
	'waiting', (SELECT count(*) FROM indexing WHERE completed IS NULL),
	'lag', (SELECT percentile_disc(0.95) WITHIN GROUP (ORDER BY waited) FROM indexing),
	'slowest', (SELECT max(waited) FROM indexing),
	'failed', (SELECT string_agg(DISTINCT name, ', ') FROM failed),
	'nightly', (SELECT string_agg(DISTINCT name, ', ') FROM nightly),
	'sweep', (SELECT json_build_object('began', to_char(began AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI'), 'seconds', seconds,
		'earlier', began < $4::timestamptz) FROM sweep));
