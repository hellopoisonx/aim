# syntax=docker/dockerfile:1.7

FROM golang:1.26-alpine AS builder

ENV CGO_ENABLED=0 \
    GOCACHE=/root/.cache/go-build \
    GOMODCACHE=/go/pkg/mod

RUN apk update --no-cache && apk add --no-cache tzdata
WORKDIR /build
ADD go.mod .
ADD go.sum .
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags="-s -w" -o /app/rtc app/rtc/rpc/rtc.go

FROM alpine
RUN apk add --no-cache ca-certificates tzdata
ENV TZ Asia/Shanghai
WORKDIR /app
COPY --from=builder /app/rtc /app/rtc
COPY app/rtc/rpc/etc /app/etc
EXPOSE 8086 9198
CMD ["./rtc", "-f", "etc/rtc.yaml"]
