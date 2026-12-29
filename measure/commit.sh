#!/bin/sh
# Prints the commit of the checkout this script is in, whole, with "-dirty"
# after it when a tracked file is changed: what a build puts in the seeding
# tool and on amplop's image as a label, and what the head of a record says.
# A tag never stands for the commit, so they compare. Example:
#   AMPLOP_SEED_COMMIT=$(measure/commit.sh) docker compose build seed
set -eu
folder=$(dirname "$0")
git -C "$folder" describe --always --dirty --abbrev=40 --exclude='*'
