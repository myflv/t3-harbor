# syntax=docker/dockerfile:1

# ---------------------------------------------------------------------------
# 1. Frontend: build the Vue console into internal/web/dist
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web
WORKDIR /src/web
ARG PNPM_VERSION=12.16.1
RUN npm install -g pnpm@${PNPM_VERSION}
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build && test -f /src/internal/web/dist/index.html

# ---------------------------------------------------------------------------
# 2. Backend: cross-compile static binaries with the console embedded
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.21-bookworm AS build
WORKDIR /src
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web /src/internal/web/dist ./internal/web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath \
        -ldflags="-s -w -X github.com/myflv/t3-harbor/internal/hub.Version=${VERSION}" \
        -o /out/t3harbor ./cmd/t3harbor \
 && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath \
        -ldflags="-s -w -X github.com/myflv/t3-harbor/internal/agent.Version=${VERSION}" \
        -o /out/t3harbor-agent ./cmd/t3harbor-agent

# ---------------------------------------------------------------------------
# 3. Runtime base (Debian slim: glibc for an externally mounted t3 CLI,
#    ca-certificates for ACME/DNS APIs, /bin/sh for ACME custom hooks)
# ---------------------------------------------------------------------------
FROM debian:bookworm-slim AS base
RUN if [ -f /etc/apt/sources.list.d/debian.sources ]; then sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources; fi \
 && if [ -f /etc/apt/sources.list ]; then sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list; fi \
 && apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 10001 t3harbor \
 && useradd --system --uid 10001 --gid t3harbor --home-dir /data --create-home --shell /usr/sbin/nologin t3harbor \
 && chmod 0700 /data
ENV HOME=/data
WORKDIR /data
VOLUME ["/data"]

# ---------------------------------------------------------------------------
# 4a. Hub image: ghcr.io/myflv/t3-harbor
# ---------------------------------------------------------------------------
FROM base AS hub
COPY --from=build /out/t3harbor /usr/local/bin/t3harbor
USER t3harbor
EXPOSE 18443
ENTRYPOINT ["t3harbor"]
CMD ["--addr", ":18443", "--data-dir", "/data"]

# ---------------------------------------------------------------------------
# 4b. Agent image: ghcr.io/myflv/t3-harbor-agent
#     The t3 CLI is not bundled (mount your t3 distribution and pass --t3).
# ---------------------------------------------------------------------------
FROM base AS agent
COPY --from=build /out/t3harbor-agent /usr/local/bin/t3harbor-agent
USER t3harbor
ENTRYPOINT ["t3harbor-agent"]
