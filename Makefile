VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X lightbot/internal/config.Version=$(VERSION)

.PHONY: build test lint fmt run docker tidy

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/lightbot ./cmd/lightbot

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && echo "gofmt needed" && exit 1)
	go vet ./...

fmt:
	gofmt -w .

tidy:
	go mod tidy

# Loads .env if present (TELEGRAM_BOT_TOKEN is required).
run:
	@set -a; [ -f .env ] && . ./.env; set +a; go run ./cmd/lightbot

docker:
	docker build --build-arg VERSION=$(VERSION) -t lightbot:$(VERSION) -t lightbot:latest .
