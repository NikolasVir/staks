# Stage 1: Build Angular SPA
FROM node:22-alpine AS web-builder
RUN corepack enable
WORKDIR /src/web
COPY web/package.json web/pnpm-workspace.yaml web/pnpm-lock.yaml* ./
RUN pnpm install --frozen-lockfile || pnpm install
COPY web/ ./
RUN pnpm exec ng build

# Stage 2: Build static Go binary
FROM golang:1.24-alpine AS server-builder
ARG APP_VERSION=dev
ARG APP_COMMIT=none
WORKDIR /src/server
COPY server/ ./
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X main.appVersion=${APP_VERSION} -X main.appCommit=${APP_COMMIT}" \
    -o /out/staks .

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN adduser -D -u 10001 staks && mkdir -p /data && chown staks:staks /data
WORKDIR /app
COPY --from=server-builder /out/staks /app/staks
COPY --from=web-builder /src/web/dist/staks-web/browser /app/web

USER staks
ENV STAKS_ADDR=:8083 \
    STAKS_DB=/data/staks.db \
    STAKS_WEB_DIR=/app/web

EXPOSE 8083
VOLUME ["/data"]
ENTRYPOINT ["/app/staks"]
