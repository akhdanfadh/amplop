# shellcheck shell=sh
# A stack of docker/compose.yaml, or of a release's copy of it, that lives
# only as long as the script that reads this file: check-app.sh,
# check-upgrade.sh, check-release-file.sh, and check-measure.sh. The script
# runs in the repository's root, and first sets project, the stack's name;
# image, amplop's, or empty for the one the Compose file names; url,
# amplop's address; COMPOSE_FILE, its Compose files; and, if not
# docker/example.env, example, the example the settings are made from. This
# file exports COMPOSE_FILE, so a script that puts them in work may set it
# later, until claim_stack. It gets back:
# - docker compose alone, which means the stack, with fresh secrets;
#   setup_token is the one the script may need
# - settings, the file they are in, and fill, to give one another value
#   before claim_stack
# - claim_stack, to call right before the first container
# - work, a folder for its own files, deleted at the end
# - no_file_missing, to call at the end by a script that runs the stack from
#   an operator's folder in work, and makes no file in work after claim_stack
# - an EXIT trap, which ends what the script still runs in the background
#   and removes the stack and work; the script sets no other
# - no AMPLOP_ variable of the shell: it exports its own after this file
project=${project:?} image=${image?} url=${url:?}
example=${example:-docker/example.env}
if [ ! -f "$example" ]; then
	echo "$example is missing: keep a release's compose.yaml and example.env in one folder." >&2
	exit 1
fi

# Compose takes a variable from the shell over the settings file, e.g. in
# a terminal that loaded the development .env, so only the file may set
# them.
names=$(awk 'BEGIN { for (name in ENVIRON) if (name ~ /^AMPLOP_[A-Za-z0-9_]*$/) print name }')
for name in $names; do
	unset "$name"
done

work=$(mktemp -d)
settings="$work/settings.env"
# Set once the stack is this script's to remove.
claimed=
# Which containers, volumes, and networks are the stack's.
ours="label=com.docker.compose.project=$project"

export COMPOSE_FILE COMPOSE_ENV_FILES="$settings" COMPOSE_PROJECT_NAME="$project"

# stack_gone passes if nothing is left of the stack, and otherwise has it in
# $containers, $volumes, and $networks. What Docker cannot say counts as left.
stack_gone() {
	containers=$(docker ps --all --quiet --filter "$ours" || echo unknown)
	volumes=$(docker volume ls --quiet --filter "$ours" || echo unknown)
	networks=$(docker network ls --quiet --filter "$ours" || echo unknown)
	[ -z "$containers$volumes$networks" ]
}

# end_background ends what the script still runs in the background, and
# waits for it: a docker compose up would go on making containers while the
# stack is removed. Compose itself must be what runs there, not a function
# that calls it: only the function would end.
end_background() {
	# A file, since in $(jobs -p) dash lists none.
	jobs -p > "$work/jobs"
	while read -r pid; do
		kill "$pid" 2> /dev/null || true
	done < "$work/jobs"
	wait
}

# remove_stack removes the stack, and passes if nothing is left of it.
remove_stack() {
	# Every profile: down leaves a container of a service in another one,
	# e.g. of a docker compose run that was killed, and then the volumes.
	# --timeout: nothing in it is worth a clean stop, and a copy with a stop
	# delay would take that long.
	docker compose -p "$project" --profile '*' down --timeout 1 --volumes --remove-orphans > /dev/null 2>&1 || true
	stack_gone
}

# say_removal WHY says WHY and how to remove by hand what stack_gone found.
say_removal() {
	echo "$1 Remove it with:" >&2
	# The containers by their label first: without the settings, which are
	# deleted by then, Compose passes over one of a docker compose run, and
	# its volumes. With no container docker rm would end in an error.
	if [ -n "$containers" ]; then
		echo "  docker rm --force \$(docker ps --all --quiet --filter $ours)" >&2
	fi
	echo "  docker compose -p $project down --volumes" >&2
}

# On failure the services' own logs say what the script could not.
finish() {
	status=$?
	# A second signal, e.g. Ctrl-C and then closing the terminal, would end
	# the cleanup early: it still deletes the secrets, then stops.
	trap 'rm -rf "$work"; exit 130' HUP INT TERM
	if [ -n "$claimed" ]; then
		if [ "$status" -ne 0 ]; then
			docker compose logs --no-color --tail 100 >&2 || true
		fi
		end_background
		# NOTE: Compose ends with 0 also when a volume or a network was still
		# in use and stays, so what is left decides. The second try removes
		# what a load that was killed still held during the first. Both read
		# the Compose files, and pass over a volume or a network that only
		# an earlier version of a file had. The third goes by the labels of
		# what exists, as Compose does without a file.
		remove_stack || remove_stack || { unset COMPOSE_FILE && remove_stack; } ||
			say_removal "Could not remove the $project stack."
	fi
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT
trap 'exit 130' HUP INT TERM

# Fresh secrets every run, generated as docker/example.env says. Only this
# user may read them. The ports leave a laptop's 80 and 443 and the dev
# server's 8080 alone, and are open to this computer alone: without an
# address, Docker opens them to everyone on its network. The rest is the
# example's own, so a setting the Compose file requires and the example
# lacks stops the stack here, and not at an operator.
postgres_password=$(openssl rand -hex 32)
meilisearch_key=$(openssl rand -hex 32)
encryption_key=$(openssl rand -base64 32)
setup_token=$(openssl rand -base64 32)
(
	umask 077
	cp "$example" "$settings"
)
# fill NAME VALUE puts VALUE on the one line of the setting NAME, which the
# example must have. In place, so the file keeps its mode.
fill() {
	filled=$(NAME=$1 VALUE=$2 awk '
		index($0, ENVIRON["NAME"] "=") == 1 { $0 = ENVIRON["NAME"] "=" ENVIRON["VALUE"]; found++ }
		{ print }
		END { exit found != 1 }' "$settings") || {
		echo "$example needs one line $1=" >&2
		exit 1
	}
	printf '%s\n' "$filled" > "$settings"
}
# Only settings the first release of the major has in its example.env: a
# release's file is checked with that example too, and a newer name would
# fail there.
fill AMPLOP_DOMAIN localhost
fill AMPLOP_PUBLIC_URL "$url"
fill AMPLOP_CADDY_HTTP_PORT 127.0.0.1:8088
fill AMPLOP_CADDY_HTTPS_PORT 127.0.0.1:8443
fill AMPLOP_POSTGRES_PASSWORD "$postgres_password"
fill AMPLOP_MEILISEARCH_KEY "$meilisearch_key"
fill AMPLOP_ENCRYPTION_KEYS "$encryption_key"
fill AMPLOP_SETUP_TOKEN "$setup_token"
if [ -n "$image" ]; then
	echo "AMPLOP_IMAGE=$image" >> "$settings"
fi

# claim_stack stops the script if the stack exists already; if not, the stack
# is the script's from then on, and removed at its end. It also lists the
# files in work, for no_file_missing.
claim_stack() {
	# A second run would recreate this one's containers on its volumes and
	# then remove them, and a stack left behind, or only its volumes, fails
	# the next run the same way: PostgreSQL keeps the old password. A network
	# left behind keeps the subnets, which another script's stack needs too.
	# So none of them may exist. Asked right before the first container, and
	# not before the builds, which take minutes: the second of two runs
	# started together then finds the first one's stack.
	if ! stack_gone; then
		say_removal "The $project stack is running or was left behind."
		exit 1
	fi
	claimed=1
	given=$(files_in_work)
}

# files_in_work prints every file and folder in work, one a line.
files_in_work() {
	files=$(cd "$work" && find .) || return
	printf '%s\n' "$files" | sort
}

# no_file_missing fails the script if work has a file or folder it did not
# have at claim_stack: the stack mounts a file that is missing from the
# operator's folder, or from beside it, where a mount of ../<file> looks.
# Docker makes a mount's missing source as an empty folder, and starts the
# container: the stack then runs here, without what the file would hold.
# https://docs.docker.com/engine/storage/bind-mounts/#syntax
no_file_missing() {
	found=$(files_in_work)
	[ "$found" = "$given" ] && return
	printf '%s\n' "The Compose file mounts a file an operator does not have. The operator's folder and the one around it should hold:" \
		"$given" "and hold:" "$found" >&2
	exit 1
}
