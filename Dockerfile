FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS builder

ARG NPM_REGISTRY=https://registry.npmmirror.com

WORKDIR /build/web
COPY web/package.json web/bun.lock ./
RUN if [ -n "$NPM_REGISTRY" ]; then printf '[install]\nregistry = "%s"\n' "$NPM_REGISTRY" > bunfig.toml; fi \
    && bun install --frozen-lockfile
COPY ./web ./
COPY ./VERSION /build/VERSION
RUN DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION=$(cat /build/VERSION) bun run build

FROM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS builder2
ARG GOPROXY=https://goproxy.cn,direct
ENV GO111MODULE=on CGO_ENABLED=0 GOWORK=off GOPROXY=${GOPROXY}

ARG TARGETOS
ARG TARGETARCH
ENV GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64}
ENV GOEXPERIMENT=greenteagc

WORKDIR /build

ADD go.mod go.sum ./
# relaykit, tokenkit and pluginkit are local submodules referenced via replace;
# their go.mod files must be present for go mod download to resolve the main
# module graph.
ADD relaykit/go.mod ./relaykit/go.mod
ADD tokenkit/go.mod ./tokenkit/go.mod
ADD pluginkit/go.mod ./pluginkit/go.mod
ADD mcp-server/go.mod mcp-server/go.sum ./mcp-server/
RUN go mod download && cd mcp-server && go mod download

COPY . .
COPY --from=builder /build/web/dist ./web/dist
RUN go build -pgo="$(go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo" -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$(cat VERSION)'" -o new-api
RUN rev="$(cat VERSION 2>/dev/null || true)"; rev="${rev:-dev}"; cd mcp-server && go build -ldflags "-s -w -X 'main.Revision=${rev}'" -o /build/mozia-api-mcp ./cmd/mozia-api-mcp

FROM debian:bookworm-slim@sha256:f06537653ac770703bc45b4b113475bd402f451e85223f0f2837acbf89ab020a

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libasan8 wget \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

COPY --from=builder2 /build/new-api /
COPY --from=builder2 /build/mozia-api-mcp /
COPY LICENSE NOTICE THIRD-PARTY-LICENSES.md /licenses/
EXPOSE 3000
WORKDIR /data
ENTRYPOINT ["/new-api"]
