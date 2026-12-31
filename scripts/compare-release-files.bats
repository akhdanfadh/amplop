#!/usr/bin/env bats
# Tests scripts/compare-release-files.sh on two copies of
# docker/compose.yaml, one of them changed: what a newer file of one major
# may add, and what it may not take away. Docker Compose only reads the
# files, so no stack is started. make check-scripts runs it.

load on-failure

bats_require_minimum_version 1.5.0

setup() {
	WORK="$BATS_TEST_TMPDIR/files"
	# A folder for each, as two releases' files have: a path Compose made full
	# would differ between them.
	mkdir -p "$WORK/older" "$WORK/newer"
	cp "$BATS_TEST_DIRNAME/../docker/compose.yaml" "$WORK/older/compose.yaml"
	cp "$WORK/older/compose.yaml" "$WORK/newer/compose.yaml"
	# The settings of an operator, each required one filled in, and ports
	# that are not the file's defaults.
	cat > "$WORK/settings.env" <<-'END'
		AMPLOP_DOMAIN=localhost
		AMPLOP_PUBLIC_URL=https://localhost:8443
		AMPLOP_CADDY_HTTP_PORT=8088
		AMPLOP_CADDY_HTTPS_PORT=8443
		AMPLOP_POSTGRES_PASSWORD=password
		AMPLOP_MEILISEARCH_KEY=key
		AMPLOP_ENCRYPTION_KEYS=keys
	END
}

# change FOLDER SED_SCRIPT edits the file in FOLDER, and fails the test if
# nothing changed.
change() {
	sed "$2" "$WORK/$1/compose.yaml" > "$WORK/changed.yaml"
	# Not "! cmp": set -e, under which bats runs a test, ignores a negated
	# command.
	cmp -s "$WORK/$1/compose.yaml" "$WORK/changed.yaml" && return 1
	mv "$WORK/changed.yaml" "$WORK/$1/compose.yaml"
}

# compare compares the two files, as a script with a stack of its own does.
compare() {
	run env COMPOSE_FILE=another.yaml COMPOSE_PROJECT_NAME=another \
		"$BATS_TEST_DIRNAME/compare-release-files.sh" "$WORK/older/compose.yaml" "$WORK/newer/compose.yaml" "$WORK/settings.env"
}

# refused MISSING SED_SCRIPT changes a copy of the older file, and fails
# unless the comparison refuses it and names MISSING alone.
refused() {
	# Given
	cp "$WORK/older/compose.yaml" "$WORK/newer/compose.yaml"
	change newer "$2"

	# When
	compare

	# Then
	[ "$status" -eq 1 ]
	diff -u - <(printf '%s\n' "$output") <<-END
		$WORK/newer/compose.yaml lacks these, or has them changed. An operator's data, files, and commands rest on them:
		  $1
		Put them back as they were, or make this a major release.
	END
}

@test "the same file passes, and nothing is said" {
	# Given setup's two files

	# When
	compare

	# Then
	[ "$status" -eq 0 ]
	[ -z "$output" ]
}

@test "a newer file may add a service, a volume, a mount, a port, and a setting with a default" {
	# Given
	# shellcheck disable=SC2016 # Compose's variable, not the shell's.
	change newer 's|^services:$|&\
  extra:\
    image: extra:${AMPLOP_NEW:-1}\
    ports: ["9000:9000"]\
    volumes: ["extra:/extra"]|
s|^volumes:$|&\
  extra:|'

	# When
	compare

	# Then
	[ "$status" -eq 0 ]
}

@test "what an operator rests on, gone or changed, is refused and named" {
	# Given a service in a profile, which Compose leaves out unless asked
	change older 's|^services:$|&\
  tool:\
    image: tool\
    profiles: ["tools"]|'

	# When and Then, for each row, in refused
	refused "project amplop" 's/^name: amplop$/name: other/'
	refused 'service tool in the profiles ["tools"]' '/^  tool:$/,/profiles/d'
	refused "service meilisearch" '/^services:$/,/^networks:$/s/^  meilisearch:$/&\
    profiles: ["search"]/'
	# shellcheck disable=SC2016 # $ is sed's last line, not the shell's.
	refused "volume content defined as {}" '/^volumes:$/,$s/^  content:$/&\
    labels: {extra: "1"}/'
	# The name Compose gives the volume anyway, unless the operator named the
	# project.
	# shellcheck disable=SC2016 # $ is sed's last line, not the shell's.
	refused "volume content defined as {}" '/^volumes:$/,$s/^  content:$/&\
    name: amplop_content/'
	refused "mount in postgres at /var/lib/postgresql of postgres" 's|postgres:/var/lib/postgresql$|postgres:/var/lib/other|'
	refused "mount in amplop at /var/lib/amplop/content of content" 's|^      - content:/var/lib/amplop/content$|\
      - type: volume\
        source: content\
        target: /var/lib/amplop/content\
        volume: {subpath: amplop-content}|'
	refused "setting AMPLOP_LOST_KEY_IDS" 's/{AMPLOP_LOST_KEY_IDS:-}/{AMPLOP_LOST_KEYS:-}/'
	# shellcheck disable=SC2016 # Compose's variable, not the shell's.
	refused 'port of caddy ${AMPLOP_CADDY_HTTP_PORT:-80}:80' 's/HTTP_PORT:-80}/HTTP_PORT:-81}/'
}

@test "a newer file may write an empty definition out, and read a setting under a second name first" {
	# Given
	# shellcheck disable=SC2016 # Compose's variables, and sed's last line.
	change newer '/^volumes:$/,$s/^  content:$/  content: {}/
s/\${AMPLOP_GOOGLE_CLIENT_ID:-}/${AMPLOP_GMAIL_ID:-${AMPLOP_GOOGLE_CLIENT_ID:-}}/'
	# Both changes are there, not one alone.
	grep -q '^  content: {}$' "$WORK/newer/compose.yaml"
	grep -q 'AMPLOP_GMAIL_ID' "$WORK/newer/compose.yaml"

	# When
	compare

	# Then
	[ "$status" -eq 0 ]
}

@test "two volumes that change places are refused, though every name is there" {
	# Given
	change newer 's|caddy-data:/data|caddy-config:/data|
s|caddy-config:/config|caddy-data:/config|'

	# When
	compare

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"  mount in caddy at /config of caddy-config"* ]]
	[[ "$output" == *"  mount in caddy at /data of caddy-data"* ]]
}

@test "a newer file that requires a setting the older settings lack is refused, with what to do" {
	# Given
	# shellcheck disable=SC2016 # Compose's variable, not the shell's.
	change newer 's|^      MEILI_ENV: production$|&\
      NEW: ${AMPLOP_NEW:?set it in .env}|'

	# When
	compare

	# Then
	[ "$status" -eq 1 ]
	[[ "$output" == *"AMPLOP_NEW"* ]]
	[[ "$output" == *"$WORK/newer/compose.yaml does not work with the settings of an older release. Give a new setting a default, or make this a major release." ]]
}

@test "without jq nothing passes" {
	# Given a PATH with all the script needs but jq
	mkdir "$BATS_TEST_TMPDIR/bin"
	for tool in env docker grep; do
		path=$(command -v "$tool")
		ln -s "$path" "$BATS_TEST_TMPDIR/bin/$tool"
	done

	# When
	run -127 env PATH="$BATS_TEST_TMPDIR/bin" /bin/sh "$BATS_TEST_DIRNAME/compare-release-files.sh" \
		"$WORK/older/compose.yaml" "$WORK/newer/compose.yaml" "$WORK/settings.env"

	# Then the shell's "not found" ends it
	[[ "$output" == *"jq: "*"not found"* ]]
}
