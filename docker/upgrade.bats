#!/usr/bin/env bats
# Tests upgrade.sh's order and rollbacks without Docker: testdata/fake-docker,
# first on PATH, records each call that changes something, with the image
# amplop:local points to at that moment, answers only the questions the
# script should ask, and fails the calls a test names.
# It checks only the script's decisions; what Docker does with each call
# is a trial stack's to check. make check-scripts runs it.

load ../scripts/on-failure

setup() {
	SCRIPT="$BATS_TEST_DIRNAME/upgrade.sh"
	export WORK="$BATS_TEST_TMPDIR"
	mkdir "$WORK/bin"
	cp "$BATS_TEST_DIRNAME/testdata/fake-docker" "$WORK/bin/docker"
	echo previous > "$WORK/image"
	: > "$WORK/calls"
	: > "$WORK/all"
	PATH="$WORK/bin:$PATH"
}

# calls_are compares the calls made with stdin.
calls_are() {
	diff -u - "$WORK/calls"
}

# The calls every upgrade makes before it switches the image.
before_switch='AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe build
[previous] docker compose -p probe up -d --wait --no-recreate --remove-orphans=false postgres
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe run --rm --no-deps amplop migrate
[previous] docker compose -p probe up -d --wait --remove-orphans=false postgres meilisearch'

# In the calls below, 120 is upgrade.sh's wait_timeout.

# What the script says when the new release fails, then the failed
# copy's log, whose lines fake-docker starts with this, and when the
# previous image fails too.
new_failed='the new release is not healthy'
failed_log='fake amplop log line'
starting_previous='starting the previous image again'
previous_failed='the previous image does not serve either; docker compose ps -a shows which service is not healthy, and README.md, When amplop is not ready, how to read what amplop waits for'

@test "upgrade" {
	run sh "$SCRIPT" -p probe
	[ "$status" -eq 0 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker compose -p probe exec -T amplop amplop rebuild-search
EOF
}

@test "a failed build keeps the old image" {
	FAIL=' build$' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<'EOF'
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe build
EOF
}

@test "a failed migration keeps the old image" {
	FAIL='amplop migrate$' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<'EOF'
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe build
[previous] docker compose -p probe up -d --wait --no-recreate --remove-orphans=false postgres
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe run --rm --no-deps amplop migrate
EOF
}

@test "a database that does not start keeps the old image" {
	FAIL='--no-recreate' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<'EOF'
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe build
[previous] docker compose -p probe up -d --wait --no-recreate --remove-orphans=false postgres
EOF
	[[ "$output" == *"PostgreSQL is not healthy, so amplop was not changed; docker compose logs postgres shows why"* ]]
}

@test "a service that fails keeps the old image" {
	FAIL='meilisearch' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
EOF
	[[ "$output" == *"a service above is not healthy, so the amplop image is unchanged; docker compose logs <service> shows why"* ]]
}

@test "a failed service list keeps the old image" {
	FAIL='config --services' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<'EOF'
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe build
[previous] docker compose -p probe up -d --wait --no-recreate --remove-orphans=false postgres
AMPLOP_IMAGE=amplop:candidate [previous] docker compose -p probe run --rm --no-deps amplop migrate
EOF
}

@test "a failed switch brings back the previous image" {
	FAIL='--remove-orphans$' FAIL_IMAGE=amplop:candidate run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker tag previous amplop:local
[previous] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
EOF
	[[ "$output" == *"$new_failed"*"$failed_log"*"$starting_previous"* ]]
	[[ "$output" != *"$previous_failed"* ]]
	# The log's last 50 lines, which end with the reason: the container and
	# its log are gone after this.
	[[ "$output" != *"$failed_log 10"$'\n'* ]]
	[[ "$output" == *"$failed_log 11"$'\n'*"$failed_log 60, on a request"$'\n'* ]]
}

# A log that cannot be read must not stop the rollback.
@test "a failed log read still brings back the previous image" {
	FAIL='--remove-orphans$| logs ' FAIL_IMAGE=amplop:candidate run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker tag previous amplop:local
[previous] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
EOF
	[[ "$output" == *"$new_failed"*"$starting_previous"* ]]
	[[ "$output" != *"$failed_log"* ]]
}

# The same calls as above: only what the script says tells them apart.
@test "a failed previous image says so" {
	FAIL='--remove-orphans$' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker tag previous amplop:local
[previous] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
EOF
	[[ "$output" == *"$new_failed"*"$failed_log"*"$starting_previous"*"$previous_failed"* ]]
}

@test "a failed rebuild keeps the new release" {
	FAIL='rebuild-search' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker compose -p probe exec -T amplop amplop rebuild-search
EOF
}

@test "--dry-run is refused before any call" {
	run sh "$SCRIPT" --dry-run
	[ "$status" -eq 2 ]
	[ ! -s "$WORK/all" ]
}

# The script passes its own directory to every docker compose call.
@test "a checkout whose path has a space" {
	mkdir "$WORK/with space"
	cp "$SCRIPT" "$WORK/with space/upgrade.sh"
	run sh "$WORK/with space/upgrade.sh" -p probe
	[ "$status" -eq 0 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
[amplop:candidate] docker compose -p probe exec -T amplop amplop rebuild-search
EOF
}

@test "a failed candidate tag replaces nothing" {
	FAIL='^tag amplop:candidate' run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<EOF
$before_switch
[previous] docker tag amplop:candidate amplop:local
EOF
}

# A first deploy has no previous image to go back to.
@test "a first deploy that fails restores nothing" {
	echo none > "$WORK/image"
	PREVIOUS='' FAIL='--remove-orphans$' FAIL_IMAGE=amplop:candidate run sh "$SCRIPT" -p probe
	[ "$status" -eq 1 ]
	calls_are <<'EOF'
AMPLOP_IMAGE=amplop:candidate [none] docker compose -p probe build
[none] docker compose -p probe up -d --wait --no-recreate --remove-orphans=false postgres
AMPLOP_IMAGE=amplop:candidate [none] docker compose -p probe run --rm --no-deps amplop migrate
[none] docker compose -p probe up -d --wait --remove-orphans=false postgres meilisearch
[none] docker tag amplop:candidate amplop:local
[amplop:candidate] docker compose -p probe up -d --wait --wait-timeout 120 --remove-orphans
EOF
	[[ "$output" == *"$new_failed"*"$failed_log"* ]]
	[[ "$output" != *"$starting_previous"* ]]
}
