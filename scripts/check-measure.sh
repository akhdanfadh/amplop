#!/bin/sh
# Tries the files of measure/ with the smallest whole run: the seeding, the
# emulator, the proxy, the load, and the record; not fetch-enron.sh, since the
# seeding's words are made up. No time limit holds, since this machine is not
# the one a limit is for. CONTRIBUTING.md, "Make", says when to run it.
# Removes the stack and its data however it ends.
# Example:
#   scripts/check-measure.sh
set -eu

# Its own image name and project. Stop any other stack made from
# docker/compose.yaml first: its subnets are fixed.
image=amplop:check-measure
project=amplop-check-measure
url=https://localhost:8443
here=$(pwd)
COMPOSE_FILE=$here/docker/compose.yaml:$here/measure/compose.yaml
. scripts/check-stack.sh

docker build --tag "$image" --file docker/Dockerfile .
# The seeding's made-up words need no archive, but its service mounts one.
export AMPLOP_SEED_COMMIT=check AMPLOP_SEED_ARCHIVE=/dev/null

docker compose build seed google-emulator
claim_stack
# Its output holds the members' password.
docker compose run --rm seed fill --size try </dev/null >/dev/null
docker compose up --detach --no-build --wait --wait-timeout 300
timeout -k 10s 2m docker compose exec -T amplop amplop rebuild-search </dev/null

# Nothing done on the stack can reach a real person: from amplop's network,
# which the emulator shares, there is no route out. With a way out this
# connects or fails with another error.
# shellcheck disable=SC2016 # JavaScript, not the shell's.
if ! docker compose exec -T google-emulator node -e '
	require("net").connect(443, "1.1.1.1")
		.on("connect", () => process.exit(1))
		.on("error", ({ code }) => process.exit(code === "ENETUNREACH" ? 0 : 1))' </dev/null; then
	echo "The stack has a way out to the internet: measure/compose.yaml must keep edge internal." >&2
	exit 1
fi
# And no way to this machine's own services: an isolated network gives the
# machine no address, so Docker names no gateway.
for network in edge db; do
	addresses=$(docker network inspect --format '{{json .IPAM.Config}}' "${project}_$network")
	gateway=$(printf '%s' "$addresses" | jq -r '[.[].Gateway // empty] | join(", ")')
	if [ -n "$gateway" ]; then
		echo "The stack can reach this machine at $gateway: measure/compose.yaml must keep $network isolated." >&2
		exit 1
	fi
done

measure/run.sh --quick "Check"

# load SECONDS ... runs the load alone, measured for SECONDS, with docker
# compose run's other options as arguments. In 10 seconds each member does
# every kind of action.
load() {
	seconds=$1
	shift
	docker compose run --rm -T --no-deps -e WARM_UP_SECONDS=1 -e MEASURED_SECONDS="$seconds" "$@" k6 run --quiet /run.js </dev/null
}

# refused WORDS ... fails unless the load with the options after WORDS stops
# before it starts, and says WORDS.
refused() {
	words=$1
	shift
	if said=$(load 10 "$@" 2>&1); then
		echo "The load ran, and should have said: $words" >&2
		exit 1
	fi
	case $said in
	*"$words"*) ;;
	*)
		printf 'The load should have said "%s", and said:\n%s\n' "$words" "$said" >&2
		exit 1
		;;
	esac
}
refused "READ_LIMIT is not a number" -e SEARCH_LIMIT=0
# k6's own user reads it, hence the mode.
echo "not the members' password" > "$work/password"
chmod 644 "$work/password"
refused "member1@amplop.example could not sign in: 401" -e READ_LIMIT=0 -e SEARCH_LIMIT=0 \
	--volume "$work/password:/content/seed-password:ro"

# changed OLD NEW makes $work/run.js, a copy of the load with the text NEW in
# place of OLD, which one line of it has.
changed() {
	OLD=$1 NEW=$2 awk '
		at = index($0, ENVIRON["OLD"]) {
			$0 = substr($0, 1, at - 1) ENVIRON["NEW"] substr($0, at + length(ENVIRON["OLD"]))
			found++
		}
		{ print }
		END { exit found != 1 }' measure/run.js > "$work/run.js" || {
		echo "One line of measure/run.js should have: $1" >&2
		exit 1
	}
	chmod 644 "$work/run.js"
}

# A member without mail of a kind, whose turns it would else leave out.
kinds='for (const [kind, ids] of Object.entries(mail)) {'
changed "$kinds" "if (email.startsWith(\"member3@\")) mail.long.clear(); $kinds"
refused "member3@amplop.example has no mail to open of the kind" -e READ_LIMIT=0 -e SEARCH_LIMIT=0 \
	--volume "$work/run.js:/run.js:ro"

# failed WHAT SECONDS ... runs the load for SECONDS with the options after
# it, which hold no limit unless they give one. It fails unless k6 ends as
# for a threshold that failed, which run.sh takes for a failed run. What it
# said is then in $said, and in $whole, $needed, and $wrong how many actions
# ran whole, how many a run needs, and how many answers were wrong.
failed() {
	what=$1 seconds=$2
	shift 2
	code=0
	said=$(load "$seconds" -e READ_LIMIT=0 -e SEARCH_LIMIT=0 "$@" 2>&1) || code=$?
	counts=$(printf '%s\n' "$said" |
		sed -nE 's/^([0-9]+) actions ran whole \(a run needs ([0-9]+)\), and ([0-9]+) of .*/\1 \2 \3/p')
	if [ "$code" -ne 99 ] || [ -z "$counts" ]; then
		unexpected "k6 should have ended with 99 and its numbers, not with $code"
	fi
	read -r whole needed wrong <<-EOF
		$counts
	EOF
}
# unexpected WHY stops the script with what the last load said.
unexpected() {
	printf 'A load in which %s: %s. It said:\n%s\n' "$what" "$1" "$said" >&2
	exit 1
}

# After amplop restarted by itself, which Docker's own restart looks like, the
# emulator is healthy and out of reach. The loads below then show that the
# command run.js names repairs it.
container=$(docker compose ps --quiet amplop)
docker restart "$container" >/dev/null
docker compose up --detach --no-build --wait --wait-timeout 300
refused "run docker compose restart google-emulator" -e READ_LIMIT=0 -e SEARCH_LIMIT=0
docker compose restart google-emulator
docker compose up --detach --no-build --wait --wait-timeout 300

# What the record says of the load is held by what one load sent, as the
# proxy logs it. The log is on for this check alone: writing it would be part
# of what a measurement measures. It holds search words and sessions, so it
# stays in a file of the proxy's container, and nothing here prints it.
logging=$(awk '
	{ print }
	$0 == "\ttls internal" {
		print "\tlog {\n\t\toutput file /tmp/requests.log\n\t}"
		print "\tlog_append session {cookie.__Host-amplop-session}"
	}' measure/caddy/Caddyfile)
printf '%s\n' "$logging" | docker compose exec -T proxy caddy reload --config - --adapter caddyfile

# The action k6 may start too many, each member's 4th of the warm-up or 23rd
# of the rest, is a message and a list at a date: neither changes what is
# counted below.
failed "no answer can meet its limit" 22 -e WARM_UP_SECONDS=3 -e READ_LIMIT=0.001 -e SEARCH_LIMIT=0.001
exceeded=$(printf '%s\n' "$said" | grep -c 'exceeded') || true
[ "$exceeded" -eq 6 ] || unexpected "$exceeded rows say so, not the 6 with a limit"
# In 22 actions each member opens the inbox 6 times and automatic mail 3
# times, and once each in the warm-up.
for row in "| The inbox's newest page | 0.001 ms, **exceeded** | 30 |" "| Automatic mail | 15 |"; do
	case $said in
	*"$row"*) ;;
	*) unexpected "the numbers should be of the 22 seconds after the warm-up alone: \"$row\"" ;;
	esac
done

# Each member's requests in the order they were sent; a sign-in has no session
# yet.
requests=$(docker compose exec -T proxy cat /tmp/requests.log </dev/null)
sent=$(printf '%s' "$requests" | jq -cs '
	map(select(.session != "") | {session, uri: .request.uri, at: (.ts - .duration)}) | group_by(.session) | map(
		sort_by(.at) | map(.uri) | {
			lists: map(select(startswith("/api/v0/conversations?limit=50&place="))),
			searches: map(select(startswith("/api/v0/conversations/search?q="))),
			opened: map(select(test("^/api/v0/conversations/[^/?]+$"))),
			messages: map(capture("^/api/v0/messages/(?<id>[^/]+)/").id)
		})')
# The middle of the mail's years, written as the load writes a date, so that
# the two compare as text.
docker compose cp amplop:/var/lib/amplop/content/seed.json "$work/seed.json"
middle=$(jq -r '[.firstDay, .lastDay | fromdate] | add / 2 | todate' "$work/seed.json")
# sends FILTER WHY fails with WHY unless the jq FILTER is true of $sent. The
# filter may use $middle.
sends() {
	printf '%s' "$sent" | jq -e --arg middle "$middle" "$1" >/dev/null || unexpected "$2"
}
sends 'length == 5 and (map(.lists + .searches + .opened | length) | max - min <= 2)' \
	"five members should each send the same share"
sends 'all(.[].lists; map(contains("&before=")) == [range(length) | . % 2 == 1]
		and all(.[] | select(contains("&before=") | not); endswith("&place=inbox")))' \
	"a member's lists should be the inbox's newest page and one at a date in turn"
# Old pages cost more than new ones, so the dates must lie apart too. There are
# some 30 of them: chance alone never puts all in one half.
# shellcheck disable=SC2016 # jq's variable, not the shell's.
sends '[.[].lists[] | capture("&place=(?<place>[^&]+)&before=(?<date>.+)")]
		| (map(.place) | unique | length > 1) and (map(.date) | unique | length) == length
			and (map(.date) | min < $middle and max > $middle)' \
	"the lists at a date should be of any place, each at another date, in both halves of the mail's years"
sends 'all(.[].searches; map(split("%20") | length) == [1, 2])' \
	"a member's searches should have one word and two in turn"
messages=$(printf '%s' "$sent" | jq -c '[.[].messages[]] | unique')
newest=$(docker compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 -At -v messages="$messages" <<'EOF'
SELECT count(*) > 0 AND bool_and(NOT EXISTS (
	SELECT FROM messages AS later
	WHERE later.connected_account_id = message.connected_account_id AND later.provider_thread_id = message.provider_thread_id
	  AND (later.internal_date, later.id) > (message.internal_date, message.id)))
FROM messages AS message WHERE id::text IN (SELECT jsonb_array_elements_text(:'messages'::jsonb));
EOF
)
[ "$newest" = t ] || unexpected "each message opened should be the newest of its conversation"

# With limits every answer meets, so that nothing else can fail it.
changed 'search(member, Math.floor(turn / 10));' '{}'
failed "nobody searches" 10 -e READ_LIMIT=60000 -e SEARCH_LIMIT=60000 --volume "$work/run.js:/run.js:ro"
if [ "$whole" -lt "$needed" ] || [ "$wrong" -ne 0 ]; then
	unexpected "nothing else should be wrong"
fi

changed 'pick(words).slice(0, 1 + (turn % 2)).join(" ")' '"zzzzqqqqzzzz"'
failed "no search finds mail" 10 --volume "$work/run.js:/run.js:ro"
if [ "$whole" -lt "$needed" ] || [ "$wrong" -ne 5 ]; then
	unexpected "the 5 searches should be wrong, and nothing else"
fi

changed 'openList(member, ' 'openList(n % members === 2 ? null : member, '
failed "one member opens no list" 10 --volume "$work/run.js:/run.js:ro"
if [ "$whole" -ge "$needed" ] || [ "$wrong" -ne 0 ]; then
	unexpected "their actions should be missing, and nothing else wrong"
fi

# At a port where nothing listens. k6 prints the address of such a request
# by itself, and a search's holds words of the seeded mail.
changed 'http.get(site + path' 'http.get((request === "search" ? "https://localhost:1" : site) + path'
failed "no search gets an answer" 10 --volume "$work/run.js:/run.js:ro"
case $said in
*"search?q="*) unexpected "it should not print a search's address" ;;
esac
[ "$wrong" -eq 5 ] || unexpected "the 5 searches should be wrong, and nothing else"
