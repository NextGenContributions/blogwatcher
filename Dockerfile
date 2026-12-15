FROM alpine:3.23 AS certs
RUN apk add --no-cache ca-certificates

FROM alpine:3.23 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./

# Install the exact Go version from go.mod, with checksum verification.
RUN GO_VERSION=$(grep '^go ' go.mod | awk '{print $2}') && \
    TARBALL="go${GO_VERSION}.${TARGETOS:-linux}-${TARGETARCH:-amd64}.tar.gz" && \
    wget -q "https://dl.google.com/go/${TARBALL}" -O /tmp/go.tar.gz && \
    EXPECTED=$(wget -qO- "https://dl.google.com/go/${TARBALL}.sha256") && \
    echo "${EXPECTED}  /tmp/go.tar.gz" | sha256sum -c - && \
    tar -C /usr/local -xzf /tmp/go.tar.gz && \
    rm /tmp/go.tar.gz
ENV PATH="/usr/local/go/bin:${PATH}"

RUN go mod download

COPY . .
RUN VERSION="$(cat VERSION 2>/dev/null || echo dev)" && \
    CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-amd64}" go build -trimpath \
    -ldflags="-s -w -X github.com/NextGenContributions/blogwatcher/internal/version.Version=${VERSION}" \
    -o /out/blogwatcher ./cmd/blogwatcher-server && \
    mkdir -p /out/data && chown 65532:65532 /out/data

FROM scratch
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /out/blogwatcher /blogwatcher
COPY --from=builder --chown=65532:65532 /out/data /data
VOLUME /data
ENV BLOGWATCHER_DB=/data/blogwatcher-cli.db \
    BLOGWATCHER_LISTEN=:8080
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/blogwatcher"]
