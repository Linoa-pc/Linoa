# syntax=docker/dockerfile:1

FROM node:24-alpine AS client-build
WORKDIR /src/client
COPY client/package.json client/package-lock.json ./
RUN npm ci
COPY client/ ./
RUN npm run build

FROM golang:1.27-alpine AS server-build
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/linoa-server ./cmd/linoa-server

FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata \
  && addgroup -S linoa \
  && adduser -S -G linoa -h /data linoa
WORKDIR /app
COPY --from=server-build /out/linoa-server /usr/local/bin/linoa-server
COPY --from=client-build /src/client/dist /app/client
RUN mkdir -p /data && chown linoa:linoa /data
USER linoa
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/linoa-server"]
CMD ["-listen", "0.0.0.0:8080", "-data-dir", "/data", "-client-dir", "/app/client"]
