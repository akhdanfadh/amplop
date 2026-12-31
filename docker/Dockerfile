# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# The amplop image: the Go binary with the built web app inside, on a
# distroless base with no shell or package manager. Build it with
# `make image`; backend/README.md explains running it.
#
# scripts/build-image.sh builds it for two processor types at once: every
# stage but the last runs on the builder's own type ($BUILDPLATFORM), and
# the last runs nothing. make lint holds that, and scripts/check-versions.sh
# says why.

# Base images are pinned by version and by digest so every build of a
# commit uses the same bytes. Renovate proposes their updates
# (.github/renovate.jsonc); make lint checks that the golang image's Go is
# backend/go.mod's, and that measure/Dockerfile's is the same. To look up a
# digest by hand, e.g.:
#   docker buildx imagetools inspect golang:1.27.4-trixie --format '{{.Manifest.Digest}}'

# Web app: install dependencies before copying the sources, so a source
# change reuses the installed packages. The image only starts pnpm, so its
# version may be any: in web/, pnpm switches to the pnpm web/package.json's
# devEngines pins, once it matches web/pnpm-lock.yaml's first document and
# npm's registry signature, and installs the Node the lockfile pins,
# checked against its hash, as it does on a developer's machine. The
# switched pnpm stays in this stage's layers, so the build step below runs
# it without a download.
FROM --platform=$BUILDPLATFORM ghcr.io/pnpm/pnpm:12.23.0@sha256:349c846c6c9dab76b2f6fbf4b2df14d5a8c9b2a0fce92fc7e5c2eec3f437e801 AS web
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
COPY web/patches/ ./patches/
# Cache ids are shared by every build of one builder, e.g. those of
# `make image` on a machine; amplop's own id keeps its package store apart
# from other projects'.
#
# By default, pnpm installs Node in a folder of that store, and node_modules
# only links to it. The build step below does not mount the store, so
# global-virtual-store-dir puts that folder in this stage's layers instead
# (https://pnpm.io/docker#minimizing-docker-image-size-and-build-time).
RUN --mount=type=cache,id=amplop-pnpm,target=/var/cache/pnpm \
    pnpm install --frozen-lockfile --store-dir /var/cache/pnpm \
    --config.global-virtual-store-dir=/pnpm/links
# NOTE: A pnpm that does not switch may only warn and go on as itself,
# exit 0, e.g. when its pmOnFail setting is warn, which a new image could
# set. So the build stops unless the pnpm that ran is the one devEngines
# pins.
RUN pinned=$(pnpm pkg get devEngines.packageManager.version) && \
    running=$(pnpm --version) && \
    if [ "$running" != "$pinned" ]; then \
        echo "pnpm $running ran, not the $pinned web/package.json pins; pnpm's warning above says why it did not switch." >&2; \
        exit 1; \
    fi
COPY web/ ./
# The build pre-renders the shell through a preview server on localhost.
# Here localhost resolves to ::1 first, so the server listens there while
# Vite hands out a 127.0.0.1 URL, and the request is refused.
RUN NODE_OPTIONS=--dns-result-order=ipv4first pnpm build

# Go binary. Downloaded modules and compiled packages live in cache mounts
# that `make image` reuses between builds, so no separate download step is
# needed: a source change recompiles only what changed. The web build is
# copied in last, so a backend-only change reuses the cached web stage.
# scripts/build-image.sh starts with none of it, on a new builder. CGO off
# gives a static binary for distroless, and lets Go compile for the image's
# processor type on the builder's own (see the top) without a C compiler for
# the other.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS backend
WORKDIR /src/backend
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY backend/ ./
COPY --from=web /src/web/dist/client/ internal/infra/webapp/dist/
ARG TARGETOS TARGETARCH
# The release, which amplop logs. scripts/build-image.sh sets it.
ARG VERSION
RUN --mount=type=cache,id=amplop-gomod,target=/go/pkg/mod \
    --mount=type=cache,id=amplop-gobuild,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/amplop ./cmd/amplop
# The empty content folder the last stage copies: it has no shell to make one.
RUN mkdir /out/content

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source=https://github.com/akhdanfadh/amplop
COPY --from=backend /out/amplop /usr/local/bin/amplop
# The default content folder, where amplop keeps message content. NOTE:
# Docker gives a new, empty volume mounted here this folder's owner and
# mode, without which the volume would be root's and amplop could not write
# to it. Docker's docs promise only that the files in the folder are
# copied (https://docs.docker.com/engine/storage/volumes/, "Mounting a
# volume over existing data"); `make check-app` starts amplop on a new
# volume, so it fails if that changes.
COPY --from=backend --chown=65532:65532 --chmod=700 /out/content /var/lib/amplop/content
# Release mode stops Gin printing its routes at startup. Inside a container,
# 127.0.0.1 is unreachable from other containers, e.g. the proxy. On
# 0.0.0.0, containers on the same network reach it, and the host's network
# only if the port is published.
ENV GIN_MODE=release \
    AMPLOP_HTTP_ADDR=0.0.0.0:8080
EXPOSE 8080
# The uid of distroless's nonroot user, as a number so a runtime can check it
# is not root.
USER 65532:65532
# Healthy means the copy serves: check-ready fails while it still starts,
# which includes updating its database. A failed check does not count in the
# start period, so a long update never makes the container unhealthy, nor does
# a start that hangs: what must not wait for one sets a limit of its own, as
# docker/upgrade.sh does. One day is a margin, not a measurement
# (https://github.com/akhdanfadh/amplop/issues/18, section 6, sets it from
# measured times). Once a check has passed, checks run at the interval, also
# inside the start period, so the long one costs nothing once the copy serves.
# Exec form: there is no shell. amplop check-ready gives up after 3 seconds,
# inside this 5-second timeout.
HEALTHCHECK --interval=30s --timeout=5s --start-period=24h --start-interval=2s --retries=3 \
    CMD ["/usr/local/bin/amplop", "check-ready"]
ENTRYPOINT ["/usr/local/bin/amplop"]
CMD ["start"]
