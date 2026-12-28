#!/bin/sh
# Downloads the archive of the Enron mail, whose words the seeding tool
# puts in the mail it makes, into ~/.cache/amplop, and prints its path. It
# goes on with a download that was stopped, and downloads nothing once the
# archive is there. The seeding tool checks the archive's checksum.
# The archive is 443 MB of real people's mail: it never goes into the
# repository, an issue, or a log.
set -eu

url=https://www.cs.cmu.edu/~enron/enron_mail_20150507.tar.gz
folder=$HOME/.cache/amplop
archive=$folder/${url##*/}

if [ ! -f "$archive" ]; then
	mkdir -p "$folder"
	# Under another name until it is whole.
	curl --fail --location --continue-at - --output "$archive.part" "$url"
	mv "$archive.part" "$archive"
fi
echo "$archive"
