# syntax=docker/dockerfile:1

# PaySplit API image: a static Go binary on distroless, running as non-root.
# Build: make docker-build. Configuration comes from environment variables
# at run time (see .env.example); nothing secret is baked into the image.

# ---- build ----
# Pinned to the toolchain in go.mod (go1.27.5), by digest for reproducible builds.
FROM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath

# Dependencies first: this layer is reused until go.mod or go.sum change.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY api ./api
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags="-s -w" -o /out/paysplit-api ./cmd/api && \
    go build -ldflags="-s -w" -o /out/paysplit-admin ./cmd/paysplit-admin

# ---- runtime ----
# Distroless static: CA certificates and a nonroot user, no shell or package
# manager. With no shell there is no Docker HEALTHCHECK; the host probes
# GET /v1/healthz (liveness) and GET /v1/readyz (readiness) instead.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/paysplit-api /paysplit-api
# Operator CLI, e.g. docker run -i --entrypoint /paysplit-admin <image> create-admin ...
COPY --from=build /out/paysplit-admin /paysplit-admin
ENV APP_HOST=0.0.0.0 \
    APP_PORT=8080 \
    APP_ENVIRONMENT=production
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/paysplit-api"]
