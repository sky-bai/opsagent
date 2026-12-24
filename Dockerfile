FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY examples/ ./examples/
RUN CGO_ENABLED=0 GOPROXY=off go build -mod=readonly -buildvcs=false -trimpath \
    -ldflags="-s -w" -o /out/opsagent ./cmd/opsagent

# This image is for offline replay. It has no shell, CA bundle or writable data directory.
FROM scratch
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/sky-bai/opsagent" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION"
COPY LICENSE THIRD_PARTY_NOTICES.md /licenses/
COPY --from=build /usr/local/go/LICENSE /usr/local/go/PATENTS /licenses/go/
COPY --from=build /out/opsagent /opsagent
USER 65532:65532
ENTRYPOINT ["/opsagent"]
