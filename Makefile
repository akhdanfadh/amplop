# Development commands. Run from the repository root; `make` alone lists
# them. CONTRIBUTING.md, backend/README.md, and web/README.md explain
# what each command does and needs.

# Settings for the Docker services, Go, and Goose. .env is copied from
# .env.example on first use. Another file, which must exist, runs a second
# copy beside yours, e.g. on other ports:
# make dev ENV_FILE=/tmp/trial.env
ENV_FILE ?= .env

# Committed OpenAPI document: Go writes it, web/orval.config.ts reads it.
OPENAPI := api/generated/openapi.json

# Prefix for a command that needs ENV_FILE. Each recipe line runs in its
# own shell, so the prefix goes on the same line. The shell reads the file,
# as backend/README.md does; Make would cut a value at #, e.g. p#ss
# becomes p.
# Message content goes to a folder of its own for each checkout and Compose
# project, as the project's volumes hold the database that names it: two
# stacks on one folder would delete each other's files. Set after the file
# is read, so a project name anywhere in it counts. Checkouts that share
# the default stack share its database and not the folder; each fetches
# again the content it lacks.
WITH_ENV = set -a; . "$(abspath $(ENV_FILE))"; \
	: "$${AMPLOP_CONTENT_FOLDER:=$(CURDIR)/.content/$${COMPOSE_PROJECT_NAME:-default}}"; set +a;

# Go tools. Each is built from its own module, with its own dependency
# versions, by the Go that builds amplop, so no tool's dependencies mix
# with amplop's or another tool's. A new Go minor version may need a newer
# golangci-lint. Each version is a _VERSION variable under a
# `# renovate:` line, which tells Renovate where to look the tool up
# (.github/renovate.jsonc).

# Rebuilds and restarts amplop start when a Go file changes, as
# backend/.air.toml sets.
# renovate: datasource=go depName=github.com/air-verse/air
AIR_VERSION := v1.67.4
AIR := go -C backend run github.com/air-verse/air@$(AIR_VERSION)

# Goose, for the db targets, at the version backend/go.mod pins for
# amplop migrate, so one update moves both. It reads the GOOSE_* settings
# in ENV_FILE. Its driver, pgx, takes the password from PGPASSWORD, set
# for Goose alone so amplop never reads it; an empty
# AMPLOP_DATABASE_PASSWORD keeps the shell's own.
GOOSE = PGPASSWORD="$${AMPLOP_DATABASE_PASSWORD:-$$PGPASSWORD}" go -C backend run github.com/pressly/goose/v3/cmd/goose@$(shell go -C backend list -m -f '{{.Version}}' github.com/pressly/goose/v3)

# Go methods from SQL queries, set in backend/sqlc.yaml.
# renovate: datasource=go depName=github.com/sqlc-dev/sqlc
SQLC_VERSION := v1.31.1
SQLC := go -C backend run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)

# Go linters, set in backend/.golangci.yml.
# renovate: datasource=go depName=github.com/golangci/golangci-lint/v2
GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT := go -C backend run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# Which package may import which, set in backend/.go-arch-lint.yml. It
# colours its output even when no terminal reads it.
# renovate: datasource=go depName=github.com/fe3dback/go-arch-lint
GO_ARCH_LINT_VERSION := v1.19.3
GO_ARCH_LINT := go -C backend run github.com/fe3dback/go-arch-lint@$(GO_ARCH_LINT_VERSION) --output-color=false

# Compares the API contract with the last release's, for lint-api.
# renovate: datasource=go depName=github.com/oasdiff/oasdiff
OASDIFF_VERSION := v1.41.0
OASDIFF := go -C backend run github.com/oasdiff/oasdiff@$(OASDIFF_VERSION)

# The workflows' mistakes, for lint-workflows: syntax, expressions,
# action inputs, and security holes, e.g. a template injection (rules
# ported from zizmor's audits). It reads no network. Its shellcheck and
# pyflakes passes are off: they run only where those are installed, so
# lint would differ by machine, and the workflows' run lines only call
# make or fail the job.
# renovate: datasource=go depName=github.com/jdx/jactionlint/v2
JACTIONLINT_VERSION := v2.7.0
JACTIONLINT := go -C backend run github.com/jdx/jactionlint/v2/cmd/jactionlint@$(JACTIONLINT_VERSION) --shellcheck= --pyflakes=

# Known vulnerabilities in the Go code amplop calls, for audit-backend.
# renovate: datasource=go depName=golang.org/x/vuln
GOVULNCHECK_VERSION := v1.10.0
GOVULNCHECK := go -C backend run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# The shell tests' runner. npx fetches bats on a machine's first run, and
# may ask the registry again even once it is cached. The version is pinned
# here, the one place that names it; npm never lets a published version be
# published again.
# renovate: datasource=npm depName=bats
BATS_VERSION := 1.13.0
BATS := npx --yes bats@$(BATS_VERSION)

# NOTE: Every pnpm command here starts inside its project's folder, e.g.
# cd web, never with -C web: a pnpm that is Corepack's launcher picks its
# version from the folder it starts in and does not read -C, so from the
# root it ran another pnpm than web pins and rewrote web/pnpm-lock.yaml.

# A CDPATH exported by the terminal could send a recipe's cd web to
# another folder named web, whose commands would then run instead.
unexport CDPATH

.DEFAULT_GOAL := help

##@ Setup

.PHONY: help install

# Lists every target whose line ends in `## description`, under the
# `##@` heading above it.
help: ## List commands
	@awk -F ':.*## ' '/^##@ / { printf "%s%s\n", (n++ ? "\n" : ""), substr($$0, 5) } \
		/^[a-z-]+:.*## / { printf "  %-20s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# Only .env is made. .env.example names no project, so a copy under a
# mistyped or deleted file's name would have the command act on the default
# stack, e.g. delete its data.
$(ENV_FILE):
	$(if $(filter .env,$@),,$(error $@ does not exist. Check its name, or copy .env.example to it and give it ports and a COMPOSE_PROJECT_NAME of its own))
	cp .env.example $@

install: ## Install web dependencies (Go downloads its own)
	cd web && pnpm install

##@ Run

.PHONY: dev dev-backend dev-web backend-start

# -j2 runs both at once; Ctrl+C stops them both.
dev: ## Run Go (restarting on change) and Vite together
	@$(MAKE) -f $(firstword $(MAKEFILE_LIST)) --no-print-directory -j2 \
		dev-backend dev-web

dev-backend: $(ENV_FILE) ## Run Go, restarting on change (Air)
	$(WITH_ENV) $(AIR)

dev-web: $(ENV_FILE) ## Run Vite on http://localhost:5173
	$(WITH_ENV) cd web && pnpm dev

backend-start: $(ENV_FILE) ## Run Go once, without restarts
	$(WITH_ENV) go -C backend run ./cmd/amplop start

##@ Build

.PHONY: image push-image backend-build web-build web-preview

# Container image, built from docker/Dockerfile on this machine; nothing is
# pushed. Another name keeps a second image beside this one, e.g.
# make image IMAGE=amplop:trial
IMAGE ?= amplop:local

image: ## Build the amplop container image, tagged IMAGE (amplop:local)
	docker build --tag $(IMAGE) --file docker/Dockerfile .

# The image for amd64 and arm64, pushed to NAME with no tag, and its digest
# printed alone, e.g.
# make push-image NAME=ghcr.io/akhdanfadh/amplop VERSION=v0.2.0
# The shell gets both as variables, so no character in them is code to it.
# Make itself expands a $ in a value on its command line, not in one from the
# environment, so a workflow sets them in env.
push-image: ## Build the image for amd64 and arm64, and push it to NAME with no tag, holding VERSION
	@scripts/build-image.sh "$$NAME" "$$VERSION"

# The binary embeds what backend/internal/infra/webapp/dist holds when it
# is built, so replace that copy first; a file left from an older build
# would be served too.
backend-build: web-build ## Build backend/bin/amplop with the web app built in
	find backend/internal/infra/webapp/dist -mindepth 1 ! -path backend/internal/infra/webapp/dist/.gitkeep -delete
	cp -R web/dist/client/. backend/internal/infra/webapp/dist/
	go -C backend build -o bin/amplop ./cmd/amplop

web-build: ## Build the browser files into web/dist
	cd web && pnpm build

web-preview: web-build ## Serve the built files on http://localhost:4173
	cd web && pnpm preview

##@ Local services

.PHONY: services-start services-stop services-wipe services-wipe-search seed

# The Docker Compose services in docker/compose.dev.yaml.
# --env-file makes ENV_FILE the only settings file Compose reads, so the
# services and Go get the same settings. Without it, Compose takes what
# ENV_FILE lacks from docker/.env, that of an amplop run from this
# checkout: with its project name, services-wipe could delete that
# amplop's volumes.
COMPOSE_DEV := docker compose --env-file "$(abspath $(ENV_FILE))" -f docker/compose.dev.yaml

# --build rebuilds the Google emulator's image when google-emulator/
# changes; otherwise Docker reuses its cached layers.
services-start: $(ENV_FILE) ## Start PostgreSQL, Mailpit, Meilisearch, and the Google emulator in Docker
	$(WITH_ENV) $(COMPOSE_DEV) up -d --wait --build

services-stop: $(ENV_FILE) ## Stop the Docker services, keeping their data
	$(WITH_ENV) $(COMPOSE_DEV) down

services-wipe: $(ENV_FILE) ## Stop the Docker services, deleting their data
	$(WITH_ENV) $(COMPOSE_DEV) down -v

# For when meilisearch does not start: an older Meilisearch refuses data a
# newer one wrote, e.g. after switching to a commit whose
# docker/compose.dev.yaml names an older version, and a conversion to a
# newer one can fail. The index is a copy: CONTRIBUTING.md, "Local
# services", says how it is rebuilt.
# DESIGN: Not docker compose down -v meilisearch: its reference page does
# not say what it keeps, and before Compose 5.7.2 it could also delete the
# volumes of services the named one depends on, of which meilisearch has
# none today (https://github.com/docker/compose/issues/14448).
services-wipe-search: $(ENV_FILE) ## Delete only the search index, e.g. when Meilisearch refuses its data
	$(WITH_ENV) $(COMPOSE_DEV) rm --stop --force meilisearch
	$(WITH_ENV) docker volume rm "$$($(COMPOSE_DEV) config --format json | jq -r .volumes.meilisearch.name)"

# What the seeding tool does. measure/README.md lists its commands.
SEED ?= fill --size laptop

seed: $(ENV_FILE) ## Fill an empty development stack with made-up mail, to measure on, e.g. SEED="fill --size laptop"
	$(WITH_ENV) AMPLOP_SEED_ARCHIVE=$$(measure/fetch-enron.sh) && export AMPLOP_SEED_ARCHIVE && \
		commit=$$(measure/commit.sh) && \
		go -C backend run -ldflags "-X main.commit=$$commit" ./cmd/amplop-seed $(SEED)

##@ Database

.PHONY: db-migrate db-status db-rollback db-reset db-migration

db-migrate: $(ENV_FILE) ## Apply pending migrations
	$(WITH_ENV) go -C backend run ./cmd/amplop migrate

db-status: $(ENV_FILE) ## List applied and pending migrations
	$(WITH_ENV) $(GOOSE) status

db-rollback: $(ENV_FILE) ## Undo the last applied migration
	$(WITH_ENV) $(GOOSE) down

db-reset: $(ENV_FILE) ## Empty the database, then apply every migration
	$(WITH_ENV) $(GOOSE) -dir internal/infra/postgres/reset -no-versioning up
	$(WITH_ENV) go -C backend run ./cmd/amplop migrate

db-migration: $(ENV_FILE) ## Add the next migration file, e.g. NAME=add_x
	$(if $(NAME),,$(error set NAME, e.g. make db-migration NAME=add_x))
	$(WITH_ENV) $(GOOSE) create -s $(NAME) sql

##@ Generated code

.PHONY: generate generate-sqlc generate-api generate-web web-add-ui

# In dependency order: SQL queries -> Go methods, Go operations ->
# OpenAPI document -> web client.

generate: generate-sqlc generate-api generate-web ## Regenerate all generated code

generate-sqlc: ## Go methods from SQL queries
	$(SQLC) generate

generate-api: ## OpenAPI document from Go
	go -C backend run ./cmd/amplop export-openapi ../$(OPENAPI)

generate-web: ## Web client from the OpenAPI document, and cn's tables from the theme
	cd web && pnpm generate

web-add-ui: ## Add a shadcn component, e.g. NAME=dialog
	$(if $(NAME),,$(error set NAME, e.g. make web-add-ui NAME=dialog))
	cd web && pnpm exec shadcn add $(NAME)
	cd web && pnpm fix

##@ Lint

.PHONY: lint lint-backend lint-web lint-scripts lint-shell lint-versions lint-pnpm-policy lint-api lint-workflows

lint: lint-scripts lint-shell lint-versions lint-pnpm-policy lint-api lint-workflows lint-backend lint-web ## Linters alone, in seconds

lint-backend: ## Go linters, import rules, and the rules for SQL
	$(GOLANGCI_LINT) run ./...
	$(GO_ARCH_LINT) check
	go -C backend run ./internal/infra/postgres/querylint

lint-web: ## Web lint rules and types, without formatting
	cd web && pnpm lint

# A file that starts with #! runs as a program, and a lost executable bit
# fails only when the file is run, which for the weekly fuzz is long
# after the merge. The mode is read from git's index, which is what a
# clone gets, not from the disk. Each first line is read by the shell's
# own read: a head per file is 30 times slower.
lint-scripts: ## Every file that starts with #! is executable
	@git rev-parse --git-dir >/dev/null && \
	git ls-files -z --format='%(objectmode) %(path)' | xargs -0 sh -c ' \
		failed=0; for entry; do \
			[ "$${entry%% *}" = 100644 ] || continue; \
			file=$${entry#* }; first=; \
			{ IFS= read -r first; } 2>/dev/null <"$$file"; \
			case $$first in "#!"*) ;; *) continue ;; esac; \
			echo "$$file starts with #! but is not executable in git'"'"'s index: run chmod +x '"'"'$$file'"'"' && git add '"'"'$$file'"'"'" >&2; \
			failed=1; \
		done; exit $$failed' sh

# ShellCheck runs from its own image, not as a Go tool: it is written in
# Haskell. The image is pinned in scripts/compose.shellcheck.yaml, where
# Renovate updates it. Docker must be running.
lint-shell: ## Shell files' mistakes, with ShellCheck
	SHELLCHECK_IMAGE=$$(docker compose -f scripts/compose.shellcheck.yaml config --images) scripts/check-shell.sh

# Needs web's packages installed, as lint-web does: it reads them with
# web's Node and checks the Vitest the installed vite-plus bundles. Needs
# Docker's CLI too: docker compose config reads the Compose files.
lint-versions: ## Versions, paths, PostgreSQL's and Meilisearch's settings, and GitHub's web jobs that must agree, e.g. Go in the Dockerfile and go.mod, no step of the image's build under emulation, what the operator's Compose file names, and the approval a release waits for
	scripts/check-versions.sh

# Needs web's packages installed, for yaml, semver, and npm-package-arg,
# and git, which lists the projects.
lint-pnpm-policy: ## pnpm's 7-day wait and trust policy in every pnpm project
	scripts/check-pnpm-policy.sh

# Needs the release tags, which a shallow clone lacks, and, once a release
# exists, Node: web's or the one on PATH.
lint-api: ## The API's changes since the last release that may break a client
	OASDIFF='$(OASDIFF)' scripts/check-api.sh

# A finding is fixed, or silenced at its line with
# "# jactionlint ignore=<rule>" and the reason beside it.
lint-workflows: ## GitHub Actions workflows: mistakes and security holes, with jactionlint
	$(JACTIONLINT)

##@ Checks

.PHONY: check check-backend check-backend-race go-save-name check-web check-scripts check-app check-upgrade check-upgrade-file check-oldest-file check-image check-measure fresh-backend fresh-web

# The Go tests need Docker running. On Linux the web's browser tests and
# check-app's browser do too.

# Fails if regenerating code would change it, e.g. after editing a query
# without `make generate`, or would change a file its paths miss; puts the
# paths back.
FRESH := scripts/check-fresh.sh

# A browser test that hangs Chromium's page never fails on its own, since
# its timer runs on that page, so the run is stopped here instead; -k
# force-kills the test runner if it does not stop. The stop loses Vitest's
# summary, which says why each test failed, so a slow run must not meet
# it. On GitHub's runner a whole run that passed took 279 to 356 s, and a
# third of it 83 to 147 s (December 2026). 13 minutes is over twice the
# slowest whole run, and still comes before the job's timeout-minutes in
# .github/workflows/checks.yml.
# WEB_SHARD=2/3 runs the second third of the test files alone, as GitHub's
# check-web jobs do; without it, every test runs.
WEB_TESTS := cd web && timeout -k 10s 13m pnpm test $(if $(WEB_SHARD),--shard=$(WEB_SHARD))

# Pulls the image the browser tests run in on Linux, about 1 GB, when it
# is missing: before the tests, so a slow line does not use up their
# time. Its recipe lines start with -, so a failed pull goes on to the
# tests, which then say what to do. browserInContainer in
# web/src/test/test-browser.ts decides where the browser runs; this
# repeats its condition, and if the two differ, the image is only pulled
# too early, too late, or for nothing.
PULL_TEST_BROWSER = $(if $(filter Linux:,$(shell uname -s):$(TEST_BROWSER)),docker compose -f scripts/compose.playwright.yaml pull --policy missing)

# Fresh generated code, then lint, then the tests: stale code makes lint,
# vet, and the type check fail with confusing errors, and a broken rule
# fails in seconds. lint, check-backend-race, check-web, check-app,
# check-upgrade, check-upgrade-file, check-oldest-file, and check-image are
# also the names of the jobs in .github/workflows/checks.yml, check-web's
# with its shard; rename both together.
check: fresh-backend fresh-web lint check-backend check-web check-scripts ## Everything a commit must pass

fresh-backend:
	@$(SQLC) diff || { echo "The generated queries are out of date. Update them with: make generate-sqlc" >&2; exit 1; }
	$(FRESH) $(OPENAPI) -- $(MAKE) generate-api

# What check-backend and check-backend-race run before the tests.
define GO_CHECKS
gofmt -d backend
go -C backend vet ./...
go -C backend mod tidy -diff
endef

check-backend: fresh-backend ## Generated code, format, vet, dependencies, and tests
	$(GO_CHECKS)
	go -C backend test ./...

# The Go tests under the race detector, for check-backend-race and
# test-backend-race. Not in check: the race detector made the tests 2.4 to
# 2.6 times slower (176 s against 417 to 461 s on an Apple M1 Max, 10
# cores, November 2026). -timeout stops one package's tests, counted from
# that package's start; Go's default of 10 minutes would leave the slowest
# package less than twice its time. On GitHub's runner, with nothing
# saved, the slowest package took 349 s and the whole job ended at 11
# minutes (December 2026), so every package had started by then. 15
# minutes gives the slowest package 2.5 times its time, and Go's own stop,
# which names the test and prints every goroutine, still comes before the
# job's timeout-minutes in .github/workflows/checks.yml.
GO_TEST_RACE := go -C backend test -race -timeout=15m ./...

# FRESH_TEST_CACHE=true expires Go's cached test results first, so every
# test runs again. .github/workflows/checks.yml sets it unless the save it
# restored was made with the same files the tests read outside the module.
check-backend-race: fresh-backend ## check-backend with the Go tests under the race detector
	$(GO_CHECKS)
	$(if $(filter true,$(FRESH_TEST_CACHE)),go -C backend clean -testcache)
	$(GO_TEST_RACE)

# The name under which GitHub's check-backend-race job saves Go's files,
# for its step in .github/workflows/checks.yml.
go-save-name:
	@scripts/go-save-name.sh

# web-build also regenerates the route tree.
fresh-web:
	$(FRESH) web/src/api/generated web/src/lib/generated/cn-tables.ts -- $(MAKE) generate-web
	$(FRESH) web/src/routeTree.gen.ts -- $(MAKE) web-build

# `pnpm check` is lint-web and this format check together.
check-web: fresh-web ## Generated code, build, format, and tests
	cd web && pnpm exec vp fmt --check
	-$(PULL_TEST_BROWSER)
	$(WEB_TESTS)

# The shell scripts' own tests: each rule of lint-versions and
# lint-pnpm-policy on a copy of the files it reads with one value changed,
# each rule of lint-api in a throwaway
# repository with tags, scripts/check-fresh.sh with a fake generator,
# scripts/check-shell.sh and scripts/check-stack.sh with a fake docker,
# scripts/fuzz-corpus.sh with a fake gh and go, scripts/go-save-name.sh
# in a throwaway repository, PULL_TEST_BROWSER's and WEB_TESTS' lines in
# this file with a fake uname, docker, and pnpm,
# make image, make push-image, and the services- targets with a fake
# docker, scripts/check-image.sh with a fake docker and curl,
# scripts/compare-release-files.sh on changed copies of docker/compose.yaml,
# what scripts/check-release-file.sh refuses before it starts a container,
# which files and images check-upgrade-file and check-oldest-file take with
# a fake docker and scripts, the release run's scripts and targets with a
# fake gh and docker, and those that read the branches in a throwaway
# repository, a missing
# ENV_FILE with a fake docker and go, the content folder WITH_ENV gives a
# stack, make seed with a fake go, measure/compose.yaml as docker compose
# reads it, measure/fetch-enron.sh with a fake curl,
# measure/record-head.sh and measure/run.sh with a fake docker, and
# measure/commit.sh in a throwaway repository. They need what
# lint-versions needs, and Go, git, Node, and jq. One file alone, e.g.
# make check-scripts BATS_FILES=scripts/check-api.bats
BATS_FILES ?= $(wildcard measure/*.bats scripts/*.bats)

check-scripts: ## The shell scripts' own tests: the version, pnpm policy, API, freshness, and shell checks, the throwaway stack, the fuzz corpus, the name of GitHub's saved Go files, the browser image's pull, the web tests' shard, the image's build, its push for two processor types and that push's check, the comparison of two releases' Compose files, what the checks of a release's file refuse and run, the release run, the local services' targets, a missing settings file, the content folder, and measure's scripts
	OASDIFF='$(OASDIFF)' $(BATS) $(BATS_FILES)

# Not in check: it builds the image and starts the whole stack, minutes
# with nothing saved, and needs Playwright's Chromium: installed on
# macOS, run in Docker on Linux. It runs check-scripts first, so GitHub's
# check-app job, which has Docker, Go, and web's packages, covers them
# too.
check-app: check-scripts ## The built image in Chromium: setup, then every page that needs no mail or maintenance
	scripts/check-app.sh

# Not in check: it builds two images and starts three stacks, minutes in
# all. The two are this checkout's until a release exists to upgrade from
# (https://github.com/akhdanfadh/amplop/issues/34 tracks passing one).
# Once they are built, one case alone is one of the last three lines.
check-upgrade: ## An older image upgraded to a newer one: in one command, database first, and several copies
	docker build --tag amplop:check-older --file docker/Dockerfile .
	scripts/build-newer-image.sh amplop:check-newer
	scripts/check-upgrade.sh amplop:check-older amplop:check-newer start
	scripts/check-upgrade.sh amplop:check-older amplop:check-newer step
	scripts/check-upgrade.sh amplop:check-older amplop:check-newer copies

# The files and images of check-upgrade-file and check-oldest-file. With no
# argument the repository's file and two images built from this checkout
# stand in. A file given without an image runs the image it names, for which
# the script takes an empty one.
FROM_FILE = $(or $(OLDER_FILE),docker/compose.yaml)
TO_FILE = $(or $(NEWER_FILE),docker/compose.yaml)
FROM_IMAGE = $(or $(OLDER_IMAGE),$(if $(OLDER_FILE),,amplop:check-older))
TO_IMAGE = $(or $(NEWER_IMAGE),$(if $(NEWER_FILE),,amplop:check-newer))

# Builds each stand-in image that is used, and nothing else.
define BUILD_STAND_INS
$(if $(filter amplop:check-older,$(FROM_IMAGE)),docker build --tag amplop:check-older --file docker/Dockerfile .)
$(if $(filter amplop:check-newer,$(TO_IMAGE)),scripts/build-newer-image.sh amplop:check-newer)
endef

# Not in check, as check-upgrade, and each starts a stack. Both take a
# release's compose.yaml, and OLDER_FILE needs that release's example.env
# and caddy/Caddyfile beside it:
#   make check-upgrade-file OLDER_FILE=older/compose.yaml NEWER_FILE=newer/compose.yaml
# OLDER_IMAGE and NEWER_IMAGE run in place of the images the files name.
# EXAMPLE_ENV names the example.env the settings are made from, if not the
# one beside OLDER_FILE: scripts/check-release-file.sh says when to give it.
check-upgrade-file: ## A release's compose.yaml replaced by a newer one, then back, with an operator's settings and override file
	$(BUILD_STAND_INS)
	EXAMPLE_ENV='$(EXAMPLE_ENV)' scripts/check-release-file.sh upgrade '$(FROM_FILE)' '$(TO_FILE)' '$(FROM_IMAGE)' '$(TO_IMAGE)'

# It takes no NEWER_FILE, so one that is set must not empty the newer image:
# the older file's own would then run on both sides.
check-oldest-file: TO_IMAGE = $(or $(NEWER_IMAGE),amplop:check-newer)
check-oldest-file: ## The newer amplop alone under the oldest compose.yaml of its major
	$(BUILD_STAND_INS)
	scripts/check-release-file.sh oldest '$(FROM_FILE)' '$(FROM_IMAGE)' '$(TO_IMAGE)'

# Not in check: it downloads and builds everything anew, minutes in all. It
# needs Go, curl, and jq.
check-image: ## The image for amd64 and arm64, pushed to a registry of the check's own and named there, and a release's files
	scripts/check-image.sh

# Not in check, and no pull request runs it: it takes minutes, and a
# measuring run is made a few times a year. The weekly run does.
check-measure: ## The files of measure/, with the smallest whole measuring run
	scripts/check-measure.sh

##@ Tests

.PHONY: test test-backend test-backend-race test-web

test: test-backend test-web ## Run all tests

test-backend: ## Go tests
	go -C backend test ./...

test-backend-race: ## Go tests under the race detector
	$(GO_TEST_RACE)

test-web: ## Web unit and browser tests (browser tests need Playwright's Chromium: installed on macOS, in Docker on Linux)
	-$(PULL_TEST_BROWSER)
	$(WEB_TESTS)

##@ Weekly checks

.PHONY: audit audit-backend audit-web fuzz-backend

# The weekly run's checks (.github/workflows/weekly.yml). Each but audit,
# which runs both of its parts on a laptop, is the name of a job there.

# Not in check, nor in the checks of a pull request: an advisory
# published overnight would turn every open pull request red with no
# cause in its diff, so the weekly run reports it once. -k runs both
# when the first fails.
audit: ## Known vulnerabilities in amplop's dependencies
	@$(MAKE) -f $(firstword $(MAKEFILE_LIST)) --no-print-directory -k audit-backend audit-web

# The app's module only, at the default level: the vulnerable functions
# amplop's code reaches. Text, since -format json always exits 0.
audit-backend: ## Known vulnerabilities in the Go code amplop calls
	$(GOVULNCHECK) -show verbose ./...

# Every dependency, any severity, in each npm project and in Renovate's
# own packages (.github/renovate), which hold the token that writes to the
# repository; each reports even when one before it fails.
# CONTRIBUTING.md, "Checks on GitHub", says what to do with an advisory
# that has no fix.
audit-web: ## Known vulnerabilities in the npm packages of web, google-emulator, site/landing, and Renovate
	@failed=0; for dir in web google-emulator site/landing .github/renovate; do \
		echo "$$dir:"; (cd $$dir && pnpm audit) || failed=1; \
	done; exit $$failed

# How long fuzz-backend runs, e.g. make fuzz-backend FUZZTIME=30s. A
# 30-second run still found new inputs at its end (about 220 on an Apple
# M1 Max, December 2026), so a short run stops while the fuzzer is still
# learning; ten minutes a week, each on the corpus earlier weeks kept,
# goes deeper for ten minutes of one runner, and leaves the weekly job,
# stopped at 30, room to build and set up.
FUZZTIME ?= 10m

# The newest corpus a weekly run on the default branch kept, if any
# (scripts/fuzz-corpus.sh), then the fuzz. Go writes a failing input to
# backend/internal/mail/messagecontent/testdata/fuzz/FuzzSanitize/, where
# go test replays it as a test once it is committed. Go's test cache then
# keys messagecontent's results by that file's modification time, so they
# are not reused after a checkout.
#
# A renamed or split FuzzSanitize would leave -fuzz nothing to fuzz, which
# go test reports as a pass in no time, so the target first checks that go
# test lists it. A corpus that takes longer than FUZZTIME to replay would
# end the fuzz before it starts, also as a pass; only this repository's
# own corpus is downloaded, which replays in seconds (1,167 inputs in
# 2.4 s), so nothing checks for that.
fuzz-backend: ## Feed generated HTML to the sanitizer for FUZZTIME
	@go -C backend test -list='^FuzzSanitize$$' ./internal/mail/messagecontent | grep -q -x -F FuzzSanitize || \
		{ echo "go test lists no FuzzSanitize in backend/internal/mail/messagecontent; name the fuzz test here and in scripts/fuzz-corpus.sh." >&2; exit 1; }
	scripts/fuzz-corpus.sh
	go -C backend test -run='^$$' -fuzz='^FuzzSanitize$$' -fuzztime=$(FUZZTIME) ./internal/mail/messagecontent

##@ Release

.PHONY: check-release-branch check-not-from-main check-release registry-login release-files release-summary publish-release

# The steps of a release run (.github/workflows/release.yml). CONTRIBUTING.md,
# "Cutting a release", says what a person does. As in push-image, the recipes
# read NAME, VERSION, DIGEST, and RELEASE_FOLDER as the shell's variables, so
# that no value is code, and the workflow sets the first three in env.
RELEASE_FOLDER ?= release
release-files release-summary publish-release: export RELEASE_FOLDER := $(RELEASE_FOLDER)

check-release-branch: ## Whether a release's branch, merged into main as HEAD, holds only what dev has, and what each release did
	@scripts/check-release-branch.sh

# Not a step of a release run: lint runs it on each pull request that is not
# into main.
check-not-from-main: ## Whether a pull request, merged as HEAD, brings nothing of main
	@scripts/check-not-from-main.sh

check-release: check-release-branch ## Whether this commit may be released, e.g. GITHUB_REPOSITORY=akhdanfadh/amplop GITHUB_SHA=<commit>
	@scripts/check-release.sh

# GitHub sets GITHUB_ACTOR for each step. The token is a run's own.
registry-login:
	@printf '%s' "$$REGISTRY_TOKEN" | docker login "$${NAME%%/*}" --username "$$GITHUB_ACTOR" --password-stdin

release-files: ## Make a release's files in RELEASE_FOLDER (release) and check them, e.g. DIGEST=sha256:<digest> VERSION=v0.2.0
	scripts/make-release-files.sh docker/compose.yaml "$$DIGEST" "$$RELEASE_FOLDER"
	scripts/check-release-files.sh "$$VERSION" "$$RELEASE_FOLDER"

# What the owner approves, on the run's page.
release-summary:
	@scripts/release-summary.sh "$$NAME" "$$DIGEST" "$$VERSION" "$$RELEASE_FOLDER" >> "$$GITHUB_STEP_SUMMARY"

publish-release:
	scripts/publish-release.sh "$$NAME" "$$DIGEST" "$$VERSION" "$$RELEASE_FOLDER"

##@ Dependency updates

.PHONY: renovate-install renovate

# Renovate's packages, as .github/renovate/pnpm-lock.yaml pins them. The
# renovate workflow runs this before its job holds the App's token. A job
# that holds a write key consumes no cache another job can write, so
# pnpm's cache and state, where it keeps the verdict of its lockfile check
# (pnpm/setup restores that verdict from GitHub's cache), start empty in a
# folder of this run's own, and pnpm checks the lockfile anew.
renovate-install: ## Install Renovate's packages, checking their lockfile anew
	@dir=$$(mktemp -d) || exit 1; \
		(cd .github/renovate && pnpm_config_cache_dir="$$dir/cache" \
			pnpm_config_state_dir="$$dir/state" pnpm install --frozen-lockfile); \
		status=$$?; rm -r "$${dir:?}"; exit $$status

# Local reads this checkout; the renovate workflow sets github instead.
RENOVATE_PLATFORM ?= local

# The report of a local run: every dependency Renovate found and each
# update it would propose.
RENOVATE_REPORT ?= $(patsubst %/,%,$(or $(TMPDIR),/tmp))/amplop-renovate-report.json

# Renovate with the settings in .github/renovate.jsonc, run from the
# repository root, since local mode reads only the current folder. Local
# mode only looks up: it prints each update it would propose and writes
# nothing but the report; LOG_LEVEL=debug shows how it decided. It finds
# files as git lists them, so a new file is seen once it is staged, and
# reads a tracked one as it is in the working tree. Without a token,
# GitHub refuses the lookups of the workflows' actions; a fine-grained
# token with read access to public repositories only lets them through:
#   GITHUB_COM_TOKEN=<that token> make renovate
# Not gh auth token: that hands Renovate every scope gh was given.
# On GitHub (GITHUB_ACTIONS is set) the workflow installs Renovate in a
# step of its own, before the token exists.
#
# Set for every run, as GitHub's run has them. A laptop's lookup can still
# differ: Renovate keeps the Docker Hub tags it read in its cache folder
# for up to 90 days.
# - Renovate's own settings come from .github/renovate/global.jsonc,
#   never from a config.js in the folder it starts in, which it would run
#   as code.
# - RE2, a native module, is not built (pnpm runs no install script), so
#   Renovate is told not to look for it; it uses Node's RegExp instead.
# - Docker Hub's pages hold 100 tags each, and Hub serves an anonymous
#   reader up to page 10, the 1,000 tags pushed last, and refuses page
#   11. On that refusal Renovate drops every tag's date
#   (https://github.com/renovatebot/renovate/issues/46925), so postgres,
#   node, and others would have none for the 7-day wait. 10 pages read
#   all an anonymous reader gets. Drop the setting once that issue is
#   fixed.
renovate: $(if $(GITHUB_ACTIONS),,renovate-install) ## The updates Renovate would propose, as a dry run; its workflow runs it for real
	RENOVATE_CONFIG_FILE=.github/renovate/global.jsonc \
		RENOVATE_PLATFORM=$(RENOVATE_PLATFORM) RENOVATE_X_IGNORE_RE2=true \
		RENOVATE_DOCKER_MAX_PAGES=10 \
		$(if $(filter local,$(RENOVATE_PLATFORM)),RENOVATE_REPORT_TYPE=file RENOVATE_REPORT_PATH='$(RENOVATE_REPORT)') \
		.github/renovate/node_modules/.bin/renovate
	$(if $(filter local,$(RENOVATE_PLATFORM)),@echo "Renovate's report: $(RENOVATE_REPORT)")

##@ Fixes

.PHONY: fix fix-backend fix-web

fix: fix-backend fix-web ## Fix formatting and what lint can fix

# A finding lint cannot fix is listed and does not stop the formatting
# and the web's fixes.
fix-backend: ## Format Go files and fix what lint can fix
	$(GOLANGCI_LINT) run --fix --issues-exit-code=0 ./...
	gofmt -w backend

fix-web: ## Format and fix lint in web
	cd web && pnpm fix
