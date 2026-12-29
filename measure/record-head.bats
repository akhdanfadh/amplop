#!/usr/bin/env bats
# Tests the head measure/record-head.sh prints for a record, which is
# public: that it has every field, that it names neither the machine nor
# what else runs there, and that it is whole or not there at all. A fake
# docker answers for a seeded stack beside two other containers. The script
# finds the fakes and the few programs it needs, and nothing else, so it
# reads the same machine everywhere. Needs jq. make check-scripts runs it.

load ../scripts/on-failure

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin"
	for program in awk cat date dirname git jq mktemp rm sh tar; do
		path=$(command -v "$program")
		ln -s "$path" "$FAKE/bin/$program"
	done

	# docker prints the file that answers its arguments, or fails when the
	# file fails holds that one's name.
	cat > "$FAKE/bin/docker" <<-'EOF'
		#!/bin/sh
		case $* in
		"compose exec -T meilisearch du -sk /meili_data") answer=du ;;
		"compose exec -T meilisearch awk "*" /proc/meminfo") answer=meminfo ;;
		"info "*) answer=info ;;
		"compose cp amplop:/var/lib/amplop/content/seed.json -") answer=seed.tar ;;
		"compose config "*) answer=config ;;
		"compose ps -q") answer=ps ;;
		"compose ps -q amplop") answer=amplop ;;
		"compose ps -q meilisearch") answer=meilisearch ;;
		"inspect ours1") answer=container ;;
		"inspect ours2") answer=engine ;;
		"system df -v "*) answer=volumes ;;
		"stats --no-stream --no-trunc "*) answer=stats ;;
		*) echo "unexpected: docker $*" >&2; exit 1 ;;
		esac
		if [ "$(cat "$FAKE/fails" 2>/dev/null)" = "$answer" ]; then
			echo "docker cannot tell: $answer" >&2
			exit 1
		fi
		if [ "$answer" = meminfo ]; then
			exec awk "$6" "$FAKE/meminfo"
		fi
		cat "$FAKE/$answer"
	EOF
	cat > "$FAKE/bin/lscpu" <<-'EOF'
		#!/bin/sh
		echo '{"lscpu": [{"field": "Architecture:", "data": "x86_64"}, {"field": "Model name:", "data": "Fast(R) Chip"}]}'
	EOF
	cat > "$FAKE/bin/uptime" <<-'EOF'
		#!/bin/sh
		echo ' 20:43:01 up 3 days,  2:01,  1 user,  load average: 0.28, 0.31, 0.30'
	EOF
	chmod +x "$FAKE/bin/docker" "$FAKE/bin/lscpu" "$FAKE/bin/uptime"
	export FAKE

	printf '276172\t/meili_data\n' > "$FAKE/du"
	printf '%s\n' 'MemTotal:       15615784 kB' 'SwapCached:       137132 kB' 'SwapTotal:       8388604 kB' > "$FAKE/meminfo"
	cat > "$FAKE/info" <<-'EOF'
		{"Name": "my-server", "OperatingSystem": "Ubuntu 26.04.1 LTS", "KernelVersion": "7.0.0", "Architecture": "x86_64",
		 "NCPU": 4, "MemTotal": 15990562816, "ServerVersion": "29.10.2"}
	EOF
	facts '"2026-12-27T10:00:00Z"' false
	echo '{"name": "trial", "services": {"meilisearch": {"image": "getmeili/meilisearch:v9.9.9"}}}' > "$FAKE/config"
	printf '%s\n' ours1 ours2 > "$FAKE/ps"
	echo ours1 > "$FAKE/amplop"
	echo ours2 > "$FAKE/meilisearch"
	# Not the one the files name, which nobody has started yet.
	echo '[{"Config": {"Image": "getmeili/meilisearch:v1.60.2@sha256:0123abcd"}}]' > "$FAKE/engine"
	echo '[{"Config": {"Labels": {"org.opencontainers.image.revision": "abc789"}}}]' > "$FAKE/container"
	cat > "$FAKE/volumes" <<-'EOF'
		[{"Name": "trial_content", "Size": "689.2MB"}, {"Name": "trial_postgres", "Size": "126.5MB"},
		 {"Name": "trial_meilisearch", "Size": "282.8MB"}, {"Name": "blog_postgres", "Size": "9GB"}]
	EOF
	cat > "$FAKE/stats" <<-'EOF'
		{"ID": "ours1", "Name": "trial-amplop-1", "CPUPerc": "50.00%"}
		{"ID": "other1", "Name": "my-blog", "CPUPerc": "1.40%"}
		{"ID": "ours2", "Name": "trial-postgres-1", "CPUPerc": "30.00%"}
		{"ID": "other2", "Name": "my-photos", "CPUPerc": "0.90%"}
	EOF
}

# facts FINISHED CHANGING [ARCHIVE] packs the facts of a seeding, the first
# two as they stand in JSON, as docker compose cp gives them.
facts() {
	cat > "$BATS_TEST_TMPDIR/seed.json" <<-EOF
		{"members": 5, "messagesPerMember": 2000, "bytesPerMember": 200000000, "addresses": ["member1@amplop.example"],
		 "files": 12980, "archiveSha256": "${3-aaa}", "mailSha256": "abc123", "commit": "def456",
		 "startedAt": "2026-12-27T09:00:00Z", "finishedAt": $1, "changes": 1, "changing": $2}
	EOF
	tar -cf "$FAKE/seed.tar" -C "$BATS_TEST_TMPDIR" seed.json
}

# record_head runs the script for a record named Trial, its standard output
# alone in $output and the rest in $stderr.
record_head() {
	run --separate-stderr env PATH="$FAKE/bin" "$BATS_TEST_DIRNAME/record-head.sh" "Trial"
}

bats_require_minimum_version 1.5.0

@test "the head has every field" {
	record_head

	[ "$status" -eq 0 ]
	# The day and the checkout are the ones of this run.
	commit=$("$BATS_TEST_DIRNAME/commit.sh")
	printf '%s\n' "$output" > "$BATS_TEST_TMPDIR/head.md"
	sed -E 's/^\| Date \| [0-9]{4}-[0-9]{2}-[0-9]{2} \|$/| Date | today |/' "$BATS_TEST_TMPDIR/head.md" > "$BATS_TEST_TMPDIR/today.md"
	diff -u - "$BATS_TEST_TMPDIR/today.md" <<-EOF
		# Trial

		| | |
		|---|---|
		| Date | today |
		| amplop built from | abc789 |
		| Measured with the files of | $commit |
		| Machine | Ubuntu 26.04.1 LTS, Linux 7.0.0, x86_64, 4 cores, 16 GB of memory, Docker 29.10.2, 8.6 GB of swap |
		| Processor | Fast(R) Chip |
		| Mail | 5 members, each with 2000 messages and 0.2 GB, changes since: 1 |
		| Seeding tool | commit def456, the mail's SHA-256 abc123 |
		| Search engine | getmeili/meilisearch:v1.60.2 |
		| On the disk | content 689.2MB, 12980 files of it from the seeding, database 126.5MB, search index 282.8MB |
		| Also running | 2 other containers, together using 2% of one core; load average 0.28, 0.31, 0.30 |
	EOF
}

@test "an image that does not say its commit is told from one that does" {
	# The label is empty when AMPLOP_SEED_COMMIT was not set for the build, and
	# missing from an image compose.yaml did not build, e.g. a release's.
	for labels in '{"org.opencontainers.image.revision": ""}' '{}' null; do
		echo "[{\"Config\": {\"Labels\": $labels}}]" > "$FAKE/container"

		record_head

		[ "$status" -eq 0 ]
		[[ "$output" == *"| amplop built from | not known |"* ]]
	done
}

@test "mail of made-up words is named" {
	facts '"2026-12-27T10:00:00Z"' false ""

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *"changes since: 1, of made-up words: never for a record |"* ]]
}

@test "a container that starts or stops meanwhile counts, with no share" {
	echo '{"ID": "other3", "Name": "my-backup", "CPUPerc": "--"}' >> "$FAKE/stats"

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Also running | 3 other containers, together using 2% of one core;"* ]]
}

@test "neither the machine nor another container is named" {
	record_head

	[ "$status" -eq 0 ]
	for name in my-server my-blog my-photos blog_postgres; do
		[[ "$output" != *"$name"* ]]
	done
}

@test "a stack that runs alone says so" {
	head -n 1 "$FAKE/stats" > "$FAKE/alone"
	mv "$FAKE/alone" "$FAKE/stats"

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Also running | 0 other containers, together using 0% of one core;"* ]]
}

@test "the search index's size is what it takes, not what its files say" {
	sed 's/282.8MB/2.199TB/' "$FAKE/volumes" > "$FAKE/said"
	mv "$FAKE/said" "$FAKE/volumes"
	printf '18300000\t/meili_data\n' > "$FAKE/du"

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *", search index 18.74GB |"* ]]
}

@test "a machine without swap says so" {
	printf 'SwapTotal:             0 kB\n' > "$FAKE/meminfo"

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *", 0 GB of swap |"* ]]
}

@test "nothing is printed when the search index's size cannot be read" {
	echo du > "$FAKE/fails"

	record_head

	[ "$status" -ne 0 ]
	[ -z "$output" ]
	[[ "$stderr" == *"docker cannot tell: du"* ]]
}

@test "a Mac names its processor and its load too" {
	# It has no lscpu, and its uptime writes the load its own way.
	rm "$FAKE/bin/lscpu"
	cat > "$FAKE/bin/sysctl" <<-'EOF'
		#!/bin/sh
		[ "$*" = "-n machdep.cpu.brand_string" ] && echo "Apple Chip"
	EOF
	cat > "$FAKE/bin/uptime" <<-'EOF'
		#!/bin/sh
		echo '20:43  up 3 days,  2:01, 1 user, load averages: 1.28 1.31 1.30'
	EOF
	chmod +x "$FAKE/bin/sysctl"

	record_head

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Processor | Apple Chip |"* ]]
	[[ "$output" == *"; load average 1.28 1.31 1.30 |"* ]]
}

@test "nothing is printed when docker cannot answer" {
	for answer in info seed.tar meminfo config ps amplop container meilisearch engine volumes stats; do
		echo "$answer" > "$FAKE/fails"

		record_head

		[ "$status" -ne 0 ]
		[ -z "$output" ]
		[[ "$stderr" == *"docker cannot tell: $answer"* ]]
	done
}

@test "nothing is printed when another program fails" {
	for program in git lscpu uptime; do
		mv "$FAKE/bin/$program" "$FAKE/kept"
		cat > "$FAKE/bin/$program" <<-EOF
			#!/bin/sh
			echo "$program cannot tell" >&2
			exit 1
		EOF
		chmod +x "$FAKE/bin/$program"

		record_head

		[ "$status" -ne 0 ]
		[ -z "$output" ]
		[[ "$stderr" == *"$program cannot tell"* ]]
		mv "$FAKE/kept" "$FAKE/bin/$program"
	done
}

@test "nothing is printed for a stack with a volume missing" {
	echo '[{"Name": "trial_content", "Size": "1MB"}]' > "$FAKE/volumes"

	record_head

	[ "$status" -ne 0 ]
	[ -z "$output" ]
	[[ "$stderr" == *"this stack has no volume trial_postgres"* ]]
}

@test "nothing is printed for a stopped seeding" {
	facts null false

	record_head

	[ "$status" -eq 1 ]
	[ -z "$output" ]
	[[ "$stderr" == *"the seeding of this stack was stopped"* ]]
}

@test "nothing is printed for a stopped change" {
	facts '"2026-12-27T10:00:00Z"' true

	record_head

	[ "$status" -eq 1 ]
	[ -z "$output" ]
	[[ "$stderr" == *"a change of this stack's mail was stopped"* ]]
}

@test "a record without a title is refused" {
	run env PATH="$FAKE/bin" "$BATS_TEST_DIRNAME/record-head.sh"

	[ "$status" -ne 0 ]
	[[ "$output" == *"give the record a title"* ]]
}
