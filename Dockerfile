# syntax=docker/dockerfile:1

# OpenOutbox image: a static Go binary on distroless, running as a non-root user.
#
#   docker build -t openoutbox:dev --build-arg VERSION=$(git rev-parse --short HEAD) .
#
# The image runs `openoutbox serve` by default. Run `migrate` once before the first start (and after each upgrade):
#   docker run --rm -e OPENOUTBOX_DATABASE_URL=... openoutbox:dev migrate

# ---- build ----
# Go version from go.mod's toolchain line.
FROM --platform=$BUILDPLATFORM golang:1.26.12@sha256:5f240956f965ebed294243ca174e775f8357e25d3a7bce8923d69c0909b08f7f AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# VERSION is logged at start (process.start) and reported as service.version in traces and metrics.
ARG VERSION=dev
# Cross-compiles for the target platform, so multi-platform builds need no emulation.
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/openoutbox ./cmd/openoutbox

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
USER 65532:65532
# 8080: API (gRPC, gRPC-Web, JSON) and /healthz. 587: SMTP, only when OPENOUTBOX_SMTP_LISTEN is set.
EXPOSE 8080 587
# The binary checks its own /healthz (no curl in the image). It reads OPENOUTBOX_LISTEN, so a changed port still works.
HEALTHCHECK --interval=15s --timeout=4s --start-period=30s --retries=3 CMD ["/openoutbox", "healthcheck"]
ENTRYPOINT ["/openoutbox"]
CMD ["serve"]
