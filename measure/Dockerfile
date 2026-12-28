# The seeding tool's image: backend/cmd/amplop-seed, which fills a stack
# with made-up mail. measure/compose.yaml builds it, and no release
# publishes it.

# The root Dockerfile's golang image; make lint-versions holds the two equal.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src/backend
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY backend/ ./
# .git is not in the build context, so Go cannot read the commit itself.
ARG COMMIT
# The caches the root Dockerfile fills, so this build is short.
RUN --mount=type=cache,id=amplop-gomod,target=/go/pkg/mod \
    --mount=type=cache,id=amplop-gobuild,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w -X main.commit=$COMMIT" -o /out/amplop-seed ./cmd/amplop-seed

# amplop's own image, which measure/compose.yaml names. The seeding is the
# first to mount a new content volume, and Docker gives that the owner and
# mode of the folder in the image, so both programs must have the same one.
FROM amplop
COPY --from=build /out/amplop-seed /usr/local/bin/amplop-seed
ENTRYPOINT ["/usr/local/bin/amplop-seed"]
CMD []
