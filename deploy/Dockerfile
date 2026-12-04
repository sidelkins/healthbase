# syntax=docker/dockerfile:1
# Build from the repository root: docker build -f deploy/Dockerfile .

ARG GO_VERSION=1.27

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/healthbased ./cmd/healthbased

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/healthbased /healthbased
ENV HEALTHBASE_LISTEN=:8080 \
    HEALTHBASE_DB_PATH=/data/healthbase.db
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/healthbased", "healthcheck"]
ENTRYPOINT ["/healthbased"]
CMD ["serve"]
