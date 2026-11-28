# Developer shortcuts. Release builds run in .github/workflows/release.yml.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist

.PHONY: all web build run dev test check clean release-linux release-windows

all: build

web/node_modules: web/package.json
	cd web && npm ci || npm install
	@touch $@

web: web/node_modules
	cd web && npm run build

build: web
	go build -ldflags "$(LDFLAGS)" -o $(DIST)/mailarchive ./cmd/mailarchive

run: build
	./$(DIST)/mailarchive

# Live development: UI hot reload + auto-rebuilding backend.
# Opens http://localhost:5173; data lives in ./.dev. See README.
dev:
	go run ./cmd/devrun -open

test:
	go vet ./...
	go test ./...

check: test web/node_modules
	cd web && npm run check

# Cross builds that don't need cgo (macOS must be built on macOS).
release-linux: web
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/linux_amd64/mailarchive ./cmd/mailarchive
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/linux_arm64/mailarchive ./cmd/mailarchive

release-windows: web
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(DIST)/windows_amd64/MailArchive.exe ./cmd/mailarchive
	GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS) -H windowsgui" -o $(DIST)/windows_arm64/MailArchive.exe ./cmd/mailarchive

clean:
	rm -rf $(DIST) internal/server/ui/dist
