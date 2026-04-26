.PHONY: build run test lint clean

REPO_ROOT = $(shell pwd)
SERVICE ?= platform

build:
	cd cmd/$(SERVICE) && go build -o $(REPO_ROOT)/bin/$(SERVICE) .

run: build
	cd $(REPO_ROOT) && MIGRATIONS_PATH=file://$(REPO_ROOT)/migrations/global_registry ./bin/$(SERVICE)

test:
	go test ./...

lint:
	golangci-lint run ./...

clean:
	rm -rf bin/
