#!/bin/sh
# Upgrades a running amplop to the checked-out code: builds a candidate
# image, migrates the database with it while the old amplop container keeps
# serving, then starts the services that do not run the amplop image, e.g.
# the search index, deletes the search index's volumes of other Meilisearch
# versions, makes the candidate the amplop image, replaces the amplop
# container, and rebuilds the search index with the new release. If the
# build, the migration, or one of those services fails, the old container
# keeps running. If the new release does not become healthy, the previous
# image starts again. If the rebuild fails, the new release keeps running.
# Each failure exits with an error.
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

# Steps 3b and 4 change Docker itself, outside Compose, so Compose's
# --dry-run would still delete volumes and switch the image.
for arg in "$@"; do
	if [ "$arg" = --dry-run ]; then
		echo "upgrade.sh: --dry-run is not supported: steps outside Compose would still delete volumes and switch the image" >&2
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
# $others is unquoted on purpose: service names have no spaces, so word
# splitting passes one argument per service.
if [ -n "$others" ] && ! docker compose --project-directory "$dir" "$@" up -d --wait --remove-orphans=false $others; then
	echo "upgrade.sh: a service above is not healthy, so the amplop image is unchanged; docker compose logs <service> shows why" >&2
	exit 1
fi

# 3b. Delete the volumes of other Meilisearch versions, once the new one
# is healthy and nothing mounts them. Each holds a copy of members' mail
# from an earlier state of the database, which a return to that version
# would search until its rebuild ends: after a restore gives its user IDs
# to new members, another member's mail. Going back then starts on an empty
# volume, which step 5 fills, as going forward does. Compose labels each
# volume with its project and its key in compose.yaml.
# Each command's output is assigned on its own, so its failure stops the
# script, rather than skipping the cleanup unseen.
config=$(docker compose --project-directory "$dir" "$@" config)
project=$(printf '%s\n' "$config" | sed -n 's/^name: //p')
case $project in
"" | *"
"*)
	echo "upgrade.sh: docker compose config names no single project, so old search volumes were not deleted" >&2
	exit 1
	;;
esac
current=$(docker compose --project-directory "$dir" "$@" config --volumes)
volumes=$(docker volume ls -q --filter "label=com.docker.compose.project=$project")
# $volumes is unquoted on purpose: volume names have no spaces.
for volume in $volumes; do
	key=$(docker volume inspect --format '{{index .Labels "com.docker.compose.volume"}}' "$volume")
	# Only a version's volume, as compose.yaml names them.
	case $key in
	meilisearch-[0-9]*) ;;
	*) continue ;;
	esac
	if printf '%s\n' "$current" | grep -q -x -F -e "$key"; then
		continue
	fi
	docker volume rm "$volume"
done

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
# documents differently or bring a new, empty Meilisearch. After the switch,
# not before: the rebuild must run the new code. Going back to the
# previous image would not undo a failed rebuild, so the new release stays.
if ! docker compose --project-directory "$dir" "$@" exec -T amplop amplop rebuild-search; then
	echo "upgrade.sh: the new release is running, but the search index was not rebuilt; run docker compose exec amplop amplop rebuild-search, with the same arguments" >&2
	exit 1
fi
