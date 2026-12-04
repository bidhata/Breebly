VERSION ?= 1.0.4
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

# One publisher per destination. mkdir is atomic across processes on Linux and macOS.
# After an unclean stop, verify no build is running before removing the lock directory.
define with_dist_lock
@set -e; mkdir -p "$(DIST_DIR)"; lock="$(DIST_DIR)/.packaging.lock"; \
mkdir "$$lock" || { echo "Output busy: $$lock" >&2; exit 1; }; \
trap 'rmdir "$$lock"' EXIT; $(1)
endef

build-all:
	$(call with_dist_lock,$(MAKE) build-binaries)

.PHONY: build-binaries
build-binaries:
	mkdir -p "$(DIST_DIR)"
	@set -e; for target in windows-amd64 darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do \
		os=$${target%-*}; arch=$${target#*-}; name=$$target; \
		case $$os in windows) name=$$target.exe;; darwin) name=macos-$$arch;; esac; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags="$(LDFLAGS)" -o "$(DIST_DIR)/breebly-companion-$$name" ./host/cmd/breebly-companion; \
	done
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o "$(DIST_DIR)/test-suite-windows.exe" ./host/cmd/windows-test-runner

package-extension:
	$(call with_dist_lock,python3 scripts/package_extension.py "$(DIST_DIR)")

package-setup:
	$(call with_dist_lock,$(MAKE) build-binaries && python3 scripts/package_extension.py "$(DIST_DIR)" && sh scripts/package-setup.sh "$(DIST_DIR)")

checksums:
	@set -e; cd "$(DIST_DIR)"; set -- breebly-companion-* test-suite-windows.exe *.zip; \
	if test -f Breebly-Setup-Windows-x64.exe; then set -- "$$@" Breebly-Setup-Windows-x64.exe; fi; \
	tmp=$$(mktemp .SHA256SUMS.XXXXXX); trap 'rm -f "$$tmp"' EXIT; \
	sha256sum "$$@" > "$$tmp"; chmod 644 "$$tmp"; mv -f "$$tmp" SHA256SUMS.txt

clean:
	rm -rf -- "$(BUILD_DIR)" "$(DIST_DIR)"
