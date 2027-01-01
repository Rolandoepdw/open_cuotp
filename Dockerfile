# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/opencuotp ./cmd/opencuotp

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
RUN apk add --no-cache ca-certificates tzdata su-exec \
    && addgroup -S -g 10001 opencuotp \
    && adduser -S -D -H -u 10001 -G opencuotp opencuotp \
    && mkdir -p /data /app \
    && chown -R opencuotp:opencuotp /data /app
WORKDIR /app
COPY --from=build --chown=opencuotp:opencuotp /out/opencuotp /app/opencuotp
COPY --chown=root:root docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod 0755 /usr/local/bin/docker-entrypoint.sh
ENV PORT=8080 \
    HOST=0.0.0.0 \
    DATABASE_PATH=/data/opencuotp.db \
    RETENTION_DAYS=90 \
    COOKIE_SECURE=true
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
