#!/bin/sh
# Builds the amplop image from this checkout, starts it from the operator's
# files alone, in an empty folder, as a stack of its own, runs the smoke
# test (smoke-test.sh) on it, and runs the browser check in web/e2e against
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

# The files a release attaches, laid out as docker/README.md, "First run",
# says, so a file the stack mounts must be one of them. Any digest will do,
# since AMPLOP_IMAGE names the image that runs. check-stack.sh fills in the
# settings.
install=$work/install
digest=sha256:$(printf '%064d' 0)
scripts/make-release-files.sh docker/compose.yaml "$digest" "$install"
mkdir "$install/caddy"
mv "$install/Caddyfile" "$install/caddy/"
# Exported by check-stack.sh.
COMPOSE_FILE=$install/compose.yaml

docker build --tag "$image" --file docker/Dockerfile .

claim_stack

# --wait returns once every service is healthy, which amplop is once it
# serves, or running where it has no health check.
docker compose up --detach --wait --wait-timeout 300

scripts/smoke-test.sh "$url" "$project"

(
	# An exported CDPATH could send cd to another folder named web.
	CDPATH='' cd web
	CHECK_APP_URL=$url CHECK_APP_SETUP_TOKEN=$setup_token \
		pnpm exec playwright test --config e2e/playwright.config.ts
)

no_file_missing
