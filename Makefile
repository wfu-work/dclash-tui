APP_NAME := dclash
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo v0.1.0)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
DIST_DIR := dist

LDFLAGS := -s -w \
	-X dclash-tui/internal/version.Version=$(VERSION) \
	-X dclash-tui/internal/version.Commit=$(COMMIT) \
	-X dclash-tui/internal/version.BuildDate=$(DATE)

.PHONY: all test vet build build-linux-amd64 build-linux-arm64 release-bundle clean

all: build

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

build:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(APP_NAME) ./cmd/dclash

build-linux-amd64:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(APP_NAME)-linux-amd64 ./cmd/dclash

build-linux-arm64:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(APP_NAME)-linux-arm64 ./cmd/dclash

# Package an offline-friendly CentOS 7 release bundle.
# Optionally pass MIHOMO_GZ=/path/to/mihomo.gz GEOIP=/path/to/geoip.metadb GEOSITE=/path/to/geosite.dat
release-bundle: build-linux-amd64 build-linux-arm64
	@ARCH="$${ARCH:-amd64}"; \
	STAGE="$(DIST_DIR)/bundle-linux-$${ARCH}"; \
	rm -rf "$$STAGE" && mkdir -p "$$STAGE"; \
	cp "$(DIST_DIR)/$(APP_NAME)-linux-$${ARCH}" "$$STAGE/$(APP_NAME)"; \
	cp scripts/install.sh "$$STAGE/install.sh"; \
	chmod +x "$$STAGE/$(APP_NAME)" "$$STAGE/install.sh"; \
	if [ -n "$$MIHOMO_GZ" ] && [ -f "$$MIHOMO_GZ" ]; then cp "$$MIHOMO_GZ" "$$STAGE/mihomo.gz"; fi; \
	if [ -n "$$GEOIP" ] && [ -f "$$GEOIP" ]; then cp "$$GEOIP" "$$STAGE/geoip.metadb"; fi; \
	if [ -n "$$GEOSITE" ] && [ -f "$$GEOSITE" ]; then cp "$$GEOSITE" "$$STAGE/geosite.dat"; fi; \
	if [ -f "$$STAGE/geoip.metadb" ] || [ -f "$$STAGE/geosite.dat" ]; then \
		tar -czf "$$STAGE/geodata-bundle.tar.gz" -C "$$STAGE" $$(ls "$$STAGE" | grep -E '^(geoip\.metadb|geosite\.dat)$$'); \
	fi; \
	tar -czf "$(DIST_DIR)/$(APP_NAME)-$(VERSION)-linux-$${ARCH}.tar.gz" -C "$$STAGE" .; \
	echo "Created $(DIST_DIR)/$(APP_NAME)-$(VERSION)-linux-$${ARCH}.tar.gz"

clean:
	rm -rf $(DIST_DIR)
