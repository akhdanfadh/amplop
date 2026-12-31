#!/bin/sh
# Builds the newer image check-upgrade.sh and check-release-file.sh upgrade
# to: this checkout with one more migration, so there is something to
# update whatever the checkout changes. The migration adds a table that
# nothing uses, so it does not show that an older amplop still works on
# tables a release really changed
# (https://github.com/akhdanfadh/amplop/issues/15 tracks that). Example:
#   scripts/build-newer-image.sh amplop:check-newer
set -eu

tag=$1

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' HUP INT TERM

# A copy of what the Dockerfile builds from, made by a build of its own, so
# .dockerignore holds for it too, and the Dockerfile needs no hook.
# https://docs.docker.com/build/exporters/local-tar/
docker build --quiet --output "type=local,dest=$work" --file - . <<'DOCKERFILE'
FROM scratch
COPY . /
DOCKERFILE

# A number no release reaches soon, so it stays the newest migration.
cat > "$work/backend/internal/infra/postgres/migrations/99999_check_upgrade.sql" <<'SQL'
-- +goose Up
CREATE TABLE check_upgrade (id bigint PRIMARY KEY);

-- +goose Down
DROP TABLE check_upgrade;
SQL

docker build --tag "$tag" --file docker/Dockerfile "$work"
