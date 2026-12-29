#!/bin/sh
# Prints the two starts of the name under which GitHub's race job saves
# Go's files (check-backend-race in .github/workflows/checks.yml):
# - same-go ends with the version of Go
# - same-files goes on with a hash of the files the Go tests read outside
#   the module, so two runs share it only when those files are the same
# In a GitHub Actions step it also sets them as the step's outputs. Prints
# nothing when it fails. Needs git, sha256sum, and the variables
# RUNNER_OS and RUNNER_ARCH, which GitHub sets, and GO_VERSION. Runs from
# any folder. Example:
#   RUNNER_OS=Linux RUNNER_ARCH=X64 GO_VERSION=1.27.5 scripts/go-save-name.sh
set -eu

# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

# deploy/compose.yaml is read by internal/testkit/deployimage,
# deploy/README.md by internal/testkit/deployguide, google-emulator/ by
# internal/mail/provider/google/googleemulator, and the queries of
# measure/ by internal/mail/mailjobs.
# git's list holds each file's path and a hash of its content. GitHub's
# hashFiles leaves the paths out, so a renamed file could keep the hash.
# --error-unmatch stops the job when a path here has no file any more:
# without it, that path would drop out of the hash unseen.
files=$(git ls-files --stage --error-unmatch -- \
	deploy/compose.yaml deploy/README.md google-emulator 'measure/*.sql')
hash=$(printf '%s\n' "$files" | sha256sum)

same_go=go-race-$RUNNER_OS-$RUNNER_ARCH-$GO_VERSION-
# sha256sum prints the hash, then its input's name.
same_files=$same_go${hash%% *}-
printf 'same-go=%s\nsame-files=%s\n' "$same_go" "$same_files" |
	tee -a "${GITHUB_OUTPUT:-/dev/null}"
