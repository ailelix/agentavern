# syntax=docker/dockerfile:1

ARG NODE_VERSION=24
ARG GO_VERSION=1.27

FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN mkdir -p /src/web/dist && npm run build

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS backend
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY web/embed.go ./web/embed.go
COPY --from=frontend /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
    -ldflags "-s -w -X github.com/ailelix/AgenTavern/internal/version.Version=${VERSION}" \
    -o /out/agentavern .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=backend /out/agentavern /usr/local/bin/agentavern
COPY LICENSE example.toml /app/
RUN mkdir -p /app/data && \
    printf '[server]\nhost = "0.0.0.0"\nport = 28080\n\n[database]\ntype = "sqlite"\ndsn = "/app/data/agentavern.db"\n\n[storage]\ndir = "/app/data/assets"\n' > /app/config.toml

EXPOSE 28080
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:28080/api/health >/dev/null || exit 1

ENTRYPOINT ["agentavern"]
CMD ["start"]
