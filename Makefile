BINARY := bin/rakit
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.Version=$(VERSION)
GOPATH ?= $(shell go env GOPATH)

export CGO_ENABLED := 0

.PHONY: all build run install release test vet fmt check clean

all: build

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/rakit
	@chmod +x $(BINARY)

run: build
	./$(BINARY)

install: build
	install -m 0755 $(BINARY) $(GOPATH)/bin/rakit

release:
	@mkdir -p dist
	@for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do \
		GOOS="$${target%/*}"; GOARCH="$${target#*/}"; EXT=""; \
		if [ "$$GOOS" = "windows" ]; then EXT=".exe"; fi; \
		OUT="dist/rakit-$${GOOS}-$${GOARCH}$${EXT}"; \
		echo "Building $$OUT (version=$(VERSION))..."; \
		GOOS="$$GOOS" GOARCH="$$GOARCH" go build -ldflags "$(LDFLAGS)" -o "$$OUT" ./cmd/rakit || exit 1; \
	done
	@cd dist && shasum -a 256 rakit-* > checksums.txt

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

check:
	@files="$$(gofmt -l $$(find . -name '*.go' -not -path './.git/*'))"; \
	if [ -n "$$files" ]; then echo "gofmt required:"; echo "$$files"; exit 1; fi
	go vet ./...
	go build ./...
	go test ./...

clean:
	rm -rf bin dist
