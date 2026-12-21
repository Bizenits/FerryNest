# FerryNest build entry points. Requires Go 1.26+ and Node 20+.
VERSION ?= 1.0.0
LDFLAGS := -s -w -X main.version=$(VERSION) -X github.com/Bizenits/FerryNest/internal/hub.Version=$(VERSION)
GO ?= go
HOST_OS := $(shell go env GOOS)
HOST_ARCH := $(shell go env GOARCH)

.PHONY: all ui hub client desktop test e2e e2e-relay e2e-lan engine icons dist clean demo

all: ui hub client

ui:
	cd ui && npm ci --no-audit --no-fund && node scripts/i18n-check.mjs && npx vite build

hub:
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o build/ferrynest-hub ./cmd/ferrynest-hub

# headless client (no GUI dependencies) – servers, NAS, CI
client:
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o build/ferrynest ./cmd/ferrynest

# desktop app for the host platform (window + tray)
desktop:
	CGO_ENABLED=0 $(GO) build -tags desktop,purego,production -ldflags "$(LDFLAGS)" -o build/ferrynest-desktop ./cmd/ferrynest

engine:
	scripts/fetch-engine.sh $(HOST_OS) $(HOST_ARCH)
	mkdir -p build/engine && cp build/engine/$(HOST_OS)-$(HOST_ARCH)/syncthing* build/engine/

icons:
	$(GO) run ./scripts/genicons

test:
	$(GO) test ./...

e2e: hub client
	scripts/e2e.sh

e2e-relay: hub client
	RELAY=1 scripts/e2e.sh

e2e-lan: client
	scripts/e2e-lan.sh

demo: hub client
	scripts/demo.sh

# Release artifacts for every platform (macOS .app/.dmg needs a Mac for dmg+signing,
# the binaries themselves cross-compile anywhere).
dist: ui
	VERSION=$(VERSION) packaging/build-all.sh

clean:
	rm -rf build
