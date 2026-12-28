#!/bin/sh
# Prints the commit of the checkout this script is in, whole, with "-dirty"
# after it when a tracked file is changed: what a build of the seeding tool
# is told, and what the head of a record says. A tag never stands for the
# commit, so the two compare. Example:
#   export AMPLOP_SEED_COMMIT=$(measure/commit.sh)
set -eu
folder=$(dirname "$0")
git -C "$folder" describe --always --dirty --abbrev=40 --exclude='*'
