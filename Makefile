BIN      := proxmox-helper
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
# Proxmox VE nodes are amd64; override with GOARCH=arm64 for Pimox etc.
GOARCH   ?= amd64
# Where `make deploy` copies the binary, e.g. make deploy HOST=root@pve
HOST     ?= root@pve
DEST     ?= /usr/local/bin/$(BIN)

.PHONY: build run test vet deploy clean

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(GOARCH) go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BIN) ./cmd/$(BIN)

run:
	go run ./cmd/$(BIN) --fake

test:
	go test ./...

vet:
	go vet ./...

deploy: build
	scp bin/$(BIN) $(HOST):$(DEST)

clean:
	rm -rf bin
