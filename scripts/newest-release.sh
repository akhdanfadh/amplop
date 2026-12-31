#!/bin/sh
# Prints the version of the newest published release, or nothing when there
# is none. gh needs GH_TOKEN, and GITHUB_REPOSITORY names the repository.
# Example:
#   GITHUB_REPOSITORY=akhdanfadh/amplop scripts/newest-release.sh
set -eu

# Assigned before it is sorted, so that a failure stops the script and does
# not read as "none".
published=$(gh release list --repo "${GITHUB_REPOSITORY:?}" --exclude-drafts --limit 1000 --json tagName --jq '.[].tagName')
sorted=$(printf '%s\n' "$published" | sort -V)
printf '%s\n' "$sorted" | tail -n 1
