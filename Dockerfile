# Stage 1: Build the embedded React 19 dashboard bundle
FROM node:24-alpine AS web-builder

WORKDIR /src/web

COPY web/package.json web/package-lock.json ./
RUN npm ci

COPY web/ ./
RUN npm run build

# Stage 2: Build the static unified2api binary with embedded web/dist assets
FROM golang:1.25-alpine AS go-builder

ARG VERSION=dev
ARG CHANNEL=production

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN rm -rf ./web/dist
COPY --from=web-builder /src/web/dist ./web/dist

RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X unified2api/internal/buildinfo.Version=${VERSION} -X unified2api/internal/buildinfo.Channel=${CHANNEL}" \
    -o /out/unified2api ./cmd/unified2api

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata curl \
    && addgroup -S unified2api \
    && adduser -S -G unified2api -H -D unified2api \
    && mkdir -p /data \
    && chown -R unified2api:unified2api /data

COPY --from=go-builder /out/unified2api /usr/local/bin/unified2api
COPY config.example.json /usr/local/share/unified2api/config.example.json

USER unified2api
WORKDIR /data

EXPOSE 8080 8081 8789

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/unified2api", "-config", "/data/config.json"]
