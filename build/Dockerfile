FROM golang:1.26.2-alpine AS builder

WORKDIR /src

RUN apk add --no-cache git ca-certificates

WORKDIR /src/kerynex-server
COPY kerynex-proto /src/kerynex-proto
COPY kerynex-x /src/kerynex-x
COPY kerynex-server/go.mod kerynex-server/go.sum ./
RUN go work init . && \
    go work edit -replace=github.com/kerynex/kerynex-proto=../kerynex-proto && \
    go work edit -replace=github.com/kerynex/kerynex-x=../kerynex-x && \
    go mod download
COPY kerynex-server/ .


ARG SERVICE=server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -buildvcs=false -o /out/kerynex ./cmd/${SERVICE}

FROM alpine:3.21

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /out/kerynex /app/kerynex
RUN mkdir -p /app/configs

EXPOSE 8080 8444 8090 9090

ENTRYPOINT ["/app/kerynex"]
CMD ["--config", "/app/configs/config.yaml"]
