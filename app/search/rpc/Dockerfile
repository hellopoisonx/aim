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
    go build -ldflags="-s -w" -o /app/search app/search/rpc/search.go && \
    go build -ldflags="-s -w" -o /app/search-backfill app/search/backfill/backfill.go

FROM alpine
RUN apk add --no-cache ca-certificates tzdata
ENV TZ Asia/Shanghai
WORKDIR /app
COPY --from=builder /app/search /app/search
COPY --from=builder /app/search-backfill /app/search-backfill
COPY app/search/rpc/etc /app/etc
COPY app/search/rpc/model/migrations /app/model/migrations
EXPOSE 8083
CMD ["./search", "-f", "etc/search.yaml"]
