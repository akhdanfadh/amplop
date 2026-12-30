#!/bin/sh
# Compares two compose.yaml files of one major release, and starts nothing.
# Fails unless NEWER_FILE works with SETTINGS, a settings file made for
# OLDER_FILE, and still has, as OLDER_FILE writes them, what an operator's
# data, settings, override file, and commands rest on: the project's name,
# each service with its profiles, each volume with its definition, which
# volume, and which folder of it, is mounted where, each published port with
# its default, and each setting the file reads. More of each may come.
# Example:
#   scripts/compare-release-files.sh older/compose.yaml docker/compose.yaml settings.env
#
# When a volume's definition differs, Compose offers to delete the volume's
# data and make it anew, and up --yes does so unasked. A full name written
# out, or another folder inside the volume, starts a program on other data
# with no question.
#
# Compose says nothing about a line of the settings that no file reads. A
# second name may join an old one, ${AMPLOP_NEW:-${AMPLOP_OLD:-}}, but not
# for a published port: it is compared as text, so one rewritten that way or
# in Compose's long form is refused, though it may be the same port. A
# setting is found where the file reads it with ${...}: Compose does not
# list one handed over bare (AMPLOP_NEW:), or through the environment of a
# secret or a config. Where the value then goes is not compared: a file that
# hands it to amplop under another name passes
# (https://github.com/akhdanfadh/amplop/issues/29 tracks a test of those
# names).
#
# Network names are not compared: Compose refuses to start with an override
# that names a network that is gone, before it changes anything.
#
# check-release-file.sh runs this with no AMPLOP_ variable set. Compose takes
# one over SETTINGS, which would hide a setting that SETTINGS lacks, so
# whoever runs this by hand unsets them first.
set -eu

older_file=$1
newer_file=$2
settings=$3

# compose FILE ARGUMENT... runs docker compose on FILE alone, with SETTINGS,
# and with the services in every profile, which Compose otherwise leaves out.
# The project's name is FILE's, not that of the stack the caller's shell names:
# https://docs.docker.com/compose/how-tos/project-name/
compose() {
	file=$1
	shift
	env -u COMPOSE_PROJECT_NAME \
		docker compose --env-file "$settings" --file "$file" --profile '*' "$@"
}

if ! compose "$newer_file" config --quiet; then
	echo "$newer_file does not work with the settings of an older release. Give a new setting a default, or make this a major release." >&2
	exit 1
fi

# names FILE prints what is compared of FILE, one a line, as FILE writes it:
# without interpolation, so that a port's default shows, and not what
# SETTINGS makes of it, and without normalizing, which would write out the
# full name of every volume.
names() {
	model=$(compose "$1" config --no-interpolate --no-path-resolution --no-normalize --format json)
	printf '%s' "$model" | jq --raw-output '
		"project \(.name)",
		(.services | to_entries[] | .key as $service | .value
			| "service \($service)\(if .profiles then " in the profiles \(.profiles)" else "" end)",
				(.volumes[]? | "mount in \($service) at \(.target) of \([.source, .volume.subpath // empty] | join("/"))"),
				(.ports[]? | "port of \($service) \(.)")),
		(.volumes // {} | to_entries[] | "volume \(.key) defined as \(.value // {})")'

	# https://docs.docker.com/reference/cli/docker/compose/config/
	variables=$(compose "$1" config --variables --format json)
	printf '%s' "$variables" | jq --raw-output 'keys[] | "setting \(.)"'
}

# Assigned first, so that a failure stops the script.
older_names=$(names "$older_file")
newer_names=$(names "$newer_file")
gone=$(printf '%s\n' "$older_names" | while IFS= read -r name; do
	printf '%s\n' "$newer_names" | grep -qxF -e "$name" || echo "  $name"
done)
if [ -n "$gone" ]; then
	printf '%s\n' "$newer_file lacks these, or has them changed. An operator's data, files, and commands rest on them:" "$gone" \
		"Put them back as they were, or make this a major release." >&2
	exit 1
fi
