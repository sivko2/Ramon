# Makefile of Ramon the Deployer (ramdep).
#
# Usage: make [target]   (run "make help" for the list of targets)

# Go command (override with: make GO=/path/to/go).
GO ?= go

# Name of the built executable without extension.
APP := ramdep

# Executable extension of the current OS (".exe" on Windows, empty elsewhere).
EXE := $(shell $(GO) env GOEXE 2>/dev/null)

# Built executable for the current OS.
BINARY := $(APP)$(EXE)

# Directory with executables built for all supported systems.
DIST := dist

# Target systems of the release build as GOOS/GOARCH.
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: all check-go deps build test vet install release clean help

# Default target: install missing libraries, check and build.
all: deps vet build

# Stops with a clear message when Go is not installed.
check-go:
	@$(GO) version >/dev/null 2>&1 || { echo "Go is not installed or not in PATH. Get it from https://go.dev/dl/"; exit 1; }

# Adds missing and removes unused libraries in go.mod/go.sum, then downloads and verifies them.
deps: check-go
	$(GO) mod tidy
	$(GO) mod download
	$(GO) mod verify

# Builds the executable for the current OS.
build: deps
	$(GO) build -o $(BINARY) .

# Runs the tests (Linux and macOS only).
test: deps
	$(GO) test ./...

# Reports suspicious code.
vet: deps
	$(GO) vet ./...

# Installs the executable into $(go env GOPATH)/bin (or GOBIN).
install: deps
	$(GO) install .

# Builds executables for all supported systems into dist/<os>-<arch>/.
release: deps
	@for platform in $(PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		echo "Building $$os/$$arch ..."; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -o $(DIST)/$$os-$$arch/$(APP)$$ext . || exit 1; \
	done

# Removes built executables.
clean:
	rm -f $(APP) $(APP).exe
	rm -rf $(DIST)

# Lists the targets.
help:
	@echo "make           Install missing libraries, vet and build $(BINARY)"
	@echo "make deps      Install missing libraries (go mod tidy, download, verify)"
	@echo "make build     Build $(BINARY) for this system"
	@echo "make test      Run the tests (Linux and macOS)"
	@echo "make vet       Check the code with go vet"
	@echo "make install   Install $(APP) into the Go bin directory"
	@echo "make release   Build for Linux, macOS and Windows into $(DIST)/"
	@echo "make clean     Remove built files"
