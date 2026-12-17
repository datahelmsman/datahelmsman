# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
# No cgo: the result is a static binary.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/datahelmsman ./cmd/datahelmsman

FROM alpine:3.22
# wget (busybox) serves the health check; ca-certificates lets TLS connections to databases verify.
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 datahelmsman && adduser -S -u 10001 -G datahelmsman -h /data datahelmsman \
    && mkdir -p /data/config /data/sqlite && chown -R datahelmsman:datahelmsman /data
COPY --from=build /out/datahelmsman /usr/local/bin/datahelmsman
USER datahelmsman
ENV DATAHELMSMAN_LISTEN=0.0.0.0:8081 \
    DATAHELMSMAN_CONFIG_DIR=/data/config \
    DATAHELMSMAN_SQLITE_DIR=/data/sqlite
VOLUME /data
EXPOSE 8081
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
    CMD wget -q -O /dev/null "http://127.0.0.1:8081${DATAHELMSMAN_BASE_URL%/}${DATAHELMSMAN_HEALTH_PATH:-/status}" || exit 1
ENTRYPOINT ["datahelmsman"]
