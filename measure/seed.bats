#!/usr/bin/env bats
# Tests what measure/compose.yaml makes of a stack of docker/compose.yaml,
# as docker compose config reads both files, and the two ways to run the
# seeding tool: that file's service, and make seed. Neither runs the tool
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

	# What docker/compose.yaml requires.
	cat > "$BATS_TEST_TMPDIR/settings.env" <<-'EOF'
		AMPLOP_DOMAIN=localhost
		AMPLOP_PUBLIC_URL=https://localhost
		AMPLOP_POSTGRES_PASSWORD=postgres
		AMPLOP_MEILISEARCH_KEY=meilisearch
		AMPLOP_ENCRYPTION_KEYS=key
	EOF
}

# compose runs docker compose on both files, with the settings above.
compose() {
	docker compose -f "$ROOT/docker/compose.yaml" -f "$ROOT/measure/compose.yaml" --env-file "$BATS_TEST_TMPDIR/settings.env" "$@"
}

# read_stack puts the stack as Compose reads it, the seeding and the load
# included, in $CONFIG.
read_stack() {
	CONFIG=$(compose --profile seed --profile k6 config --format json)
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

@test "up leaves out the seeding, the load, and the bundled proxy" {
	run compose config --services

	[ "$status" -eq 0 ]
	services=$(sort <<< "$output" | tr '\n' ' ')
	[ "$services" = "amplop google-emulator meilisearch postgres proxy " ]
}

# Someone may set up real mail on the stack. This sees who is on which
# network, and that two are set to be closed; make check-measure sees that
# they are.
@test "only the proxy and k6, on its network, have a way out, and only this machine reaches them" {
	read_stack

	for network in edge db; do
		has ".networks.$network.internal" true
		has ".networks.$network.driver_opts | [.[]] | join(\" \")" "isolated isolated"
	done
	has '[.services | to_entries[] | select((.value.networks // {}) | keys - ["db", "edge"] != []).key] | join(" ")' proxy
	has '[.services[].ports // [] | .[] | "\(.host_ip):\(.published)"] | join(" ")' 127.0.0.1:8443
	has '[.services | to_entries[] | select(.value.network_mode).key + " on " + .value.network_mode] | join(", ")' \
		"google-emulator on service:amplop, k6 on service:proxy"
}

@test "amplop and the load have the proxy's address, whatever the settings say" {
	read_stack

	has .services.amplop.environment.AMPLOP_PUBLIC_URL https://localhost:8443
	has .services.k6.environment.AMPLOP_PUBLIC_URL https://localhost:8443
}

@test "a run reports nothing to k6's makers" {
	read_stack

	has .services.k6.environment.K6_NO_USAGE_REPORT true
}

# It lives in amplop's network, which is a new one each time amplop starts.
@test "the emulator restarts with amplop" {
	read_stack

	has '.services["google-emulator"].depends_on.amplop.restart' true
}

# amplop trusts the client's address from one proxy alone.
@test "the proxy has the address amplop trusts" {
	read_stack

	value '.services.proxy.networks.edge | "\(.ipv4_address)/32,\(.ipv6_address)/128"'
	has .services.amplop.environment.AMPLOP_TRUSTED_PROXIES "$VALUE"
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

@test "amplop's image says which commit it is built from" {
	export AMPLOP_SEED_COMMIT=abc123

	read_stack

	has '.services.amplop.build.labels["org.opencontainers.image.revision"]' abc123
}

@test "the seeding's image is built from this checkout, on the stack's own" {
	export AMPLOP_SEED_COMMIT=abc123

	read_stack

	has .services.seed.build.context "$ROOT"
	has .services.seed.build.dockerfile measure/Dockerfile
	has .services.seed.build.additional_contexts.amplop service:amplop
	has .services.amplop.build.context "$ROOT"
	has .services.amplop.build.dockerfile docker/Dockerfile
	has .services.seed.build.args.COMMIT abc123
	has .services.seed.pull_policy never
}

# An installed amplop on the same machine keeps its volumes and its image.
@test "a measurement has a project and images of its own" {
	installed=$(docker compose -f "$ROOT/docker/compose.yaml" --env-file "$BATS_TEST_TMPDIR/settings.env" config --format json)
	read_stack

	for name in .name .services.amplop.image .volumes.content.name .volumes.postgres.name; do
		value "$name"
		theirs=$(printf '%s' "$installed" | jq -r "$name")
		[ "$VALUE" != "$theirs" ]
	done

	# A second one beside it, by Compose's own setting.
	export COMPOSE_PROJECT_NAME=second
	read_stack

	has .volumes.content.name second_content
	has .services.amplop.image amplop:second
	has .services.seed.image amplop-seed:second
}

# In a shell without the variables of its steps, a command that names no
# stack would delete the data of the stack a COMPOSE_PROJECT_NAME in .env
# names, or in docker/ an installed amplop's.
@test "the README's command to delete a stack names the measurement's" {
	command=$(grep -e '^docker compose .* down -v --remove-orphans$' "$ROOT/measure/README.md")
	# One command, in the root of a checkout whose stacks all have settings.
	[[ "$command" != *$'\n'* ]]
	checkout="$BATS_TEST_TMPDIR/checkout"
	mkdir -p "$checkout/docker" "$checkout/measure"
	cp "$ROOT/docker/compose.yaml" "$checkout/docker/"
	cp "$ROOT/measure/compose.yaml" "$checkout/measure/"
	cp "$ROOT/.env.example" "$checkout/.env"
	cp "$BATS_TEST_TMPDIR/settings.env" "$checkout/docker/.env.measure"

	# The same command, but it only prints what it would work on.
	CONFIG=$(cd "$checkout" && sh -c "${command% down -v --remove-orphans} config --format json")

	has .name amplop-measure
	has '.volumes | map(.name | startswith("amplop-measure_")) | all' true
	# The services of every profile too, and with the command's --remove-orphans
	# also what docker compose run made of one, e.g. a load that was
	# interrupted: a container left behind would keep the volumes.
	has '.services | has("seed") and has("k6") and has("caddy")' true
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
