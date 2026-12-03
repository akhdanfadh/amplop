# Development commands. Run from the repository root; `make` alone lists
# them. CONTRIBUTING.md, backend/README.md, and web/README.md explain
# what each command does and needs.

# Settings for the Docker services, Go, and Goose; copied from .env.example
# on first use. Another file runs a second copy beside yours, e.g. on other
# ports:
# make dev ENV_FILE=/tmp/trial.env
ENV_FILE ?= .env

# Committed OpenAPI document: Go writes it, web/orval.config.ts reads it.
OPENAPI := api/generated/openapi.json

# Prefix for a command that needs ENV_FILE. Each recipe line runs in its
# own shell, so the prefix goes on the same line. The shell reads the file,
# as backend/README.md does; Make would cut a value at #, e.g. p#ss
# becomes p.
WITH_ENV = set -a; . "$(abspath $(ENV_FILE))"; set +a;

# Go tools. Each is built from its own module, with its own dependency
# versions, by the Go that builds amplop, so no tool's dependencies mix
# with amplop's or another tool's. A new Go minor version may need a newer
# golangci-lint.

# Rebuilds and restarts serve or the worker when a Go file changes, as
# backend/.air.toml and backend/.air.worker.toml set.
AIR := go -C backend run github.com/air-verse/air@v1.67.4

# Goose, for the db targets, at the version backend/go.mod pins for
# amplop migrate, so one update moves both. It reads the GOOSE_* settings
# in ENV_FILE.
GOOSE = go -C backend run github.com/pressly/goose/v3/cmd/goose@$(shell go -C backend list -m -f '{{.Version}}' github.com/pressly/goose/v3)

# Go methods from SQL queries, set in backend/sqlc.yaml.
SQLC := go -C backend run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

# Go linters, set in backend/.golangci.yml.
GOLANGCI_LINT := go -C backend run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

# Which package may import which, set in backend/.go-arch-lint.yml. It
# colours its output even when no terminal reads it.
GO_ARCH_LINT := go -C backend run github.com/fe3dback/go-arch-lint@v1.19.3 --output-color=false

# Compares the API contract with the last release's, for lint-api.
OASDIFF := go -C backend run github.com/oasdiff/oasdiff@v1.41.0

# NOTE: Every pnpm command here starts inside web/, never with -C web: a
# pnpm that is Corepack's launcher picks its version from the folder it
# starts in and does not read -C, so from the root it ran another pnpm
# than web pins and rewrote web/pnpm-lock.yaml.

.DEFAULT_GOAL := help

.PHONY: help install image dev dev-backend dev-worker dev-web backend-serve \
	backend-worker backend-build web-build web-preview web-add-ui \
	services-start services-stop services-wipe db-migrate db-status db-rollback \
	db-reset db-migration \
	generate generate-sqlc generate-api generate-web \
	check check-backend check-backend-race check-web check-deploy check-versions check-api check-app \
	lint lint-backend lint-web lint-versions lint-api \
	fresh-backend fresh-web \
	test test-backend test-backend-race test-web \
	fix fix-backend fix-web

# Lists every target whose line ends in `## description`.
help: ## List commands
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "  %-20s %s\n", $$1, $$2 }' \
		$(MAKEFILE_LIST)

$(ENV_FILE):
	cp .env.example $@

install: ## Install web dependencies (Go downloads its own)
	cd web && pnpm install

# Container image, built from the Dockerfile on this machine; nothing is
# pushed. Another name keeps a second image beside this one, e.g.
# make image IMAGE=amplop:trial
IMAGE ?= amplop:local

image: ## Build the amplop container image, tagged IMAGE (amplop:local)
	docker build --tag $(IMAGE) .

# Development servers

# -j3 runs all three at once; Ctrl+C stops them all.
dev: ## Run serve and the worker (restarting on change) and Vite together
	@$(MAKE) -f $(firstword $(MAKEFILE_LIST)) --no-print-directory -j3 \
		dev-backend dev-worker dev-web

dev-backend: $(ENV_FILE) ## Run Go, restarting on change (Air)
	$(WITH_ENV) $(AIR)

# The worker answers health checks on its own address beside serve's. A
# .env from before the worker lacks AMPLOP_WORKER_HTTP_ADDR; the default
# covers it.
WORKER_ENV = AMPLOP_HTTP_ADDR="$${AMPLOP_WORKER_HTTP_ADDR:-127.0.0.1:8081}"

dev-worker: $(ENV_FILE) ## Run the worker, restarting on change (Air)
	$(WITH_ENV) $(WORKER_ENV) $(AIR) -c .air.worker.toml

dev-web: $(ENV_FILE) ## Run Vite on http://localhost:5173
	$(WITH_ENV) cd web && pnpm dev

backend-serve: $(ENV_FILE) ## Run Go once, without restarts
	$(WITH_ENV) go -C backend run ./cmd/amplop serve

backend-worker: $(ENV_FILE) ## Run the worker once, without restarts
	$(WITH_ENV) $(WORKER_ENV) go -C backend run ./cmd/amplop worker

# The binary embeds what backend/internal/webapp/dist holds when it is
# built, so replace that copy first; a file left from an older build would
# be served too.
backend-build: web-build ## Build backend/bin/amplop with the web app built in
	find backend/internal/webapp/dist -mindepth 1 ! -path backend/internal/webapp/dist/.gitkeep -delete
	cp -R web/dist/client/. backend/internal/webapp/dist/
	go -C backend build -o bin/amplop ./cmd/amplop

web-build: ## Build the browser files into web/dist
	cd web && pnpm build

web-preview: web-build ## Serve the built files on http://localhost:4173
	cd web && pnpm preview

web-add-ui: ## Add a shadcn component, e.g. NAME=dialog
	$(if $(NAME),,$(error set NAME, e.g. make web-add-ui NAME=dialog))
	cd web && pnpm exec shadcn add $(NAME)
	cd web && pnpm fix

# Local services: the Docker Compose services in compose.yaml

# --build rebuilds the Google emulator's image when google-emulator/
# changes; otherwise Docker reuses its cached layers.
services-start: $(ENV_FILE) ## Start PostgreSQL, Mailpit, Meilisearch, SeaweedFS, and the Google emulator in Docker
	$(WITH_ENV) docker compose up -d --wait --build

services-stop: $(ENV_FILE) ## Stop the Docker services, keeping their data
	$(WITH_ENV) docker compose down

services-wipe: $(ENV_FILE) ## Stop the Docker services, deleting their data
	$(WITH_ENV) docker compose down -v

# Database

db-migrate: $(ENV_FILE) ## Apply pending migrations
	$(WITH_ENV) go -C backend run ./cmd/amplop migrate

db-status: $(ENV_FILE) ## List applied and pending migrations
	$(WITH_ENV) $(GOOSE) status

db-rollback: $(ENV_FILE) ## Undo the last applied migration
	$(WITH_ENV) $(GOOSE) down

db-reset: $(ENV_FILE) ## Undo amplop's migrations (not dbos), then apply all again
	$(WITH_ENV) $(GOOSE) reset
	$(WITH_ENV) go -C backend run ./cmd/amplop migrate

db-migration: $(ENV_FILE) ## Add the next migration file, e.g. NAME=add_x
	$(if $(NAME),,$(error set NAME, e.g. make db-migration NAME=add_x))
	$(WITH_ENV) $(GOOSE) create -s $(NAME) sql

# Generated code, in dependency order: SQL queries -> Go methods, Go
# operations -> OpenAPI document -> web client.

generate: generate-sqlc generate-api generate-web ## Regenerate all generated code

generate-sqlc: ## Go methods from SQL queries
	$(SQLC) generate

generate-api: ## OpenAPI document from Go
	go -C backend run ./cmd/amplop export ../$(OPENAPI)

generate-web: ## Web client from the OpenAPI document, and cn's tables from the theme
	cd web && pnpm generate

# Checks. Go tests need Docker running.

# Fails if regenerating code would change it, e.g. after editing a query
# without `make generate`; never edits files.
FRESH := scripts/check-fresh.sh

# The web tests take about a minute. A browser test that hangs Chromium's
# page never fails on its own, since its timer runs on that page, so the
# run is stopped here instead; -k force-kills the test runner if it does
# not stop.
#
# DEBUG=vite:deps logs what Vite's dependency optimizer does, one line
# with a warm cache and about ten with a cold one, as on GitHub, so the
# next time a test file fails to load the log shows whether Vite changed
# its dependencies mid-run. Remove it once that failure's cause is found
# and fixed.
WEB_TESTS := cd web && DEBUG=vite:deps timeout -k 10s 5m pnpm test

# Fresh generated code, then lint, then the tests: stale code makes lint,
# vet, and the type check fail with confusing errors, and a broken rule
# fails in seconds. lint, check-backend-race, check-web, and check-app are
# also the names of the jobs in .github/workflows/checks.yml; rename both
# together.
check: fresh-backend fresh-web lint check-backend check-web check-deploy check-versions check-api ## Everything a commit must pass

lint: lint-versions lint-api lint-backend lint-web ## Linters alone, in seconds

lint-backend: ## Go linters and import rules
	$(GOLANGCI_LINT) run ./...
	$(GO_ARCH_LINT) check

fresh-backend:
	$(FRESH) backend/internal/repository/postgres/sqlc $(MAKE) generate-sqlc
	$(FRESH) $(OPENAPI) $(MAKE) generate-api

# What check-backend and check-backend-race run before the tests.
define GO_CHECKS
gofmt -d backend
go -C backend vet ./...
go -C backend mod tidy -diff
endef

check-backend: fresh-backend ## Generated code, format, vet, dependencies, and tests
	$(GO_CHECKS)
	go -C backend test ./...

# Not in check: the race detector made the tests 2.4 to 2.6 times slower
# (176 s against 417 to 461 s on an Apple M1 Max, 10 cores, November 2026).
# -timeout stops one package's tests, counted from that package's start.
# On GitHub's runner, with nothing saved, the slowest package took 349 s
# and the whole job ended at 11 minutes (December 2026), so every package
# had started by then. 15 minutes gives the slowest package 2.5 times its
# time, and Go's own stop, which names the test and prints every
# goroutine, still comes before the job's timeout-minutes in
# .github/workflows/checks.yml.
check-backend-race: fresh-backend ## check-backend with the Go tests under the race detector
	$(GO_CHECKS)
	go -C backend test -race -timeout=15m ./...

lint-web: ## Web lint rules and types, without formatting
	cd web && pnpm lint

# Needs web's packages installed, as lint-web does: it reads them with
# web's Node and checks the Vitest the installed vite-plus bundles. Needs
# Docker's CLI too: docker compose config reads the Compose files.
lint-versions: ## Versions that must move together, e.g. pnpm in the Dockerfiles and package.json
	scripts/check-versions.sh

# Needs the release tags, which a shallow clone lacks, and, once a release
# exists, Node: web's or the one on PATH.
lint-api: ## The API's changes since the last release that may break a client
	OASDIFF='$(OASDIFF)' scripts/check-api.sh

# web-build also regenerates the route tree.
fresh-web:
	$(FRESH) web/src/api/generated $(MAKE) generate-web
	$(FRESH) web/src/lib/generated/cn-tables.ts $(MAKE) generate-web
	$(FRESH) web/src/routeTree.gen.ts $(MAKE) web-build

# `pnpm check` is lint-web and this format check together.
check-web: fresh-web ## Generated code, build, format, and tests
	cd web && pnpm exec vp fmt --check
	$(WEB_TESTS)

# The shell tests' runner. npx fetches bats on a machine's first run, and
# may ask the registry again even once it is cached. The version is pinned
# here, the one place that names it; npm never lets a published version be
# published again.
BATS := npx --yes bats@1.13.0

# A fake docker stands in for Docker, so it runs without Docker.
check-deploy: ## The upgrade script's order and rollbacks
	$(BATS) deploy/upgrade.bats

# Each rule of lint-versions on a copy of the files it reads, with one
# value changed; needs what lint-versions needs.
check-versions: ## The version check's rules, each on a changed copy
	$(BATS) scripts/check-versions.bats

# Each rule of lint-api in a throwaway repository with tags; needs Go,
# git, and Node.
check-api: ## The API check's rules, each on a changed contract
	OASDIFF='$(OASDIFF)' $(BATS) scripts/check-api.bats

# Not in check: it builds the image and starts the whole stack, minutes
# with nothing saved, and needs Playwright's Chromium. It runs
# check-deploy, the other check of the deploy files, check-versions, and
# check-api first, so GitHub's check-app job, which has Docker, Go, and
# web's packages, covers them too.
check-app: check-deploy check-versions check-api ## The built image in Chromium: setup, then every page that needs no mail
	scripts/check-app.sh

test: test-backend test-web ## Run all tests

test-backend: ## Go tests
	go -C backend test ./...

# The race detector slows the tests several times over, so check leaves it
# out. -timeout bounds each package's test binary. Under the detector, on
# an Apple-silicon Mac, the slowest package, repository/postgres, took
# 296 seconds and the whole run 5 minutes 8 seconds: 15 minutes, about
# three times the slowest package, ends only a hang, where Go's default of
# 10 minutes leaves less than twice.
test-backend-race: ## Go tests under the race detector
	go -C backend test -race -timeout=15m ./...

test-web: ## Web unit and browser tests (browser tests need Playwright's Chromium)
	$(WEB_TESTS)

fix: fix-backend fix-web ## Fix formatting and what lint can fix

# A finding lint cannot fix is listed and does not stop the formatting
# and the web's fixes.
fix-backend: ## Format Go files and fix what lint can fix
	$(GOLANGCI_LINT) run --fix --issues-exit-code=0 ./...
	gofmt -w backend

fix-web: ## Format and fix lint in web
	cd web && pnpm fix
