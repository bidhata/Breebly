VERSION ?= 1.0.3
BUILD_DIR ?= bin
DIST_DIR ?= dist

LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all test build build-all clean package-extension package-setup checksums e2e

all: test build

test:
	go test -v -race ./...

# End-to-end login tests (need ffmpeg, node, Playwright Chromium and network for the first yt-dlp download).
e2e: build
	node scripts/test_extension_cookies.js
	python3 scripts/e2e_login_gated.py --rounds 5 --binary $(BUILD_DIR)/breebly-companion
	node scripts/e2e_browser_login.js --cycles 3 --binary $(BUILD_DIR)/breebly-companion
	node --test scripts/prop/
	# a brand-new computer: real downloads (about 100 MB) of yt-dlp and ffmpeg, checksum-verified, then a job
	python3 scripts/e2e_fresh_machine.py --binary $(BUILD_DIR)/breebly-companion
	BREEBLY_NETWORK_TESTS=1 go test -count=1 -run TestRealNetwork ./host/internal/engine/

build:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o $(BUILD_DIR)/breebly-companion breebly/host/cmd/breebly-companion

build-all:
	mkdir -p $(DIST_DIR)
	# Windows amd64
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/breebly-companion-windows-amd64.exe breebly/host/cmd/breebly-companion
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/test-suite-windows.exe breebly/host/cmd/windows-test-runner
	# macOS amd64 & arm64
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/breebly-companion-macos-amd64 breebly/host/cmd/breebly-companion
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/breebly-companion-macos-arm64 breebly/host/cmd/breebly-companion
	# Linux amd64 & arm64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/breebly-companion-linux-amd64 breebly/host/cmd/breebly-companion
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/breebly-companion-linux-arm64 breebly/host/cmd/breebly-companion

package-extension:
	mkdir -p $(DIST_DIR)
	# Chrome package
	rm -rf /tmp/ext-chrome && cp -r extension /tmp/ext-chrome
	cp /tmp/ext-chrome/manifest_chrome.json /tmp/ext-chrome/manifest.json
	rm -f /tmp/ext-chrome/manifest_chrome.json /tmp/ext-chrome/manifest_firefox.json
	cd /tmp/ext-chrome && zip -r $(CURDIR)/$(DIST_DIR)/extension-chrome.zip .
	# Chrome Web Store package: same extension without the pinned "key" (the store assigns its own ID)
	rm -rf /tmp/ext-chrome-store && cp -r /tmp/ext-chrome /tmp/ext-chrome-store
	sed -i.bak '/^  "key":/d' /tmp/ext-chrome-store/manifest.json && rm -f /tmp/ext-chrome-store/manifest.json.bak
	cd /tmp/ext-chrome-store && zip -r $(CURDIR)/$(DIST_DIR)/extension-chrome-store.zip .
	# Firefox package
	rm -rf /tmp/ext-firefox && cp -r extension /tmp/ext-firefox
	cp /tmp/ext-firefox/manifest_firefox.json /tmp/ext-firefox/manifest.json
	rm -f /tmp/ext-firefox/manifest_chrome.json /tmp/ext-firefox/manifest_firefox.json
	cd /tmp/ext-firefox && zip -r $(CURDIR)/$(DIST_DIR)/extension-firefox.zip .
	rm -rf /tmp/ext-chrome /tmp/ext-chrome-store /tmp/ext-firefox

package-setup: build-all package-extension
	sh scripts/package-setup.sh "$(DIST_DIR)"

checksums:
	cd $(DIST_DIR) && sha256sum breebly-companion-* test-suite-windows.exe $(notdir $(wildcard $(DIST_DIR)/Breebly-Setup-Windows-x64.exe)) *.zip > SHA256SUMS.txt

clean:
	rm -rf $(BUILD_DIR) $(DIST_DIR)
