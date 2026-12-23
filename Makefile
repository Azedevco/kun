# The language server has to lie next to this folder (../KotlineLSP), see go.mod.
PREFIX ?= $(HOME)/.local
VERSION ?= 0.1.0-dev
GO ?= go
NVIM ?= nvim

LDFLAGS = -s -w -X main.Version=$(VERSION)
PLATFORMS = linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: build install uninstall test test-nvim dist clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o kun ./cmd/kun

install:
	VERSION="$(VERSION)" ./install.sh --prefix "$(PREFIX)"

uninstall:
	./install.sh --prefix "$(PREFIX)" --uninstall

test: test-nvim
	$(GO) vet ./...
	$(GO) test ./...

test-nvim:
	@if command -v $(NVIM) >/dev/null 2>&1; then \
		NVIM=$(NVIM) test/nvim/run.sh; \
	else \
		echo "skipped: the Neovim plugin ($(NVIM) is not installed)"; \
	fi

# Binaries without cgo for every platform and their checksums, in dist/. Those for Linux and
# Windows are static; macOS ones always use the system library.
dist:
	rm -rf dist
	mkdir -p dist
	set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; \
		if [ $$os = windows ]; then ext=.exe; fi; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
			-o dist/kun-$(VERSION)-$$os-$$arch$$ext ./cmd/kun; \
	done
	cd dist && if command -v sha256sum >/dev/null 2>&1; then sha256sum kun-* >SHA256SUMS; \
		else shasum -a 256 kun-* >SHA256SUMS; fi

clean:
	rm -rf dist kun kun.exe
