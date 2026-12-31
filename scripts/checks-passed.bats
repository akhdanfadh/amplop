#!/usr/bin/env bats
# Tests that checks-passed, the one check a pull request must pass, fails
# for each job that did not pass, and that the race job alone may be
# skipped, only on a pull request that is not into main. Each test runs the
# script of the job's step, read from .github/workflows/checks.yml, with
# made-up results for the jobs it needs. Needs jq, and web's packages for
# yaml. make check-scripts runs it.

load on-failure

setup() {
	ROOT="$BATS_TEST_DIRNAME/.."
	# The Node check-versions.sh runs, as it finds it.
	NODE="$ROOT/web/node_modules/.bin/node"
	if [ ! -x "$NODE" ]; then
		NODE=$(command -v node)
	fi

	STEP="$BATS_TEST_TMPDIR/step"
	from_job 'job.steps[0].run' > "$STEP"
	PASSED=$(from_job 'JSON.stringify(Object.fromEntries(job.needs.map((name) => [name, { result: "success", outputs: {} }])))')
}

# from_job EXPRESSION prints the JavaScript EXPRESSION, in which job is
# checks-passed as the workflow holds it.
from_job() {
	(cd "$ROOT" && "$NODE" -e '
		const { parse } = require("./web/node_modules/yaml");
		const { jobs } = parse(require("fs").readFileSync(".github/workflows/checks.yml", "utf8"));
		const job = jobs["checks-passed"];
		console.log('"$1"');')
}

# results JOB=RESULT... prints the results of the needed jobs, as GitHub's
# toJSON(needs) gives them: each JOB has its RESULT, every other passed.
results() {
	local json=$PASSED change
	for change in "$@"; do
		# error: a job checks-passed no longer needs would test nothing.
		json=$(jq --arg job "${change%%=*}" --arg result "${change#*=}" '
			if has($job) then .[$job].result = $result else error("not needed: " + $job) end' <<< "$json") || return
	done
	printf '%s\n' "$json"
}

# gate BASE RESULTS runs the step for a pull request into BASE, or for a run
# outside a pull request when BASE is empty.
gate() {
	# bash -e is how GitHub runs a step that names no shell
	# (https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax,
	# "jobs.<job_id>.steps[*].shell").
	run env BASE_REF="$1" NEEDS="$2" bash -e "$STEP"
}

@test "every job passed: it passes on every run" {
	# Given
	needs=$(results)

	for base in dev feat/below main ''; do
		# When
		gate "$base" "$needs"

		# Then
		[ "$status" -eq 0 ]
	done
}

@test "a failed or cancelled job fails it, and each is named" {
	# Given
	needs=$(results lint=failure check-web-2=cancelled)

	# When
	gate dev "$needs"

	# Then
	[ "$status" -eq 1 ]
	[ "$output" = "lint: failure
check-web-2: cancelled" ]
}

@test "the race job skipped on a pull request into dev or in a stack passes" {
	# Given
	needs=$(results test-backend-race=skipped)

	for base in dev feat/below; do
		# When
		gate "$base" "$needs"

		# Then
		[ "$status" -eq 0 ]
	done
}

@test "the race job skipped on a pull request into main, or outside one, fails it" {
	# Given
	needs=$(results test-backend-race=skipped)

	for base in main ''; do
		# When
		gate "$base" "$needs"

		# Then
		[ "$status" -eq 1 ]
		[ "$output" = "test-backend-race: skipped" ]
	done
}

@test "another job skipped fails it, also beside the skipped race job" {
	# Given
	needs=$(results test-backend-race=skipped check-app=skipped)

	# When
	gate dev "$needs"

	# Then
	[ "$status" -eq 1 ]
	[ "$output" = "check-app: skipped" ]
}

@test "the race job failed or cancelled fails it, also where it may be skipped" {
	for result in failure cancelled; do
		# Given
		needs=$(results "test-backend-race=$result")

		# When
		gate dev "$needs"

		# Then
		[ "$status" -eq 1 ]
		[ "$output" = "test-backend-race: $result" ]
	done
}

@test "no results, or results that are not JSON, fail it" {
	for needs in '' '{"lint":'; do
		# When
		gate dev "$needs"

		# Then
		[ "$status" -ne 0 ]
	done
}
