VERSION ?= 0.3.0
DEB_REV ?= 1
DEB_ARCH ?= arm64
BINARY := wp5-exporter
BUILD_DIR := build
DPKG ?= dpkg-deb --root-owner-group
LDFLAGS := -s -w -X main.version=$(VERSION)
DEB_FILE := $(BUILD_DIR)/$(BINARY)_$(VERSION)-$(DEB_REV)_$(DEB_ARCH).deb

.PHONY: build build-arm64 test vet debpkg clean

vet:
	go vet ./...

test:
	go test -race -count=1 ./...

build:
	mkdir -p $(BUILD_DIR)
	go build -o $(BUILD_DIR)/$(BINARY)-native ./cmd/wp5-exporter

build-arm64:
	mkdir -p $(BUILD_DIR)
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY)-arm64 ./cmd/wp5-exporter

debpkg: build-arm64
	@set -eu; \
	STAGE_DIR="$$(mktemp -d /tmp/wp5-exporter-debpkg.XXXXXX)"; \
	trap 'rm -rf "$$STAGE_DIR"' EXIT; \
	mkdir -p "$$STAGE_DIR/DEBIAN" "$$STAGE_DIR/usr/bin" "$$STAGE_DIR/lib/systemd/system" "$$STAGE_DIR/etc/default" "$$STAGE_DIR/etc/logrotate.d"; \
	cp packaging/debian/control packaging/debian/conffiles \
		packaging/debian/postinst packaging/debian/prerm packaging/debian/postrm "$$STAGE_DIR/DEBIAN/"; \
	cp "$(BUILD_DIR)/$(BINARY)-arm64" "$$STAGE_DIR/usr/bin/$(BINARY)"; \
	cp packaging/systemd/wp5-exporter.service "$$STAGE_DIR/lib/systemd/system/wp5-exporter.service"; \
	cp packaging/default/wp5-exporter "$$STAGE_DIR/etc/default/wp5-exporter"; \
	cp packaging/logrotate/wp5-exporter "$$STAGE_DIR/etc/logrotate.d/wp5-exporter"; \
	chmod 0755 "$$STAGE_DIR" "$$STAGE_DIR/DEBIAN" \
		"$$STAGE_DIR/DEBIAN/postinst" "$$STAGE_DIR/DEBIAN/prerm" "$$STAGE_DIR/DEBIAN/postrm" \
		"$$STAGE_DIR/usr" "$$STAGE_DIR/usr/bin" "$$STAGE_DIR/usr/bin/$(BINARY)" \
		"$$STAGE_DIR/lib" "$$STAGE_DIR/lib/systemd" "$$STAGE_DIR/lib/systemd/system" \
		"$$STAGE_DIR/etc" "$$STAGE_DIR/etc/default" "$$STAGE_DIR/etc/logrotate.d"; \
	chmod 0644 "$$STAGE_DIR/DEBIAN/control" "$$STAGE_DIR/DEBIAN/conffiles" \
		"$$STAGE_DIR/lib/systemd/system/wp5-exporter.service" \
		"$$STAGE_DIR/etc/default/wp5-exporter" \
		"$$STAGE_DIR/etc/logrotate.d/wp5-exporter"; \
	sed -i 's/^Version:.*/Version: $(VERSION)/' "$$STAGE_DIR/DEBIAN/control"; \
	sed -i 's/^Architecture:.*/Architecture: $(DEB_ARCH)/' "$$STAGE_DIR/DEBIAN/control"; \
	size_kb=$$(du -sk "$$STAGE_DIR/usr" "$$STAGE_DIR/lib" "$$STAGE_DIR/etc" | awk '{sum += $$1} END {print sum + 0}'); \
	if grep -q '^Installed-Size:' "$$STAGE_DIR/DEBIAN/control"; then \
		sed -i "s/^Installed-Size:.*/Installed-Size: $$size_kb/" "$$STAGE_DIR/DEBIAN/control"; \
	else \
		printf 'Installed-Size: %s\n' "$$size_kb" >> "$$STAGE_DIR/DEBIAN/control"; \
	fi; \
	$(DPKG) --build "$$STAGE_DIR" "$(DEB_FILE)"

clean:
	rm -rf $(BUILD_DIR)
