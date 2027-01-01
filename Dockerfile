# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/opencuotp ./cmd/opencuotp

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=build /out/opencuotp /app/opencuotp
ENV PORT=8080 \
    HOST=0.0.0.0 \
    DATABASE_PATH=/data/opencuotp.db \
    RETENTION_DAYS=90
EXPOSE 8080
ENTRYPOINT ["/app/opencuotp"]
