#!/bin/sh
# Runs ShellCheck, in the Docker image SHELLCHECK_IMAGE names, on every
# shell file: each *.sh, *.bash and *.bats, and each file whose #! line
# names a shell or bats. A file not yet added to git counts, an ignored
# one does not. Exits 1 on a finding. Runs from any folder. Example:
#   SHELLCHECK_IMAGE=koalaman/shellcheck:v0.12.0 scripts/check-shell.sh
# make lint-shell runs it with the image scripts/compose.shellcheck.yaml
# pins.
set -eu

: "${SHELLCHECK_IMAGE:?names the ShellCheck image; make lint-shell sets it}"
# An exported CDPATH could send cd to another folder with a scripts/.
CDPATH='' cd "$(dirname "$0")/.."

# Files not yet added count: lint runs after each change, before git add.
# Without quotePath=false, git prints a name such as café.sh quoted and
# escaped, and the loop would skip it as missing.
files=$(git -c core.quotePath=false ls-files --cached --others --exclude-standard)

# Split the list at line ends only, and expand no * in a name.
IFS='
'
set -f
set --
for file in $files; do
	# git quotes a name holding a ", a \ or a control character, which no
	# file is called: stop rather than skip it.
	case $file in
	\"*)
		echo "check-shell.sh cannot read the file name $file; rename it." >&2
		exit 1
		;;
	esac

	# git still lists a file deleted but not staged.
	[ -f "$file" ] || continue

	case $file in
	*.sh | *.bash | *.bats)
		set -- "$@" "$file"
		continue
		;;
	esac

	first=
	{ IFS= read -r first; } 2>/dev/null <"$file" || true
	case $first in
	"#!"*sh* | "#!"*bats*) set -- "$@" "$file" ;;
	esac
done

# An empty list means the search above broke, not that all is well.
if [ "$#" -eq 0 ]; then
	echo "check-shell.sh found no shell files, so it checked nothing." >&2
	exit 1
fi

# The repository is mounted read-only, and ShellCheck needs no network.
# --norc keeps out a .shellcheckrc or .editorconfig a developer left in the
# repository; the container sees none of theirs elsewhere, nor their
# SHELLCHECK_OPTS. Every finding fails, style included: the commonest
# shell bug, an unquoted variable (SC2086), is only "info". The optional
# checks named are those that find bugs rather than taste; the rest are
# listed by --list-optional.
exec docker run --rm --network=none \
	--mount "type=bind,source=$PWD,target=/mnt,readonly" --workdir /mnt \
	"$SHELLCHECK_IMAGE" --norc --severity=style \
	--enable=check-extra-masked-returns,avoid-nullary-conditions,deprecate-which \
	-- "$@"
