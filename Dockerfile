# Official container image for command-control (D-039): server, worker, and standalone.
# Build from the repository root so LICENSE and NOTICE are in the context:
#
#   docker build -t command-control:dev .
FROM golang:1.27-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
ARG COMMIT=
ARG DATE=
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/samkirsch10/command-control/internal/buildinfo.Version=${VERSION} -X github.com/samkirsch10/command-control/internal/buildinfo.Commit=${COMMIT} -X github.com/samkirsch10/command-control/internal/buildinfo.Date=${DATE}" \
    -o /out/command-control ./cmd/command-control

FROM debian:bookworm-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates tini \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid 65532 command-control \
 && useradd --uid 65532 --gid 65532 --home-dir /data --no-create-home --shell /usr/sbin/nologin command-control \
 && mkdir -p /data && chown 65532:65532 /data

LABEL org.opencontainers.image.licenses="Apache-2.0"
COPY LICENSE NOTICE /usr/share/doc/command-control/
COPY --from=build /out/command-control /usr/local/bin/command-control

USER 65532:65532
WORKDIR /data
EXPOSE 8080 8443
ENTRYPOINT ["tini", "--", "/usr/local/bin/command-control"]
CMD ["server"]
