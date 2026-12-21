#!/bin/sh
# Builds the amplop image from this checkout, starts it with the operator's
# Compose file (deploy/compose.yaml) as a stack of its own, rebuilds the
# search index through it, and runs the browser check in web/e2e against
# it: setup, two-factor setup, and the app, failing on anything the
# browser blocks. Removes the stack and its data however it ends. Example:
#   scripts/check-app.sh
set -eu

# Its own image name and project, so neither a laptop's amplop:local nor
# its stack is touched. Stop any other stack made from deploy/compose.yaml
# first: its subnets are fixed.
image=amplop:check
project=amplop-check
# Caddy serves localhost with a certificate from its own local CA. Its
# ports leave a laptop's 80 and 443 and the dev server's 8080 alone.
url=https://localhost:8443

# Compose takes a variable from the shell over the settings file, e.g. in
# a terminal that loaded the development .env, so only the file may set
# them.
names=$(awk 'BEGIN { for (name in ENVIRON) if (name ~ /^AMPLOP_[A-Za-z0-9_]*$/) print name }')
for name in $names; do
	unset "$name"
done

work=$(mktemp -d)
settings="$work/settings.env"

# An absolute path: the cleanup below runs wherever the script stopped.
compose_file=$(pwd)/deploy/compose.yaml
stack() {
	docker compose -f "$compose_file" -p "$project" --env-file "$settings" "$@"
}

# On failure the services' own logs say what the browser could not.
finish() {
	status=$?
	# A second signal, e.g. Ctrl-C and then closing the terminal, would end
	# the cleanup early: it still deletes the secrets, then stops.
	trap 'rm -rf "$work"; exit 130' HUP INT TERM
	if [ "$status" -ne 0 ] && [ -f "$settings" ]; then
		stack logs --no-color --tail 100 >&2 || true
	fi
	if [ -f "$settings" ] && ! stack down --volumes --remove-orphans > /dev/null 2>&1; then
		echo "Could not remove the $project stack. Remove it with:" >&2
		echo "  docker compose -p $project down --volumes" >&2
	fi
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT
trap 'exit 130' HUP INT TERM

docker build --tag "$image" .

# A second run would recreate this one's containers on its volumes and
# then remove them, and a stack left behind, or only its volumes, fails
# the next run the same way: PostgreSQL keeps the old password. So neither
# may exist. Checked after the build, which takes minutes, so two runs
# started together are caught. The settings file does not exist yet, so
# the cleanup leaves the other stack alone.
filter="label=com.docker.compose.project=$project"
containers=$(docker ps --all --quiet --filter "$filter")
volumes=$(docker volume ls --quiet --filter "$filter")
if [ -n "$containers$volumes" ]; then
	echo "The $project stack is running or was left behind. Remove it with:" >&2
	echo "  docker compose -p $project down --volumes" >&2
	exit 1
fi

# Fresh secrets every run, generated as deploy/.env.example says. The
# stack lives only as long as this script.
postgres_password=$(openssl rand -hex 32)
meilisearch_key=$(openssl rand -hex 32)
s3_access_key_id=$(openssl rand -hex 32)
s3_secret_access_key=$(openssl rand -hex 32)
encryption_key=$(openssl rand -base64 32)
setup_token=$(openssl rand -base64 32)
umask 077
cat > "$settings" <<EOF
AMPLOP_IMAGE=$image
AMPLOP_DOMAIN=localhost
AMPLOP_PUBLIC_URL=$url
AMPLOP_CADDY_HTTP_PORT=8088
AMPLOP_CADDY_HTTPS_PORT=8443
AMPLOP_POSTGRES_PASSWORD=$postgres_password
AMPLOP_MEILISEARCH_KEY=$meilisearch_key
AMPLOP_S3_ACCESS_KEY_ID=$s3_access_key_id
AMPLOP_S3_SECRET_ACCESS_KEY=$s3_secret_access_key
AMPLOP_ENCRYPTION_KEYS=1:$encryption_key
AMPLOP_SETUP_TOKEN=$setup_token
EOF

# --wait returns once every service is healthy, or running where it has
# no health check, and migrate has exited.
stack up --detach --no-build --wait --wait-timeout 300

# One job through the container, with the command upgrade.sh ends with:
# the health check asks nothing of the background work, while a rebuild
# needs it to reach the database and Meilisearch. An empty rebuild takes
# seconds, but a job that cannot reach Meilisearch retries for far longer
# than CI's limit, so timeout ends it and the cleanup prints the logs; -k
# force-kills it if it does not stop. stack is a shell function, which
# timeout cannot run. Standard input is /dev/null: exec reads it, and
# timeout runs its command outside the terminal's foreground, where a
# read from the terminal stops or fails it.
timeout -k 10s 2m docker compose -f "$compose_file" -p "$project" --env-file "$settings" exec -T amplop amplop rebuild-search </dev/null

(
	# An exported CDPATH could send cd to another folder named web.
	CDPATH='' cd web
	CHECK_APP_URL=$url CHECK_APP_SETUP_TOKEN=$setup_token \
		pnpm exec playwright test --config e2e/playwright.config.ts
)
