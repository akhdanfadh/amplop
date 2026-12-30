#!/bin/sh
# Builds the amplop image from this checkout, starts it from the operator's
# files alone, in an empty folder, as a stack of its own, rebuilds the
# search index through it, and runs the browser check in web/e2e against
# it: setup, two-factor setup, and the app, failing on anything the
# browser blocks. Fails too when the stack mounts a file that is missing
# from the operator's folder, or from beside it. Removes the stack and its
# data however it ends. Example:
#   scripts/check-app.sh
set -eu

# Its own image name and project, so neither a laptop's amplop:local nor
# its stack is touched. Stop any other stack made from docker/compose.yaml
# first: its subnets are fixed.
image=amplop:check
project=amplop-check
# Caddy serves localhost with a certificate from its own local CA.
url=https://localhost:8443

# Set below, once check-stack.sh has made $work to put it in.
COMPOSE_FILE=
. scripts/check-stack.sh

# The operator's files but example.env, which check-stack.sh fills in.
install=$work/install
mkdir -p "$install/caddy"
cp docker/compose.yaml "$install/"
cp docker/caddy/Caddyfile "$install/caddy/"
# Exported by check-stack.sh.
COMPOSE_FILE=$install/compose.yaml

# installed prints every file and folder in the operator's folder, and
# beside it, where a mount of ../<file> looks.
installed() {
	files=$(cd "$work" && find .) || return
	printf '%s\n' "$files" | sort
}
given=$(installed)

docker build --tag "$image" --file docker/Dockerfile .

claim_stack

# --wait returns once every service is healthy, which amplop is once it
# serves, or running where it has no health check.
docker compose up --detach --no-build --wait --wait-timeout 300

# One job through the container, with the command upgrade.sh ends with:
# the health check asks nothing of the background work, while a rebuild
# needs it to reach the database and Meilisearch. An empty rebuild takes
# seconds, but a job that cannot reach Meilisearch retries for far longer
# than CI's limit, so timeout ends it and the cleanup prints the logs; -k
# force-kills it if it does not stop. Standard input is /dev/null: exec
# reads it, and timeout runs its command outside the terminal's
# foreground, where a read from the terminal stops or fails it.
timeout -k 10s 2m docker compose exec -T amplop amplop rebuild-search </dev/null

(
	# An exported CDPATH could send cd to another folder named web.
	CDPATH='' cd web
	CHECK_APP_URL=$url CHECK_APP_SETUP_TOKEN=$setup_token \
		pnpm exec playwright test --config e2e/playwright.config.ts
)

# Docker makes a mount's missing source as an empty folder, and starts the
# container: the stack then runs here, without what the file would hold.
# https://docs.docker.com/engine/storage/bind-mounts/#syntax
found=$(installed)
if [ "$found" != "$given" ]; then
	echo "docker/compose.yaml mounts a file an operator does not have. The operator's folder, ./install, and the one around it should hold:" >&2
	printf '%s\n' "$given" "and holds:" "$found" >&2
	exit 1
fi
