# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.23-alpine AS builder
ARG TARGETOS
ARG TARGETARCH
ARG APP_VERSION=1.1.2
WORKDIR /src

COPY go.mod ./
COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -ldflags="-s -w -X main.Version=${APP_VERSION}" -o /out/keepalived-panel ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache keepalived netcat-openbsd curl iproute2 iptables iptables-legacy conntrack-tools ca-certificates tzdata

ENV TZ=Asia/Shanghai \
    PANEL_PORT=18080 \
    DATA_DIR=/data

WORKDIR /app
COPY --from=builder /out/keepalived-panel /usr/local/bin/keepalived-panel

VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/keepalived-panel"]
