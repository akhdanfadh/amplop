#!/usr/bin/env bats
# Tests the two ways to run the seeding tool: the service
# measure/compose.yaml adds to a stack of deploy/compose.yaml, as docker
# compose config reads both files, and make seed. Neither runs the tool
# here. Needs Docker's CLI and jq. make check-scripts runs it.

load ../scripts/on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	# The path with no symbolic link in it, as Compose and Make print it.
	ROOT=$(cd "$BATS_TEST_DIRNAME/.." && pwd -P)
	# A home folder for the archive. Docker keeps finding Compose, a plugin,
	# in the real one's.
	export DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}"
	export HOME="$BATS_TEST_TMPDIR/home"

	# The developer's own values, and the flags of the make that runs these
	# tests, would reach what is under test.
	unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_ENV_FILES COMPOSE_PROFILES MAKEFLAGS MFLAGS MAKELEVEL
	for name in $(compgen -v AMPLOP_); do
		unset "$name"
	done

	# What deploy/compose.yaml requires.
	cat > "$BATS_TEST_TMPDIR/settings.env" <<-'EOF'
		AMPLOP_DOMAIN=localhost
		AMPLOP_PUBLIC_URL=https://localhost
		AMPLOP_POSTGRES_PASSWORD=postgres
		AMPLOP_MEILISEARCH_KEY=meilisearch
		AMPLOP_ENCRYPTION_KEYS=1:key
	EOF
}

# compose runs docker compose on both files, with the settings above.
compose() {
	docker compose -f "$ROOT/deploy/compose.yaml" -f "$ROOT/measure/compose.yaml" --env-file "$BATS_TEST_TMPDIR/settings.env" "$@"
}

# read_stack puts the stack as Compose reads it, the seeding included, in
# $CONFIG.
read_stack() {
	CONFIG=$(compose --profile seed config --format json)
}

# value puts what the jq filter $1 finds in $CONFIG in $VALUE.
value() {
	VALUE=$(printf '%s' "$CONFIG" | jq -r "$1")
}

# has passes if the jq filter $1 finds $2 in $CONFIG, and else prints what
# it found.
has() {
	value "$1"
	[ "$VALUE" = "$2" ] || {
		echo "$1 is $VALUE, not $2"
		return 1
	}
}

@test "up leaves the seeding out" {
	run compose config --services

	[ "$status" -eq 0 ]
	[[ "$output" == *amplop* ]]
	[[ "$output" != *seed* ]]
}

@test "the seeding reaches the database and no other network" {
	read_stack

	has '.services.seed.networks | keys | join(" ")' db
	has .networks.db.internal true
	value .services.amplop.environment.AMPLOP_DATABASE_URL
	has .services.seed.environment.AMPLOP_DATABASE_URL "$VALUE"
	value .services.amplop.environment.AMPLOP_DATABASE_PASSWORD
	has .services.seed.environment.AMPLOP_DATABASE_PASSWORD "$VALUE"
	has '.services.seed.depends_on | keys | join(" ")' postgres
	has .services.seed.depends_on.postgres.condition service_healthy
	has .services.seed.healthcheck.disable true
}

@test "the seeding writes to the content folder amplop reads" {
	read_stack

	mounts='.volumes[] | select(.type == "volume") | "\(.source) \(.target)"'
	value ".services.amplop$mounts"
	has ".services.seed$mounts" "$VALUE"
	has .volumes.content.name amplop-measure_content
}

@test "the seeding reads the archive fetch-enron.sh downloads" {
	mkdir -p "$HOME/.cache/amplop"
	touch "$HOME/.cache/amplop/enron_mail_20150507.tar.gz"
	archive=$("$ROOT/measure/fetch-enron.sh")

	read_stack

	mount='.services.seed.volumes[] | select(.type == "bind")'
	has "$mount | .source" "$archive"
	has "$mount | .read_only" true
	# Docker would make a folder in place of an archive that is not there.
	has "$mount | .bind.create_host_path" false
	value .services.seed.environment.AMPLOP_SEED_ARCHIVE
	has "$mount | .target" "$VALUE"

	# Another path, as whoever keeps the archive elsewhere gives.
	export AMPLOP_SEED_ARCHIVE=/srv/archive
	read_stack

	has "$mount | .source" /srv/archive
}

@test "the seeding's image is built from this checkout, on the stack's own" {
	export AMPLOP_SEED_COMMIT=abc123

	read_stack

	has .services.seed.build.context "$ROOT"
	has .services.seed.build.dockerfile measure/Dockerfile
	has .services.seed.build.additional_contexts.amplop service:amplop
	has .services.seed.build.args.COMMIT abc123
	has .services.seed.pull_policy never
}

# An installed amplop on the same machine keeps its volumes and its image.
@test "a measurement has a project and images of its own" {
	installed=$(docker compose -f "$ROOT/deploy/compose.yaml" --env-file "$BATS_TEST_TMPDIR/settings.env" config --format json)
	read_stack

	for name in .name .services.amplop.image .services.migrate.image .volumes.content.name .volumes.postgres.name; do
		value "$name"
		theirs=$(printf '%s' "$installed" | jq -r "$name")
		[ "$VALUE" != "$theirs" ]
	done
	value .services.amplop.image
	has .services.migrate.image "$VALUE"

	# A second one beside it, by Compose's own setting.
	export COMPOSE_PROJECT_NAME=second
	read_stack

	has .volumes.content.name second_content
	has .services.amplop.image amplop:second
	has .services.seed.image amplop-seed:second
}

# In a shell without the variables of its steps, a command that names no
# stack would delete the development stack's data, or an installed amplop's.
@test "the README's command to delete a stack names the measurement's" {
	command=$(grep -e '^docker compose .* down -v$' "$ROOT/measure/README.md")
	# One command, in the root of a checkout whose stacks all have settings.
	[[ "$command" != *$'\n'* ]]
	checkout="$BATS_TEST_TMPDIR/checkout"
	mkdir -p "$checkout/deploy" "$checkout/measure"
	cp "$ROOT/compose.yaml" "$checkout/"
	cp "$ROOT/deploy/compose.yaml" "$checkout/deploy/"
	cp "$ROOT/measure/compose.yaml" "$checkout/measure/"
	cp "$ROOT/.env.example" "$checkout/.env"
	cp "$BATS_TEST_TMPDIR/settings.env" "$checkout/deploy/.env.measure"

	# The same command, but it only prints what it would work on.
	CONFIG=$(cd "$checkout" && sh -c "${command% down -v} config --format json")

	has .name amplop-measure
	has '.volumes | map(.name | startswith("amplop-measure_")) | all' true
	has '.services | has("seed")' true
}

@test "make seed runs the tool on the development stack, with its commit and the archive" {
	mkdir -p "$HOME/.cache/amplop" "$BATS_TEST_TMPDIR/bin"
	archive="$HOME/.cache/amplop/enron_mail_20150507.tar.gz"
	touch "$archive"
	cat > "$BATS_TEST_TMPDIR/bin/go" <<-'EOF'
		#!/bin/sh
		echo "go $*"
		printenv AMPLOP_SEED_ARCHIVE
		printenv AMPLOP_CONTENT_FOLDER
	EOF
	chmod +x "$BATS_TEST_TMPDIR/bin/go"
	cp "$ROOT/.env.example" "$BATS_TEST_TMPDIR/trial.env"
	echo COMPOSE_PROJECT_NAME=trial >> "$BATS_TEST_TMPDIR/trial.env"

	# With no command named it is the laptop's size, never the target's, which
	# takes over an hour and tens of gigabytes.
	commit=$("$ROOT/measure/commit.sh")
	for seed in "" "SEED=change-mail"; do
		run env PATH="$BATS_TEST_TMPDIR/bin:$PATH" make -s -C "$ROOT" ENV_FILE="$BATS_TEST_TMPDIR/trial.env" ${seed:+"$seed"} seed

		[ "$status" -eq 0 ]
		[ -z "$seed" ] && does="fill --size laptop" || does=change-mail
		diff -u - /dev/fd/3 3<<<"$output" <<-EOF
			go -C backend run -ldflags -X main.commit=$commit ./cmd/amplop-seed $does
			$archive
			$ROOT/.content/trial
		EOF
	done
}
