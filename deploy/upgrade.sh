#!/bin/sh
# Upgrades a running amplop to the checked-out code: builds a candidate
# image, migrates the database with it while the old amplop container keeps
# serving, then starts the services that do not run the amplop image, e.g.
# the search index, makes the candidate the amplop image, replaces the
# amplop container, and rebuilds the search index with the new release. If
# the build, the migration, or one of those services fails, the old
# container keeps running. If the new release does not become healthy, the
# previous image is started again. If the rebuild fails, the new release
# keeps running. Each failure exits with an error.
# Arguments go to every docker compose command, e.g. ./upgrade.sh
# --env-file .env.trial, except --dry-run, which it refuses.
#
# A plain docker compose up -d --build removes the old container before
# migrate runs, so a failing migration would take the site down. Between
# migrate and the switch, the old container runs on the new schema, and
# after a rollback, also beside the search settings the new release sent,
# so each migration and each settings change must keep the previous
# release working. upgrade.bats checks the order and the rollback: change
# it with the steps.
set -eu

# Compose reads compose.yaml, compose.override.yaml, and .env from here,
# and relative paths in the arguments from where the script was run.
dir=$(dirname "$0")

# Step 4 changes Docker itself, outside Compose, so Compose's --dry-run
# would still switch the image.
for arg in "$@"; do
	if [ "$arg" = --dry-run ]; then
		echo "upgrade.sh: --dry-run is not supported: a step outside Compose would still switch the image" >&2
		exit 2
	fi
done

# 1. Build the candidate.
AMPLOP_IMAGE=amplop:candidate docker compose --project-directory "$dir" "$@" build

# 2. Migrate with it while the old container keeps serving.
AMPLOP_IMAGE=amplop:candidate docker compose --project-directory "$dir" "$@" run --rm migrate

# 3. Start every service the amplop image does not run, e.g. Meilisearch.
# Going back to the previous image cannot repair one, so its failure stops
# here, before the switch. Caddy waits for amplop, so it starts in step 4.
# A service an override adds, or a profile turns off, is covered or left
# out by config --services.
# The list comes first, so its failure stops here; `|| true` is for a
# grep that finds no other service.
services=$(docker compose --project-directory "$dir" "$@" config --services)
others=$(printf '%s\n' "$services" | grep -v -x -e migrate -e amplop -e caddy || true)
# --remove-orphans=false keeps the container of a service this release
# removed, e.g. the worker of an install from before amplop ran in one
# container, even when COMPOSE_REMOVE_ORPHANS is set: a failure here then
# leaves the old background work running.
# NOTE: Compose removes orphans of the whole project even when services
# are named, and the flag wins over the variable; Docker's docs state
# neither, Compose v5.5.0 does both.
# shellcheck disable=SC2086 # One service a word: Compose names have no space or *.
if [ -n "$others" ] && ! docker compose --project-directory "$dir" "$@" up -d --wait --remove-orphans=false $others; then
	echo "upgrade.sh: a service above is not healthy, so the amplop image is unchanged; docker compose logs <service> shows why" >&2
	exit 1
fi

# 4. Switch the image and replace the amplop container. Its background
# work and the site pause together while the old copy stops, and the new
# one resumes the work the old one left unfinished. --remove-orphans
# removes the container of a service this release no longer has, e.g. the
# worker of an install from before amplop ran in one container, which
# would hold the name the new copy runs background work under, so the new
# copy would refuse to start. The new copy sends its search settings as it
# starts but serves without waiting for them (applySearchSettings in
# backend/internal/server/jobs.go), so until Meilisearch has applied them,
# a search that filters on a field they add fails.
# NOTE: Compose v5.5.0 removes the orphan before it starts the new
# container; Docker's docs do not state the order. In any order no two
# copies run background work at once: a copy that finds its name held
# refuses before it changes anything.
# NOTE: --wait gives up as soon as a container it waits for exits, e.g. a
# copy that refused, rather than waiting out its health check; Docker's
# docs do not state it.
previous=$(docker image inspect --format '{{.Id}}' amplop:local 2>/dev/null || true)
docker tag amplop:candidate amplop:local
if ! docker compose --project-directory "$dir" "$@" up -d --wait --remove-orphans; then
	# The rollback replaces the failed container, and its log with it, so
	# print what it said first.
	echo "upgrade.sh: the new release is not healthy; its last log lines:" >&2
	docker compose --project-directory "$dir" "$@" logs --no-color --tail 50 amplop >&2 || true
	if [ -n "$previous" ]; then
		echo "upgrade.sh: starting the previous image again" >&2
		docker tag "$previous" amplop:local
		# --remove-orphans again: a switch that failed before it removed
		# the old worker leaves that worker holding the name, under which
		# the previous image's copy would refuse to start.
		if ! docker compose --project-directory "$dir" "$@" up -d --wait --remove-orphans; then
			echo "upgrade.sh: the previous image did not start either; docker compose ps -a shows which service" >&2
		fi
	fi
	exit 1
fi

# 5. Rebuild the search index with the new release, which may write
# documents differently, or into an empty search volume. After the switch,
# not before: the rebuild must run the new code. Going back to the previous
# image would not undo a failed rebuild, so the new release stays.
if ! docker compose --project-directory "$dir" "$@" exec -T amplop amplop rebuild-search; then
	echo "upgrade.sh: the new release is running, but the search index was not rebuilt; run docker compose exec amplop amplop rebuild-search, with the same arguments" >&2
	exit 1
fi
