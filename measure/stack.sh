# shellcheck shell=sh
# How the scripts that measure ask the running stack that Compose's own
# variables name (COMPOSE_FILE, COMPOSE_ENV_FILES): run.sh, rebuild.sh, and
# record-head.sh read this file. The script first sets folder, the path of
# measure/. It gets back:
# - ask FILE VALUE ..., the database's answer to a query of measure/
# - in_meilisearch COMMAND, which runs a command in Meilisearch's container
# - meilisearch PATH, Meilisearch's own answer
# - index_size, what the search index takes on the disk
# Each fails when a command in it does, also where set -e does not hold, as
# in the condition of a loop.
folder=${folder:?}

# ask FILE VALUE ... prints the database's answer to the query in FILE,
# whose parameters $1, $2, and so on are the VALUEs.
ask() {
	query=$(cat "$folder/$1") && shift && {
		printf '\\bind'
		printf " '%s'" "$@"
		printf '\n%s\n' "$query"
	} | docker compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 -At
}

# in_meilisearch COMMAND runs COMMAND in Meilisearch's container, whose image
# has a shell.
in_meilisearch() {
	docker compose exec -T meilisearch sh -c "$1" </dev/null
}

# meilisearch PATH prints what Meilisearch answers at PATH. The key goes to
# curl on standard input: other programs can read a command line.
meilisearch() {
	# shellcheck disable=SC2016 # The container's shell reads the key.
	in_meilisearch 'printf "Authorization: Bearer %s" "$MEILI_MASTER_KEY" |
		curl --fail --silent --show-error -H @- "http://127.0.0.1:7700'"$1"'"'
}

# index_size prints what the search index takes on the disk, as docker system
# df prints a volume's size. That itself would not do: the files of the index
# say 2 TiB each, whatever they take
# (MEILI_EXPERIMENTAL_REDUCE_INDEXING_MEMORY_USAGE in deploy/compose.yaml).
index_size() {
	usage=$(docker compose exec -T meilisearch du -sk /meili_data </dev/null) &&
		printf '%s' "$usage" | awk '{
			bytes = $1 * 1024
			if (bytes < 1e9) printf "%.4gMB", bytes / 1e6; else printf "%.4gGB", bytes / 1e9
		}'
}
