APP_NAME := dclash
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo v0.1.0)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE     ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
DIST_DIR := dist

LDFLAGS := -s -w \
	-X dclash-tui/internal/version.Version=$(VERSION) \
	-X dclash-tui/internal/version.Commit=$(COMMIT) \
	-X dclash-tui/internal/version.BuildDate=$(DATE)

GO_BUILD_FLAGS := -trimpath -ldflags "$(LDFLAGS)"

# Supported cross-compilation targets: <os>/<arch>[/<goarm>]
PLATFORMS := \
	linux/amd64 \
	linux/arm64 \
	linux/386 \
	linux/arm/7 \
	darwin/amd64 \
	darwin/arm64 \
	windows/amd64 \
	windows/arm64

.PHONY: help all fmt vet test test-cover check build \
	build-linux-amd64 build-linux-arm64 build-linux-386 build-linux-armv7 \
	build-darwin-amd64 build-darwin-arm64 \
	build-windows-amd64 build-windows-arm64 \
	build-all package-all checksums release-bundle clean

help:
	@echo "dclash-tui Makefile targets:"
	@echo "  make test                  Run full race-detector test suite"
	@echo "  make check                 Run vet + tests + shell syntax + cross-platform vet"
	@echo "  make build                 Build binary for current host -> $(DIST_DIR)/$(APP_NAME)"
	@echo "  make build-linux-amd64     Build CentOS 7 / Linux x86_64 static ELF"
	@echo "  make build-linux-arm64     Build Linux ARM64 static ELF"
	@echo "  make build-linux-386       Build Linux 32-bit x86 static ELF"
	@echo "  make build-linux-armv7     Build Linux ARMv7 static ELF"
	@echo "  make build-darwin-amd64    Build macOS Intel binary"
	@echo "  make build-darwin-arm64    Build macOS Apple Silicon binary"
	@echo "  make build-windows-amd64   Build Windows x86_64 binary (.exe)"
	@echo "  make build-windows-arm64   Build Windows ARM64 binary (.exe)"
	@echo "  make build-all             Build binaries for all 8 platforms"
	@echo "  make package-all           Build & package tar.gz/zip archives + SHA256SUMS.txt"
	@echo "  make release-bundle        Build offline CentOS 7 bundle (pass MIHOMO_GZ/GEOIP/GEOSITE)"
	@echo "  make clean                 Remove $(DIST_DIR)/"

all: build

fmt:
	gofmt -w ./cmd ./internal ./pkg

vet:
	go vet ./...

test:
	go test -race -count=1 ./...

test-cover:
	go test -race -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

check: vet test
	bash -n scripts/install.sh scripts/centos7-smoke.sh
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go vet ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go vet ./...
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...

build:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME) ./cmd/dclash

build-linux-amd64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-linux-amd64 ./cmd/dclash

build-linux-arm64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-linux-arm64 ./cmd/dclash

build-linux-386:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=386 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-linux-386 ./cmd/dclash

build-linux-armv7:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-linux-armv7 ./cmd/dclash

build-darwin-amd64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-darwin-amd64 ./cmd/dclash

build-darwin-arm64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-darwin-arm64 ./cmd/dclash

build-windows-amd64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-windows-amd64.exe ./cmd/dclash

build-windows-arm64:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build $(GO_BUILD_FLAGS) -o $(DIST_DIR)/$(APP_NAME)-windows-arm64.exe ./cmd/dclash

build-all: build-linux-amd64 build-linux-arm64 build-linux-386 build-linux-armv7 \
	build-darwin-amd64 build-darwin-arm64 \
	build-windows-amd64 build-windows-arm64

package-all: build-all
	@set -eu; \
	for spec in $(PLATFORMS); do \
		OS=$$(echo "$$spec" | cut -d/ -f1); \
		ARCH=$$(echo "$$spec" | cut -d/ -f2); \
		ARM=$$(echo "$$spec" | cut -d/ -f3); \
		LABEL="$$ARCH"; \
		if [ -n "$$ARM" ]; then LABEL="armv$${ARM}"; fi; \
		STAGE="$(DIST_DIR)/stage-$${OS}-$${LABEL}"; \
		rm -rf "$$STAGE" && mkdir -p "$$STAGE"; \
		cp README.md "$$STAGE/README.md"; \
		if [ "$$OS" = "windows" ]; then \
			cp "$(DIST_DIR)/$(APP_NAME)-$${OS}-$${LABEL}.exe" "$$STAGE/$(APP_NAME).exe"; \
			ARCHIVE="$(DIST_DIR)/$(APP_NAME)-$(VERSION)-$${OS}-$${LABEL}.zip"; \
			rm -f "$$ARCHIVE"; \
			(cd "$$STAGE" && zip -q -r "../$$(basename "$$ARCHIVE")" .); \
		else \
			cp "$(DIST_DIR)/$(APP_NAME)-$${OS}-$${LABEL}" "$$STAGE/$(APP_NAME)"; \
			chmod +x "$$STAGE/$(APP_NAME)"; \
			if [ "$$OS" = "linux" ]; then \
				cp scripts/install.sh "$$STAGE/install.sh"; \
				cp scripts/centos7-smoke.sh "$$STAGE/centos7-smoke.sh"; \
				chmod +x "$$STAGE/install.sh" "$$STAGE/centos7-smoke.sh"; \
			fi; \
			ARCHIVE="$(DIST_DIR)/$(APP_NAME)-$(VERSION)-$${OS}-$${LABEL}.tar.gz"; \
			tar -czf "$$ARCHIVE" -C "$$STAGE" .; \
		fi; \
		rm -rf "$$STAGE"; \
		echo "Packaged $$ARCHIVE"; \
	done
	@$(MAKE) checksums

checksums:
	@set -eu; \
	cd "$(DIST_DIR)"; \
	rm -f SHA256SUMS.txt; \
	FILES=$$(ls -1 $(APP_NAME)-*.tar.gz $(APP_NAME)-*.zip 2>/dev/null || true); \
	if [ -n "$$FILES" ]; then \
		if command -v sha256sum >/dev/null 2>&1; then \
			sha256sum $$FILES > SHA256SUMS.txt; \
		else \
			shasum -a 256 $$FILES > SHA256SUMS.txt; \
		fi; \
		echo "Generated $(DIST_DIR)/SHA256SUMS.txt"; \
	fi

# Package an offline-friendly CentOS 7 / Linux bundle (includes optional Mihomo + GeoIP/GeoSite).
# Usage:
#   make release-bundle ARCH=amd64 MIHOMO_GZ=/path/to/mihomo.gz GEOIP=/path/to/geoip.metadb GEOSITE=/path/to/geosite.dat
release-bundle:
	@set -eu; \
	ARCH="$${ARCH:-amd64}"; \
	$(MAKE) "build-linux-$${ARCH}" VERSION="$(VERSION)" COMMIT="$(COMMIT)" DATE="$(DATE)"; \
	STAGE="$(DIST_DIR)/bundle-linux-$${ARCH}"; \
	rm -rf "$$STAGE" && mkdir -p "$$STAGE"; \
	cp "$(DIST_DIR)/$(APP_NAME)-linux-$${ARCH}" "$$STAGE/$(APP_NAME)"; \
	cp scripts/install.sh "$$STAGE/install.sh"; \
	cp scripts/centos7-smoke.sh "$$STAGE/centos7-smoke.sh"; \
	cp README.md "$$STAGE/README.md"; \
	chmod +x "$$STAGE/$(APP_NAME)" "$$STAGE/install.sh" "$$STAGE/centos7-smoke.sh"; \
	if [ -n "$${MIHOMO_GZ:-}" ] && [ -f "$${MIHOMO_GZ}" ]; then cp "$${MIHOMO_GZ}" "$$STAGE/mihomo.gz"; fi; \
	if [ -n "$${GEOIP:-}" ] && [ -f "$${GEOIP}" ]; then cp "$${GEOIP}" "$$STAGE/geoip.metadb"; fi; \
	if [ -n "$${GEOSITE:-}" ] && [ -f "$${GEOSITE}" ]; then cp "$${GEOSITE}" "$$STAGE/geosite.dat"; fi; \
	if [ -f "$$STAGE/geoip.metadb" ] || [ -f "$$STAGE/geosite.dat" ]; then \
		tar -czf "$$STAGE/geodata-bundle.tar.gz" -C "$$STAGE" $$(ls "$$STAGE" | grep -E '^(geoip\.metadb|geosite\.dat)$$'); \
		rm -f "$$STAGE/geoip.metadb" "$$STAGE/geosite.dat"; \
	fi; \
	OUT="$(DIST_DIR)/$(APP_NAME)-$(VERSION)-linux-$${ARCH}-offline.tar.gz"; \
	tar -czf "$$OUT" -C "$$STAGE" .; \
	rm -rf "$$STAGE"; \
	echo "Created $$OUT"

clean:
	rm -rf $(DIST_DIR) coverage.out
