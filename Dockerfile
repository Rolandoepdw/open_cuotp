# syntax=docker/dockerfile:1

FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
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
