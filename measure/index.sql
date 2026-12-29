-- Whether the search index is ready for a load, as one JSON object, for
-- run.sh: writing, how many jobs still write to it, and stale, how many
-- members' indexes no rebuild has made anew since their mail was last
-- written. rebuild.sh asks it for writing alone. Its parameters:
--   $1  when the seeded mail was last written
--   $2  the seeded members' addresses, a JSON array
-- TestMeasureIndex in backend/internal/mail/mailjobs holds each answer.
SELECT json_build_object(
	-- By queue, which every job that writes to the index runs on or is
	-- started from, so that a new one counts too. The nightly rebuild alone
	-- waits on DBOS's own queue, where every schedule's job does. rebuild.sql
	-- tells them the same way.
	'writing', (SELECT count(*) FROM dbos.workflow_status
		WHERE completed_at IS NULL
		  AND (queue_name IN ('amplop.search', 'amplop.search-rebuild') OR schedule_name = 'amplop.search-rebuild.nightly')),
	-- By each member's own rebuild: one of every member also succeeds when it
	-- found nobody to rebuild, e.g. a late one of an earlier night.
	'stale', (SELECT count(*) FROM jsonb_array_elements_text($2::jsonb) AS seeded (email)
		WHERE NOT EXISTS (
			SELECT FROM users JOIN dbos.workflow_status AS rebuild ON rebuild.queue_partition_key = users.id::text
			WHERE users.email = seeded.email AND rebuild.name = 'amplop.search-member-rebuild' AND rebuild.status = 'SUCCESS'
			  AND to_timestamp(rebuild.started_at_epoch_ms / 1000.0) > $1::timestamptz)));
