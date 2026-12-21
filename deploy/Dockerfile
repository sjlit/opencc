# Optional container image for opencc with the embedded web console.
# Build from the repository root:
#   docker build -f deploy/Dockerfile -t opencc:dev .
# Run with a config file mounted at /etc/opencc/config.yaml and env overrides
# for secrets (see deploy/systemd/opencc.service and docs/operations.md).

FROM node:22-bookworm-slim AS web-build
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build && npm run check:bundle

FROM golang:1.27-bookworm AS go-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-build /src/web/dist ./web/dist
ARG VERSION=docker
ARG BUILD_DATE
RUN CGO_ENABLED=0 go build -tags console \
    -ldflags "-s -w -X github.com/sjlit/opencc/internal/version.Version=${VERSION} -X github.com/sjlit/opencc/internal/version.BuildDate=${BUILD_DATE}" \
    -o /out/cc ./cmd/cc

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H -u 10001 opencc \
    && mkdir -p /var/lib/opencc/recordings /etc/opencc \
    && chown -R opencc:opencc /var/lib/opencc
ENV TZ=Asia/Shanghai
USER opencc
COPY --from=go-build /out/cc /usr/bin/cc
EXPOSE 32180
VOLUME ["/var/lib/opencc/recordings"]
ENTRYPOINT ["/usr/bin/cc"]
