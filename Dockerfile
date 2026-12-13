# Node builds the admin page (frontend/), and its official build is copied into
# the image below for the MCP servers' npx.
FROM node:24.22.3-trixie-slim AS node

FROM node AS page

WORKDIR /frontend

COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
COPY third_party ./third_party
RUN go mod download

COPY . .
# the page, embedded in the binary (frontend/embed.go)
COPY --from=page /frontend/dist ./frontend/dist

# The version is the commit built, its hash's first 12 characters, read
# from the repository's HEAD and refs (all of .git that is sent,
# .dockerignore) with no git here. VERSION, when given, is used instead;
# with neither, the binary keeps main's own, "local".
ARG VERSION
# grpcnotrace: no gRPC tracing in the binary.
RUN v="$VERSION"; \
    if [ -z "$v" ] && [ -f .git/HEAD ]; then \
      head=$(cat .git/HEAD); \
      case "$head" in \
        "ref: "*) ref="${head#ref: }"; \
          head=$(cat ".git/$ref" 2>/dev/null || awk -v r="$ref" '$2 == r { print $1 }' .git/packed-refs 2>/dev/null) ;; \
      esac; \
      v=$(printf '%.12s' "$head"); \
    fi; \
    CGO_ENABLED=0 go build -tags grpcnotrace -trimpath -buildvcs=false \
      -ldflags "-s -w${v:+ -X main.version=$v}" -o /out/magpie ./cmd/magpie

# The runtimes the MCP servers start with: npx (most of them, chrome-devtools
# among them: "npx not found", Passings_z on X), node and npm (magpie
# installs an npx server's package and runs it with node, mcp_npx.go), and
# uvx. Node is the official build, taken from the image of the same Debian
# release as the one below; uv's static binaries download the Python a uvx
# server needs into the volume the first time.
FROM ghcr.io/astral-sh/uv:0.13.7 AS uv

# Debian, not distroless: the subscription CLIs magpie downloads itself
# (`magpie install claude-code|cursor`) are glibc binaries that need a full
# system's loader and libraries; on distroless Cursor's cursor-agent failed
# with "cannot execute: required file not found". curl stays for the CLIs
# that install with their vendor's `curl … | bash` (Devin, Grok Build).
# Debian has the glibc, libgcc and libstdc++ the plugins' Bun needs too,
# and bash for a NAS panel's terminal. Debian 13, not 12: an npm package's
# own binary built on a newer system needs glibc 2.38 or later, and Debian
# 12's 2.36 crashed an MCP server's Rust binary at once (Passings_z on X,
# "GLIBC_2.38 not found"); 13 has 2.41.
FROM debian:13-slim

# magpie runs as an ordinary user, magpie (1000:1000), at home in
# /home/magpie as on any Linux system.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 magpie \
    && useradd --uid 1000 --gid magpie --create-home --home-dir /home/magpie --shell /bin/bash magpie

# --link: each of these layers is made on its own, not on top of the
# apt-get layer above, so a build that runs apt-get again (a cold build
# cache) leaves them as they were. With docker.yml's fixed
# SOURCE_DATE_EPOCH and rewrite-timestamp, a layer whose files are the same
# is the same blob, and an image update downloads only the layer that
# changed: /magpie's, not 60MB of node and uv again (chen on Discord).
COPY --link --from=node /usr/local/bin/node /usr/local/bin/node
COPY --link --from=node /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/npm
COPY --link --from=uv /uv /uvx /usr/local/bin/
# python and python3 are uv's own Python, downloaded once, so a server
# started as `python3 server.py` runs too. uv takes only its own Pythons
# (UV_PYTHON_PREFERENCE below): one found on PATH would be this script,
# which asks uv again, and uvx hung looking for an interpreter.
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
    && printf '#!/bin/sh\nexec uv run --no-project --quiet python "$@"\n' > /usr/local/bin/python3 \
    && chmod 755 /usr/local/bin/python3 \
    && ln -s python3 /usr/local/bin/python

COPY --link --from=build /out/magpie /usr/local/bin/magpie

USER magpie
WORKDIR /home/magpie

# Everything magpie and the sign-ins it manages write is under the home
# folder: its settings and providers in ~/.config/magpie, the Claude,
# ChatGPT and Cursor sign-ins in ~/.config/magpie/accounts, the CLIs it
# downloads in ~/.config/magpie/runtimes, the model catalog in ~/.cache and
# uv's Pythons in ~/.local/share. The volume on /home/magpie keeps them all.
ENV NPM_CONFIG_UPDATE_NOTIFIER=false \
    UV_PYTHON_PREFERENCE=only-managed \
    UV_PYTHON=3.14 \
    MAGPIE_ADDR=0.0.0.0:3000

VOLUME /home/magpie

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["magpie", "healthcheck"]

# the admin page (/admin/) and the gateway, on one port
EXPOSE 3000

ENTRYPOINT ["magpie"]
CMD ["serve"]
