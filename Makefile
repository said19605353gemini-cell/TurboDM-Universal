PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin
DATADIR ?= $(PREFIX)/share
VERSION ?= 1.0.0
LDFLAGS := -s -w -X main.Version=$(VERSION)

.PHONY: all build test install uninstall clean

all: build

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o build/turbodm ./cmd/turbodm

test:
	go vet ./...
	go test -race -v ./...

install: build
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 755 build/turbodm "$(DESTDIR)$(BINDIR)/turbodm"
	install -d "$(DESTDIR)$(DATADIR)/applications"
	install -m 644 packaging/linux/turbodm.desktop "$(DESTDIR)$(DATADIR)/applications/turbodm.desktop"
	install -d "$(DESTDIR)$(DATADIR)/icons/hicolor/scalable/apps"
	install -m 644 packaging/assets/turbodm.svg "$(DESTDIR)$(DATADIR)/icons/hicolor/scalable/apps/turbodm.svg"
	install -d "$(DESTDIR)$(DATADIR)/turbodm/TarayiciEklentisi"
	cp -R BrowserExtension/* "$(DESTDIR)$(DATADIR)/turbodm/TarayiciEklentisi/"

uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/turbodm"
	rm -f "$(DESTDIR)$(DATADIR)/applications/turbodm.desktop"
	rm -f "$(DESTDIR)$(DATADIR)/icons/hicolor/scalable/apps/turbodm.svg"
	rm -rf "$(DESTDIR)$(DATADIR)/turbodm"

clean:
	rm -rf build dist
