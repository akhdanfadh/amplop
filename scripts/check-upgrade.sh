#!/bin/sh
# Upgrades a stack of the operator's Compose file from one amplop image to a
# newer one in one of three ways, and fails when an answer or a container is
# not what deploy/README.md promises:
# - start: docker compose up -d, and amplop updates its database itself
# - step: amplop migrate as its own step, while the older amplop serves
# - copies: a worker and two api copies replaced one at a time, behind the
#   Caddy configuration the guide shows, with no request failing
# The stack is new, and removed with its data however the script ends.
#
# The newer image needs a migration the older one lacks: every case needs
# something to update. build-newer-image.sh builds one from this checkout.
# Stop any other stack made from deploy/compose.yaml first: its subnets are
# fixed. Example:
#   scripts/check-upgrade.sh amplop:check-older amplop:check-newer copies
set -eu

older=$1
newer=$2
case_name=$3

# up changes the image, with a variable of the shell.
image=$older
project="amplop-check-upgrade"
# Caddy serves localhost with a certificate from its own local CA.
url=https://localhost:8443

# Absolute, since the cleanup runs wherever the script stopped.
operators=$(pwd)/deploy/compose.yaml
several=$(pwd)/scripts/compose.check-upgrade.yaml
COMPOSE_FILE=$operators
. scripts/check-stack.sh

# A read that asks the database, and a write that no proxy may send twice.
# Neither needs an account. createLabel refuses a visitor with 401.
read_path=/api/v0/registration
read_status=200
write_path=/api/v0/labels
write_status=401

# fail prints its arguments as the case's failure and ends the script.
fail() {
	echo "check-upgrade.sh: $case_name: $*" >&2
	exit 1
}

# fail_with FILE ARGUMENT... prints FILE, the output of a command that
# failed, and then fails with its other arguments.
fail_with() {
	cat "$1" >&2
	shift
	fail "$@"
}

# wait_for WHAT COMMAND... runs COMMAND until it succeeds, for a minute.
wait_for() {
	what=$1
	shift
	now=$(date +%s)
	limit=$((now + 60))
	until "$@"; do
		now=$(date +%s)
		[ "$now" -lt "$limit" ] || fail "waited a minute for $what"
		sleep 0.25
	done
}

# up IMAGE [ARGUMENT...] starts the stack, or the services named, with the
# amplop image IMAGE. Its output is shown only when it fails.
up() {
	export AMPLOP_IMAGE="$1"
	shift
	docker compose up --detach --no-build "$@" > "$work/up.txt" 2>&1 ||
		fail_with "$work/up.txt" "docker compose up failed"
}

# container SERVICE prints the ID of the service's container.
container() {
	docker compose ps --quiet "$1"
}

# runs_newer SERVICE fails unless the service's container was made from the
# newer image: an older amplop answers right too, so no answer would tell.
runs_newer() {
	id=$(container "$1")
	made_from=$(docker inspect --format '{{.Config.Image}}' "$id")
	[ "$made_from" = "$newer" ] || fail "$1 runs the image $made_from after docker compose up, not $newer"
}

# containers prints the ID of every container of the stack that runs.
containers() {
	ids=$(docker compose ps --quiet)
	printf '%s\n' "$ids" | sort
}

# sql STATEMENT prints its result.
sql() {
	docker compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 --no-align --tuples-only -c "$1" < /dev/null
}

# newest_migration prints the number of the newest migration applied.
newest_migration() {
	sql 'SELECT max(version_id) FROM goose_db_version'
}

# hold_update takes the migration lock, as another copy's update does, so
# that an update waits until release_update. deploy/README.md, "When amplop
# is not ready", says where the number comes from.
# DESIGN: from outside the image, so it holds any two releases, and before
# the update locks a table, which would keep the older amplop's requests
# waiting too.
hold_update() {
	docker compose exec -T -e PGAPPNAME=check-upgrade postgres psql -U amplop -d amplop \
		-c "SELECT pg_advisory_lock(crc32('goose'::bytea))" -c 'SELECT pg_sleep(600)' \
		< /dev/null > /dev/null 2>&1 &
	holder=$!
	wait_for "the migration lock" has_session check-upgrade "AND state = 'active' AND query LIKE '%pg_sleep%'"
}

# release_update ends the session that hold_update started.
release_update() {
	sql "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = 'check-upgrade'" > /dev/null
	# psql ends with an error: its session was ended.
	wait "$holder" || true
}

# has_session NAME [CONDITION] tells whether PostgreSQL has a session of
# that name, for which CONDITION holds.
has_session() {
	found=$(sql "SELECT count(*) FROM pg_stat_activity WHERE application_name = '$1' ${2:-}") && [ "$found" -gt 0 ]
}

# ask METHOD PATH COOKIE [CURL ARGUMENT...] sends one request through
# Caddy, with COOKIE as the one that keeps a browser on its copy, and
# prints its status, or 000 when none came. The body goes to $body.
body=/dev/null
ask() {
	method=$1 path=$2 cookie=$3
	shift 3
	# Sec-Fetch-Site: amplop refuses a write that does not say where it
	# comes from. Caddy's certificate is its own.
	curl --silent --insecure --max-time 20 --request "$method" --cookie "lb=$cookie" \
		--header 'Sec-Fetch-Site: same-origin' --header 'Content-Type: application/json' \
		--output "$body" --write-out '%{http_code}' "$@" "$url$path" || true
}

# expect STATUS TYPE PATH asks for PATH and fails unless the answer has
# STATUS and TYPE, its media type or its problem's type.
expect() {
	body=$work/body
	answer=$(ask GET "$3" '' --write-out '%{http_code} %{content_type}')
	body=/dev/null
	case $answer in
	*problem+json)
		problem=$(jq --raw-output .type "$work/body")
		answer="${answer%% *} $problem"
		;;
	esac
	case $answer in
	"$1 $2"*) ;;
	*) fail "$3 answered '$answer', not '$1 $2'" ;;
	esac
}

# start_client NAME METHOD PATH [COOKIE] starts a client that asks until
# stop_clients, or until the script ends, which ends it (check-stack.sh,
# end_background). It adds a line to NAME.log for each answer: when it came,
# its status, and the copy's cookie when Caddy gave it another copy.
clients=
start_client() {
	touch "$work/asking"
	client "$@" &
	clients="$clients $!"
	wait_for "the client $1" has_answers "$1" 1
}

# client is the loop of the client start_client starts, with its arguments.
client() {
	name=$1 method=$2 path=$3 cookie=${4:-}
	# The log is opened once, for the whole loop: a second signal during the
	# cleanup removes $work without a wait for the clients, and a line that
	# opens the log anew meanwhile would make the file again, and $work would
	# stay.
	while [ -e "$work/asking" ]; do
		answer=$(ask "$method" "$path" "$cookie" --write-out '%{http_code} %header{set-cookie}')
		moved=-
		case $answer in
		*' lb='*)
			cookie=${answer#* lb=}
			cookie=${cookie%%;*}
			moved=$cookie
			;;
		esac
		now=$(date -u +%Y-%m-%dT%H:%M:%S)
		echo "$now ${answer%% *} $moved"
		# A short pause: more requests only load the machine.
		sleep 0.05
	done >> "$work/$name.log"
}

# has_answers NAME COUNT tells whether the client has COUNT answers.
has_answers() {
	[ -f "$work/$1.log" ] && answers=$(wc -l < "$work/$1.log") && [ "$answers" -ge "$2" ]
}

# more_answers NAME waits until the client has ten more.
more_answers() {
	count=$(wc -l < "$work/$1.log")
	wait_for "answers to the client $1" has_answers "$1" "$((count + 10))"
}

# stop_clients ends every client.
stop_clients() {
	rm "$work/asking"
	# shellcheck disable=SC2086 # One process a word.
	wait $clients
	clients=
}

# all_answered NAME STATUS fails unless every answer of the client had
# STATUS.
all_answered() {
	others=$(awk -v status="$2" '$2 != status { print $1, $2 }' "$work/$1.log")
	[ -z "$others" ] || fail "the client $1 wants $2 every time, and got:
$others"
}

# An upgrade in one command: amplop answers while it updates the database,
# and its container says that it is starting until it serves.
check_start() {
	up "$older" --wait --wait-timeout 120
	before=$(newest_migration)
	hold_update
	# Caddy waits only until amplop is started, or no visitor would get its
	# answer that it is updating. In the background, for a limit: without
	# --wait, Compose has none for a service that waits for another.
	export AMPLOP_IMAGE="$newer"
	docker compose up --detach --no-build < /dev/null > "$work/up.txt" 2>&1 &
	upping=$!
	wait_for "docker compose up to end while the update is held" up_ended
	wait "$upping" || fail_with "$work/up.txt" "docker compose up failed"

	amplop=$(container amplop)
	wait_for "amplop to answer" answers /api/v0/health 200
	wait_for "as many failed checks as the image allows" failed_enough
	expect 200 application/json /api/v0/health
	expect 503 /api/v0/problems/updating /api/v0/ready
	expect 503 /api/v0/problems/updating "$read_path"
	expect 200 text/html /
	now=$(newest_migration)
	[ "$now" = "$before" ] || fail "the update was not held"
	# Failed checks count once the start period ends, which a held update of
	# seconds cannot show. An hour is this check's own floor, far above the
	# 30 seconds that made Compose give up on an update;
	# https://github.com/akhdanfadh/amplop/issues/18, section 6, sets the
	# image's number from measured times, and may lower this one with it.
	jq --exit-status '.[0].Config.Healthcheck.StartPeriod >= 3600 * 1e9' "$work/container.json" > /dev/null ||
		fail "the container's health check has a start period under an hour, so a long update reads unhealthy"

	release_update
	up "$newer" --wait --wait-timeout 120
	expect 200 application/json /api/v0/ready
	expect "$read_status" application/json "$read_path"
	now=$(newest_migration)
	[ "$now" -gt "$before" ] || fail "amplop serves, and its database is not updated"
}

# up_ended tells whether the docker compose up in the background has ended.
up_ended() {
	! kill -0 "$upping" 2> /dev/null
}

# failed_enough tells whether as many of the container's checks failed as
# would make it unhealthy after its start period, and ends the script once
# it reads anything but starting.
failed_enough() {
	docker inspect "$amplop" > "$work/container.json"
	state=$(jq --raw-output '.[0].State.Health.Status' "$work/container.json")
	[ "$state" = starting ] || fail "the container reads '$state' while the update is held; does the newer image have a migration the older one lacks?"
	jq --exit-status '.[0] | ([.State.Health.Log[] | select(.ExitCode != 0)] | length) >= .Config.Healthcheck.Retries' "$work/container.json" > /dev/null
}

# answers PATH STATUS tells whether PATH answers with STATUS.
answers() {
	answer=$(ask GET "$1" '')
	[ "$answer" = "$2" ]
}

# The update before the switch: the older amplop serves all along, also
# when the newer Compose file names another PostgreSQL image, and the start
# after it finds nothing to update.
check_step() {
	# An image of the check's own in place of an older PostgreSQL, so that
	# none is downloaded: Compose sees another name and another image.
	postgres=$(docker compose config --images postgres)
	case $postgres in
	'' | *[[:space:]]*) fail "docker compose config should name one image for postgres, and named: '$postgres'" ;;
	esac
	docker build --quiet --tag amplop:check-postgres - > /dev/null <<-DOCKERFILE
		FROM $postgres
		LABEL check-upgrade=older
	DOCKERFILE
	cat > "$work/older.yaml" <<-YAML
		services: {postgres: {image: amplop:check-postgres}}
	YAML
	COMPOSE_FILE=$operators:$work/older.yaml
	up "$older" --wait --wait-timeout 120
	COMPOSE_FILE=$operators

	before=$(newest_migration)
	postgres=$(container postgres)
	amplop=$(container amplop)
	start_client reads GET "$read_path"
	start_client writes POST "$write_path"
	hold_update
	export AMPLOP_IMAGE="$newer"
	docker compose run --rm --no-deps -T amplop migrate < /dev/null > "$work/migrate.txt" 2>&1 &
	migrate=$!
	wait_for "amplop migrate" migrating
	more_answers reads
	more_answers writes
	now=$(container postgres)
	[ "$now" = "$postgres" ] || fail "amplop migrate replaced PostgreSQL"
	now=$(newest_migration)
	[ "$now" = "$before" ] || fail "the update was not held"
	release_update
	wait "$migrate" || fail_with "$work/migrate.txt" "amplop migrate failed"
	more_answers reads
	more_answers writes
	stop_clients
	all_answered reads "$read_status"
	all_answered writes "$write_status"
	after=$(newest_migration)
	[ "$after" -gt "$before" ] || fail "amplop migrate did not update the database"
	now=$(container amplop)
	[ "$now" = "$amplop" ] || fail "amplop migrate replaced amplop"

	rows=$(sql 'SELECT count(*) FROM goose_db_version')
	up "$newer" --wait --wait-timeout 120
	now=$(container postgres)
	[ "$now" != "$postgres" ] || fail "docker compose up did not replace PostgreSQL, so this case proves nothing"
	runs_newer amplop
	now=$(sql 'SELECT count(*) FROM goose_db_version')
	[ "$now" = "$rows" ] || fail "the start after amplop migrate updated the database"
	expect "$read_status" application/json "$read_path"
}

# migrating tells whether amplop migrate has begun, or ended.
migrating() {
	has_session "amplop migrate" || ! kill -0 "$migrate" 2> /dev/null
}

# Copies replaced one at a time, the worker first. A client of each api
# copy asks all along.
check_copies() {
	make_caddyfile
	COMPOSE_FILE=$operators:$several
	up "$older" --wait --wait-timeout 120
	for copy in api-1 api-2; do
		wait_for "Caddy to find $copy" has_copy "$copy"
	done
	for copy in api-1 api-2; do
		cookie=$(copy_cookie "$copy")
		start_client "$copy-reads" GET "$read_path" "$cookie"
		start_client "$copy-writes" POST "$write_path" "$cookie"
	done

	before=$(newest_migration)
	export AMPLOP_IMAGE="$newer"
	docker compose run --rm --no-deps -T amplop migrate < /dev/null > "$work/migrate.txt" 2>&1 ||
		fail_with "$work/migrate.txt" "amplop migrate failed"
	after=$(newest_migration)
	[ "$after" -gt "$before" ] || fail "amplop migrate did not update the database"
	# The name of its sessions says its role, and then its worker's name. In
	# the role all, amplop would keep every other promise here too.
	has_session "amplop worker worker" || fail "amplop is not the worker copy"

	# What the copies use, and Caddy. Nothing changed there, so nothing may
	# be replaced: Caddy depends on the copies, and Compose would replace
	# them all along with it.
	before=$(containers)
	up "$newer" --no-deps --wait --wait-timeout 120 postgres meilisearch caddy
	now=$(containers)
	[ "$now" = "$before" ] || fail "docker compose up of what the copies use, and Caddy, replaced a container"
	for copy in amplop api-1 api-2; do
		# Stopped and started, as up does in one step, to read when it ended.
		old=$(container "$copy")
		docker compose stop "$copy" > "$work/stop.txt" 2>&1 || fail_with "$work/stop.txt" "docker compose stop $copy failed"
		ended=$(docker inspect --format '{{.State.FinishedAt}} {{.State.ExitCode}}' "$old")
		[ "${ended#* }" = 0 ] || fail "$copy did not stop by itself: it ended with exit code ${ended#* }"
		echo "${ended%%.*}" > "$work/$copy.ended"
		up "$newer" --wait --wait-timeout 120 "$copy"
		runs_newer "$copy"
		[ "$copy" = amplop ] || wait_for "Caddy to find the new $copy" has_copy "$copy"
	done
	stop_clients
	for client in api-1-reads api-2-reads; do
		all_answered "$client" "$read_status"
	done
	for client in api-1-writes api-2-writes; do
		all_answered "$client" "$write_status"
	done
	# A client changes copies when its own stops, and only then.
	for kind in reads writes; do
		check_moves "api-1-$kind" api-1 api-2 api-1
		check_moves "api-2-$kind" api-2 api-1
	done

	# A copy that is gone, with no word that it stops. A client of its own
	# reads all along, so nearly always some requests come before Caddy's next
	# check, which would leave the copy out by itself. It only reads: Caddy
	# sends a GET again when the copy breaks it off, and a write never
	# (https://caddyserver.com/docs/caddyfile/directives/reverse_proxy,
	# lb_retry_match). The write after it cannot connect, so it may go to the
	# other copy.
	cookie=$(copy_cookie api-2)
	start_client gone-reads GET "$read_path" "$cookie"
	docker compose kill api-2 > "$work/kill.txt" 2>&1 || fail_with "$work/kill.txt" "docker compose kill api-2 failed"
	gone=$(ask POST "$write_path" "$cookie")
	# Read right after the write: Caddy forgets a failed request once
	# fail_duration has passed.
	docker compose exec -T caddy wget -qO- http://127.0.0.1:2019/reverse_proxy/upstreams < /dev/null > "$work/upstreams.json"
	more_answers gone-reads
	stop_clients
	[ "$gone" = "$write_status" ] || fail "a write to a copy that is gone answered $gone, not $write_status from the other one"
	all_answered gone-reads "$read_status"
	# With fail_duration, Caddy counts the requests that just failed and
	# leaves the copy out for them. A visitor can make requests fail, so the
	# guide's configuration must count none
	# (https://caddyserver.com/docs/api#get-reverse-proxyupstreams).
	jq --exit-status 'length == 2 and all(.[]; .fails == 0)' "$work/upstreams.json" > /dev/null ||
		fail "Caddy counts failed requests against a copy, so a visitor could take the copies out; does the guide's configuration set fail_duration?"
}

# make_caddyfile makes the stack's Caddyfile: deploy/'s, with the line that
# names the one copy replaced by the guide's configuration for several. The
# copies' stop delay follows from it, as the guide says.
make_caddyfile() {
	awk '/^### Upgrading several copies$/ { section = 1; next }
		/^##/ && !inside { section = 0 }
		section && /^```caddyfile$/ { blocks++; inside = 1; next }
		/^```$/ { inside = 0 }
		inside
		END { exit blocks != 1 }' deploy/README.md > "$work/several-copies" ||
		fail "deploy/README.md, Upgrading several copies, needs one caddyfile block"
	mkdir "$work/caddy"
	awk -v several="$work/several-copies" '
		$0 == "\treverse_proxy amplop:8080" { while ((getline line < several) > 0) print line; replaced++; next }
		{ print }
		END { exit replaced != 1 }' deploy/caddy/Caddyfile > "$work/caddy/Caddyfile" ||
		fail "deploy/caddy/Caddyfile needs one line 'reverse_proxy amplop:8080', which deploy/README.md says to replace"
	interval=$(sed -n 's/^[[:space:]]*health_interval \([0-9][0-9]*\)s$/\1/p' "$work/several-copies")
	[ -n "$interval" ] || fail "the caddyfile block in deploy/README.md needs a health_interval in seconds"
	# Longer than the interval by 4 seconds, as in the guide's example. The
	# guide's own `5s`, and its `2 seconds` above the steps, are not read here:
	# change them with the block.
	export CHECK_UPGRADE_CADDY="$work/caddy" CHECK_UPGRADE_STOP_DELAY="$((interval + 4))s"
}

# copy_cookie COPY prints the cookie with which Caddy sends a browser to
# COPY: its address, hashed with an empty secret
# (https://caddyserver.com/docs/caddyfile/directives/reverse_proxy, "cookie").
copy_cookie() {
	# HMAC pads its key with zeros (RFC 2104, section 2), so a zero byte is
	# the empty key, which some openssl versions refuse.
	printf '%s:8080' "$1" > "$work/address"
	hash=$(openssl dgst -sha256 -mac HMAC -macopt hexkey:00 "$work/address")
	echo "${hash##* }"
}

# has_copy COPY tells whether Caddy sends a browser of COPY's there: it
# answers, and gives the browser no other copy's cookie.
has_copy() {
	cookie=$(copy_cookie "$1")
	moved=$(ask GET "$read_path" "$cookie" --write-out '%{http_code} %header{set-cookie}')
	[ "$moved" = "$read_status " ]
}

# check_moves CLIENT FIRST NEXT... fails unless Caddy moved the client from
# the copy FIRST to each NEXT in turn, each time before the copy it left
# had ended.
check_moves() {
	moving=$1 left=$2
	shift 2
	awk '$3 != "-" { print $1, $3 }' "$work/$moving.log" > "$work/moves"
	moves=$(wc -l < "$work/moves")
	[ "$moves" -eq "$#" ] || {
		for copy in api-1 api-2; do
			cookie=$(copy_cookie "$copy")
			read -r ended < "$work/$copy.ended"
			echo "$copy ended at $ended; its cookie is $cookie" >&2
		done
		cat "$work/moves" >&2
		fail "Caddy moved the client $moving $moves times, not $#"
	}
	for next in "$@"; do
		read -r moved_at cookie
		want=$(copy_cookie "$next")
		[ "$cookie" = "$want" ] || fail "Caddy moved the client $moving from $left to another copy than $next"
		# Both are UTC times of one form, so their order is the alphabet's.
		# On Docker Desktop they come from two clocks; Caddy moves a client
		# at least about 3 seconds before the copy ends, far above their
		# difference.
		read -r ended < "$work/$left.ended"
		awk -v moved_at="$moved_at" -v ended="$ended" 'BEGIN { exit !(moved_at < ended) }' ||
			fail "Caddy moved the client $moving from $left at $moved_at, and $left had ended at $ended"
		left=$next
	done < "$work/moves"
}

claim_stack
"check_$case_name"
echo "check-upgrade.sh: $case_name kept its promises"
