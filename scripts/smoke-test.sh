#!/bin/sh
# Asks a running amplop what needs no account, and fails when an answer is
# wrong: that it is ready, a read from the database, and one background job.
# ADDRESS is amplop's; PROJECT is the name of its Compose project, in whose
# amplop container the job is started.
#
# Not asked yet: signing in to data made before an upgrade, and a search
# that finds a message
# (https://github.com/akhdanfadh/amplop/issues/15 tracks both). Example:
#   scripts/smoke-test.sh https://localhost:8443 amplop-check
set -eu

address=$1
project=$2

# ask PATH fails unless amplop answers PATH with 200.
ask() {
	# --insecure: on localhost, Caddy's certificate is its own.
	status=$(curl --silent --insecure --max-time 20 --output /dev/null --write-out '%{http_code}' "$address$1") || true
	if [ "$status" != 200 ]; then
		echo "smoke-test.sh: $1 answered $status, not 200" >&2
		exit 1
	fi
}

ask /api/v0/ready
# Reads the database, and needs no account.
ask /api/v0/registration

# One job through the container, with a command the guide gives: the
# health check asks nothing of the background work, while a rebuild needs
# it to reach the database and Meilisearch. An empty rebuild takes
# seconds, but a job that cannot reach Meilisearch retries for far longer
# than CI's limit, so timeout ends it; -k force-kills it if it does not
# stop. Standard input is /dev/null: exec reads it, and timeout runs its
# command outside the terminal's foreground, where a read from the terminal
# stops or fails it.
timeout -k 10s 2m docker compose -p "$project" exec -T amplop amplop rebuild-search < /dev/null || {
	echo "smoke-test.sh: amplop rebuild-search failed, or did not end in 2 minutes" >&2
	exit 1
}
