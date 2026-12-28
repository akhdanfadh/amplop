# syntax=docker/dockerfile:1

# The Google emulator for amplop's tests, its development and trial
# stacks, and a measurement's stack, which mounts its own seed
# (measure/emulate.config.mjs): vercel-labs' emulate (https://github.com/vercel-labs/emulate),
# a stateful fake of Google OAuth and the Gmail API. emulate publishes
# only an npm package, so this builds the image. compose.yaml runs it with
# the entrypoint below, one emulator seeded from emulate.config.mjs.
# backend/internal/mail/provider/google/googleemulator runs control.mjs
# instead, one container per Go test program, which starts an emulator
# for each test with that test's seed.

# Base images are pinned by version and by digest, as in the repository's
# Dockerfile, which says how they are updated and checked.
#
# emulate as pnpm-lock.yaml pins it, with amplop's patch applied (see
# pnpm-workspace.yaml). emulate runs no install scripts, so this needs no
# Node. The image only starts pnpm, which switches to the pnpm
# package.json's devEngines pins, as in the repository's Dockerfile.
FROM ghcr.io/pnpm/pnpm:12.23.0@sha256:349c846c6c9dab76b2f6fbf4b2df14d5a8c9b2a0fce92fc7e5c2eec3f437e801 AS install
WORKDIR /emulator
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY patches/ patches/
# No cache mount, unlike the repository's Dockerfile: the Go tests build
# with Docker's classic builder, the build API's default, which has none,
# and four packages download quickly.
RUN pnpm install --frozen-lockfile --prod
# NOTE: A pnpm that does not switch may only warn and go on as itself, as
# the repository's Dockerfile says, so the build stops unless the pnpm
# that ran is the one devEngines pins.
RUN pinned=$(pnpm pkg get devEngines.packageManager.version) && \
    running=$(pnpm --version) && \
    if [ "$running" != "$pinned" ]; then \
        echo "pnpm $running ran, not the $pinned package.json pins; pnpm's warning above says why it did not switch." >&2; \
        exit 1; \
    fi

FROM node:24.24.0-trixie-slim@sha256:fc3d17e5f2086c620cceb5410af6a7b1e44e6e3079865fbd991101784c896fe6
WORKDIR /emulator
# pnpm's links inside node_modules are relative, so they survive the copy.
COPY --from=install /emulator/node_modules/ node_modules/
COPY emulate.config.mjs control.mjs ./

USER node
EXPOSE 4000
# 0.0.0.0 so a published port reaches it. EMULATE_BASE_URL must be the
# address clients use, e.g. http://localhost:4000: it is the ID token's
# issuer and the base of the addresses the emulator hands out.
ENTRYPOINT ["node", "node_modules/emulate/dist/index.js", "start", "--service", "google", "--host", "0.0.0.0", "--port", "4000", "--config", "emulate.config.mjs"]
# Tests run control.mjs instead, which does not serve this path, so they
# turn the check off.
HEALTHCHECK --interval=2s --timeout=3s --retries=15 \
  CMD ["node", "-e", "fetch('http://127.0.0.1:4000/.well-known/openid-configuration').then((r) => process.exit(r.ok ? 0 : 1), () => process.exit(1))"]
