# syntax=docker/dockerfile:1

# OpenOutbox image: a static Go binary on distroless, running as a non-root user.
#
#   docker build -t openoutbox:dev --build-arg VERSION=$(git rev-parse --short HEAD) .
#
# The image runs `openoutbox serve` by default. Run `migrate` once before the first start (and after each upgrade):
#   docker run --rm -e OPENOUTBOX_DATABASE_URL=... openoutbox:dev migrate
# or set OPENOUTBOX_AUTO_MIGRATE=true so that serve applies pending migrations itself.

# ---- admin UI ----
# The single-page app (web/), built into internal/admin/ui/dist and embedded with -tags ui.
FROM --platform=$BUILDPLATFORM node:24.12.0-alpine@sha256:c921b97d4b74f51744057454b306b418cf693865e73b8100559189605f6955b8 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY web/ ./
RUN mkdir -p ../internal/admin/ui && npm run build

# ---- build ----
# Go version from go.mod's toolchain line.
FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /src/internal/admin/ui/dist internal/admin/ui/dist
# VERSION is logged at start (process.start) and reported as service.version in traces and metrics.
ARG VERSION=dev
# Cross-compiles for the target platform, so multi-platform builds need no emulation.
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags ui -ldflags "-s -w -X main.version=${VERSION}" -o /out/openoutbox ./cmd/openoutbox
# The data directory (OPENOUTBOX_DATA_DIR): the generated token pepper lives here when OPENOUTBOX_TOKEN_PEPPER is not
# set. Mount a volume on it to keep the pepper across container replacements.
RUN mkdir -p /out/data

# ---- run ----
# distroless static: no shell, no package manager. uid/gid 65532 (nonroot).
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG VERSION=dev
LABEL org.opencontainers.image.title="OpenOutbox" \
      org.opencontainers.image.description="Self-hosted mail sending service on Amazon SES" \
      org.opencontainers.image.source="https://github.com/kodbrew/openoutbox" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY --from=build /out/openoutbox /openoutbox
COPY --from=build --chown=65532:65532 --chmod=700 /out/data /var/lib/openoutbox
USER 65532:65532
# 8080: API (gRPC, gRPC-Web, JSON) and /healthz. 8081: admin UI. 587: SMTP, only when OPENOUTBOX_SMTP_LISTEN is set.
EXPOSE 8080 8081 587
# The binary checks its own /healthz (no curl in the image). It reads OPENOUTBOX_LISTEN, so a changed port still works.
HEALTHCHECK --interval=15s --timeout=4s --start-period=30s --retries=3 CMD ["/openoutbox", "healthcheck"]
ENTRYPOINT ["/openoutbox"]
CMD ["serve"]
