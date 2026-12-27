FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# 状態一覧に出す版。例: docker build --build-arg FWS_VERSION=$(git rev-parse --short HEAD)
ARG FWS_VERSION=
ARG TARGETOS
ARG TARGETARCH
# 改造版を公開運用する場合は、そのソースコードの入手先を指定する（docs/license.md）。
ARG FWS_SOURCE_URL=https://github.com/chinng-inta/flooding-web-search
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-X github.com/chinng-inta/flooding-web-search/internal/version.version=${FWS_VERSION} -X github.com/chinng-inta/flooding-web-search/internal/version.source=${FWS_SOURCE_URL}" -o /out/ ./cmd/fwsd ./cmd/fws

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/ /usr/local/bin/
COPY LICENSE THIRD_PARTY_LICENSES.txt /usr/share/doc/fws/
RUN useradd --uid 10001 --create-home fws && mkdir /data && chown fws:fws /data
USER fws
WORKDIR /data
CMD ["fwsd", "-config", "/etc/fws/config.yaml"]
