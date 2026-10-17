BINARY ?= nym-node-bot
CMD_DIR = ./cmd/nym-bot
PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin
DESTDIR ?=

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "1.0.0")
LDFLAGS = -s -w -X main.Version=$(VERSION)

.PHONY: all build static test test-race lint install uninstall clean

all: build test lint

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) $(CMD_DIR)

static: build

test:
	go test -v ./...

test-race:
	go test -v -race -count=1 ./...

lint:
	go vet ./...

install: build
	install -d $(DESTDIR)$(BINDIR)
	install -m 0755 $(BINARY) $(DESTDIR)$(BINDIR)/$(BINARY)

uninstall:
	rm -f $(DESTDIR)$(BINDIR)/$(BINARY)

clean:
	rm -f $(BINARY) coverage.out *.test *.tmp.*
