#!/bin/sh
# Prints the head a record in measure/records opens with: when, which commit
# amplop was built from, with the files of which checkout, on what machine,
# with what mail, how much disk it takes, and what else ran. It reads the
# running stack that Compose's own variables name (COMPOSE_FILE,
# COMPOSE_ENV_FILES), and changes nothing.
# A record is public: the machine is described by its system and size, never
# by its name, and other containers are counted, never named.
# Needs jq and git. Example:
#   measure/record-head.sh "Searches at the laptop size"
set -eu
title=${1:?give the record a title}

# Each value is read before anything is printed, so a failed command stops
# the script and never leaves a hole in a record.
date=$(date -u +%Y-%m-%d)
folder=$(dirname "$0")
commit=$("$folder/commit.sh")

info=$(docker info --format json)
machine=$(printf '%s' "$info" | jq -r '
	"\(.OperatingSystem), Linux \(.KernelVersion), \(.Architecture), \(.NCPU) cores, " +
	"\(.MemTotal / 1e8 | round / 10) GB of memory, Docker \(.ServerVersion)"')
if command -v lscpu > /dev/null; then
	cpu=$(lscpu --json)
	processor=$(printf '%s' "$cpu" | jq -r '.lscpu[] | select(.field == "Model name:").data')
else
	processor=$(sysctl -n machdep.cpu.brand_string)
fi

# The seeding tool's facts (backend/internal/seed/facts.go), through
# amplop's container: cp prints a tar archive of the file.
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
docker compose cp amplop:/var/lib/amplop/content/seed.json - > "$archive"
facts=$(tar -xOf "$archive")
finished=$(printf '%s' "$facts" | jq -r .finishedAt)
if [ "$finished" = null ]; then
	echo "record-head.sh: the seeding of this stack was stopped: run it again first, and it goes on" >&2
	exit 1
fi
changing=$(printf '%s' "$facts" | jq -r .changing)
if [ "$changing" != false ]; then
	echo "record-head.sh: a change of this stack's mail was stopped: run change-mail again first, and it goes on" >&2
	exit 1
fi
mail=$(printf '%s' "$facts" | jq -r '
	"\(.members) members, each with \(.messagesPerMember) messages and \(.bytesPerMember / 1e9) GB, " +
	"changes since: \(.changes)\(if .archiveSha256 == "" then ", of made-up words: never for a record" else "" end)"')
# The tool of the last change or, with none, of the seeding: it makes all of
# this mail again.
tool=$(printf '%s' "$facts" | jq -r '"commit \(.commit), the mail'\''s SHA-256 \(.mailSha256)"')
# The seeding's files alone: a run's second accounts add theirs to the same
# folder, uncounted.
files=$(printf '%s' "$facts" | jq -r .files)

config=$(docker compose config --format json)
project=$(printf '%s' "$config" | jq -r .name)
volumes=$(docker system df -v --format '{{json .Volumes}}')
# size VOLUME prints what the stack's volume takes on the disk.
size() {
	printf '%s' "$volumes" | jq -er --arg name "${project}_$1" '.[] | select(.Name == $name).Size' || {
		echo "record-head.sh: this stack has no volume ${project}_$1" >&2
		return 1
	}
}
content=$(size content)
database=$(size postgres)
# Not through size: the files of the index say 2 TiB each, whatever they take
# (MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE in deploy/compose.yaml).
usage=$(docker compose exec -T meilisearch du -sk /meili_data < /dev/null)
# In kilobytes, printed here as docker system df prints the sizes beside it.
index=$(printf '%s' "$usage" | awk '{
	bytes = $1 * 1024
	if (bytes < 1e9) printf "%.4gMB", bytes / 1e6; else printf "%.4gGB", bytes / 1e9
}')

# The commit amplop's image was built from: its build in compose.yaml labels
# it, and one built another way has no label.
amplop=$(docker compose ps -q amplop)
container=$(docker inspect "$amplop")
built=$(printf '%s' "$container" | jq -r '
	.[0].Config.Labels["org.opencontainers.image.revision"] // "" | if . == "" then "not known" else . end')

ours=$(docker compose ps -q)
stats=$(docker stats --no-stream --no-trunc --format json)
# A container that starts or stops meanwhile has "--" for its share.
others=$(printf '%s' "$stats" | jq -rs --arg ours "$ours" '
	($ours | split("\n")) as $ours
	| map(select(.ID as $id | $ours | index($id) | not))
	| "\(length) other containers, together using " +
	  "\(map(.CPUPerc | rtrimstr("%") | tonumber? // 0) | add // 0 | round)% of one core"')
uptime=$(uptime)
load=${uptime##*load average*: }

cat <<EOT
# $title

| | |
|---|---|
| Date | $date |
| amplop built from | $built |
| Measured with the files of | $commit |
| Machine | $machine |
| Processor | $processor |
| Mail | $mail |
| Seeding tool | $tool |
| On the disk | content $content, $files files of it from the seeding, database $database, search index $index |
| Also running | $others; load average $load |
EOT
