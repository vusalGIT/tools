OUT ?= bin
LDFLAGS ?=

.PHONY: build test check uitest package

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(OUT)/hotspothc ./cmd/hotspothc
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(OUT)/hotspothc-helper ./cmd/hotspothc-helper

test:
	go test ./...

check: test
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	sh -n install.sh
	sh -n uninstall.sh

# Clicks the real widgets against a fake system on a headless GTK display.
uitest:
	sh scripts/uitest.sh

# Builds packaging/arch/hotspothc-*.pkg.tar.zst (installs nothing).
package:
	cd packaging/arch && makepkg -f
