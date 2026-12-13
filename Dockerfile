# syntax=docker/dockerfile:1
# Builds the chronokey image (default target), the demo traffic generator
# (--target demo) and the docs site (--target docs). The UI is built here too, so no Node in the
# final image: one static binary on a distroless base, running as non-root.

FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
RUN go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/chronokey ./cmd/chronokey \
 && go build -trimpath -ldflags "-s -w" -o /out/chronokey-demo ./demo \
 && mkdir -p /out/data

FROM --platform=$BUILDPLATFORM node:24-alpine AS docs-build
WORKDIR /src/docs
RUN corepack enable
COPY docs/package.json docs/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY docs/ ./
RUN pnpm build

FROM caddy:2.11-alpine AS docs
COPY docs/Caddyfile /etc/caddy/Caddyfile
COPY --from=docs-build /src/docs/dist /srv

FROM gcr.io/distroless/static-debian12:nonroot AS demo
COPY --from=build /out/chronokey-demo /usr/local/bin/chronokey-demo
ENTRYPOINT ["chronokey-demo"]

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/chronokey /usr/local/bin/chronokey
COPY --from=build --chown=nonroot:nonroot /out/data /data
# Inside a container the API must listen on all interfaces; publish it on
# 127.0.0.1 only (see deploy/compose.yaml) and put a TLS proxy in front.
ENV CHRONOKEY_DATA=/data CHRONOKEY_LISTEN=0.0.0.0:7379
VOLUME /data
EXPOSE 7379
HEALTHCHECK --interval=10s --timeout=5s --start-period=30s CMD ["chronokey", "health"]
ENTRYPOINT ["chronokey"]
CMD ["serve"]
