#!/bin/sh
# Builds the amplop image from this checkout, starts it with the operator's
# Compose file (docker/compose.yaml) as a stack of its own, rebuilds the
# search index through it, and runs the browser check in web/e2e against
# it: setup, two-factor setup, and the app, failing on anything the
# browser blocks. Removes the stack and its data however it ends. Example:
#   scripts/check-app.sh
set -eu

# Its own image name and project, so neither a laptop's amplop:local nor
# its stack is touched. Stop any other stack made from docker/compose.yaml
# first: its subnets are fixed.
image=amplop:check
project=amplop-check
# Caddy serves localhost with a certificate from its own local CA.
url=https://localhost:8443

# Absolute, since the cleanup runs wherever the script stopped.
COMPOSE_FILE=$(pwd)/docker/compose.yaml
. scripts/check-stack.sh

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
