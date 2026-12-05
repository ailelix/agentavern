VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/ailelix/AgenTavern/internal/version.Version=$(VERSION)

.PHONY: all frontend backend dev test check clean

all: frontend backend

frontend:
	cd frontend && npm ci && npm run build

backend:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/agentavern .

# Run the Go server; in another terminal run `cd frontend && npm run dev` (proxies /api).
dev:
	go run . start

test:
	go test ./...

check:
	go vet ./...
	cd frontend && npm run check

clean:
	rm -rf bin
	find web/dist -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
