#!/bin/sh
# Checks that a release's compose.yaml keeps its promises within one major,
# on a stack of its own, in one of two cases:
# - upgrade OLDER_FILE NEWER_FILE OLDER_IMAGE NEWER_IMAGE: an operator with
#   the older file, its settings, and an override file replaces the file
#   with the newer one, as docker/README.md, "Upgrades", says. The override
#   must still apply, and settings and database be the ones from before.
#   Then the operator goes back, as "Going back" there says.
# - oldest OLDER_FILE OLDER_IMAGE NEWER_IMAGE: a server that keeps the
#   oldest file of the major moves to the newer amplop alone, beside the
#   PostgreSQL and Meilisearch it has.
# The smoke test (smoke-test.sh) must pass after each move. Fails too when
# the stack mounts a file that is missing from the operator's folder, or
# from beside it. The stack is removed with its data however the script
# ends.
#
# An image that is empty is the one its file names. The settings are made
# from the example.env beside OLDER_FILE, or, in the case upgrade, from the
# one EXAMPLE_ENV names: a settings file is as old as its install, so a
# release is tried with the example of the major's first release too, or a
# setting that became required since would show at an operator first.
# Stop any other stack made from docker/compose.yaml first: its subnets are
# fixed. Needs curl and jq. Example:
#   scripts/check-release-file.sh upgrade docker/compose.yaml docker/compose.yaml amplop:check-older amplop:check-newer
set -eu

case_name=$1
older_file=$2
older_folder=$(dirname "$older_file")
example=$older_folder/example.env
case $case_name in
upgrade)
	newer_file=$3 older_image=$4 newer_image=$5
	example=${EXAMPLE_ENV:-$example}
	;;
oldest) older_image=$3 newer_image=$4 ;;
*)
	echo "check-release-file.sh: the case is upgrade or oldest, not $case_name" >&2
	exit 1
	;;
esac

# up sets the image, with a variable of the shell.
image=
project=amplop-check-file
# Caddy serves localhost with a certificate from its own local CA.
url=https://localhost:8443
# Set below, once check-stack.sh has made $work to put it in.
COMPOSE_FILE=
. scripts/check-stack.sh

# Empty, as the guide has an operator leave it after setup, so a file that
# requires it stops here, and not at an operator.
fill AMPLOP_SETUP_TOKEN ''

# fail prints its arguments as the case's failure and ends the script.
fail() {
	echo "check-release-file.sh: $case_name: $*" >&2
	exit 1
}

# up IMAGE FILE [ARGUMENT...] starts the stack, or the services named, with
# the amplop image IMAGE, or, if empty, the one FILE names, the release's
# file the operator's folder should have now. It waits until they serve,
# and fails unless amplop runs that image: another one would answer right
# too. The output of Compose is shown only when it fails.
up() {
	wanted=$1 file=$2
	shift 2
	if [ -n "$wanted" ]; then
		export AMPLOP_IMAGE="$wanted"
	else
		unset AMPLOP_IMAGE
		# From FILE and without the variable, not from the stack: that would
		# agree with whatever it is about to run.
		model=$(env -u AMPLOP_IMAGE docker compose --file "$file" config --format json)
		wanted=$(printf '%s' "$model" | jq --raw-output .services.amplop.image)
	fi
	docker compose up --detach --wait --wait-timeout 120 "$@" > "$work/up.txt" 2>&1 || {
		cat "$work/up.txt" >&2
		fail "docker compose up failed"
	}
	id=$(container amplop)
	made_from=$(docker inspect --format '{{.Config.Image}}' "$id")
	[ "$made_from" = "$wanted" ] || fail "amplop runs the image $made_from after docker compose up, not $wanted"
}

# container SERVICE prints the ID of the service's container.
container() {
	docker compose ps --quiet "$1"
}

# database prints the number PostgreSQL gives its data when it first makes
# it, so another one means a new, empty database.
# https://www.postgresql.org/docs/18/protocol-replication.html, IDENTIFY_SYSTEM
database() {
	docker compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 --no-align --tuples-only \
		-c 'SELECT system_identifier FROM pg_control_system()' < /dev/null
}

# smoke_test WHEN runs the smoke test.
smoke_test() {
	scripts/smoke-test.sh "$url" "$project" || fail "the smoke test failed $1"
}

# write_override writes an operator's own changes: a port of amplop, a
# container of theirs that reaches amplop over its network, and a memory
# limit. That container only waits, in Meilisearch's image, which has curl
# and which the stack needs anyway. With
# https://github.com/akhdanfadh/amplop/issues/36 its network, edge, becomes
# default, the project's own.
write_override() {
	neighbour_image=$(docker compose config --images meilisearch)
	cat > "$install/compose.override.yaml" <<-YAML
		services:
		  amplop:
		    ports: ["127.0.0.1:8089:8080"]
		  meilisearch:
		    mem_limit: 1g
		  neighbour:
		    image: $neighbour_image
		    entrypoint: ["sleep", "3600"]
		    init: true
		    networks: [edge]
	YAML
}

# override_applies WHEN fails unless each change of write_override works.
override_applies() {
	status=$(curl --silent --max-time 20 --output /dev/null --write-out '%{http_code}' http://127.0.0.1:8089/api/v0/ready) || true
	[ "$status" = 200 ] || fail "the port the override adds answered $status $1, not 200"
	docker compose exec -T neighbour curl --silent --fail --max-time 20 --output /dev/null \
		http://amplop:8080/api/v0/ready < /dev/null ||
		fail "the container the override adds does not reach amplop $1"
	id=$(container meilisearch)
	memory=$(docker inspect --format '{{.HostConfig.Memory}}' "$id")
	[ "$memory" = "$((1024 * 1024 * 1024))" ] || fail "the override's memory limit of Meilisearch is $memory bytes $1, not 1 GiB"
}

# check_upgrade replaces the whole file, then goes back with amplop alone.
check_upgrade() {
	up "$older_image" "$older_file"
	override_applies "before the upgrade"
	before=$(database)

	cp "$newer_file" "$install/compose.yaml"
	up "$newer_image" "$newer_file"
	now=$(database)
	[ "$now" = "$before" ] || fail "the database after the upgrade is not the one from before"
	cmp "$work/settings.before" "$settings" || fail "the upgrade changed the settings file"
	override_applies "after the upgrade"
	smoke_test "after the upgrade"

	cp "$older_file" "$install/compose.yaml"
	up "$older_image" "$older_file" --no-deps amplop
	smoke_test "after going back"
}

# check_oldest changes amplop's image alone.
check_oldest() {
	up "$older_image" "$older_file"
	postgres=$(container postgres)
	meilisearch=$(container meilisearch)

	up "$newer_image" "$older_file"
	now=$(container postgres)
	[ "$now" = "$postgres" ] || fail "PostgreSQL's container was replaced with amplop's"
	now=$(container meilisearch)
	[ "$now" = "$meilisearch" ] || fail "Meilisearch's container was replaced with amplop's"
	smoke_test "on the newer image"
}

if [ "$case_name" = upgrade ]; then
	scripts/compare-release-files.sh "$older_file" "$newer_file" "$settings"
fi

# The operator's files but example.env, which check-stack.sh fills in.
install=$work/install
mkdir "$install"
cp "$older_file" "$install/compose.yaml"
# Until https://github.com/akhdanfadh/amplop/issues/36, which takes caddy/ out
# of a release.
cp -R "$older_folder/caddy" "$install/"
# Exported by check-stack.sh.
COMPOSE_FILE=$install/compose.yaml
if [ "$case_name" = upgrade ]; then
	write_override
	COMPOSE_FILE=$COMPOSE_FILE:$install/compose.override.yaml
fi

# Here, since claim_stack lists what is in $work for no_file_missing.
cp "$settings" "$work/settings.before"
: > "$work/up.txt"

claim_stack
"check_$case_name"

no_file_missing
echo "check-release-file.sh: $case_name kept its promises"
