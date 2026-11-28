#!/bin/sh
# Builds MailArchive.app (universal binary, tray-only, ad-hoc signed).
# Must run on macOS (the tray needs cgo/Cocoa). Usage:
#   scripts/package-macos.sh <version> <outdir>
set -eu

VERSION="${1:-dev}"
OUT="${2:-dist}"
APP="$OUT/MailArchive.app"
LDFLAGS="-s -w -X main.version=$VERSION"

mkdir -p "$OUT"
for arch in amd64 arm64; do
  GOOS=darwin GOARCH=$arch CGO_ENABLED=1 go build -trimpath -ldflags "$LDFLAGS" \
    -o "$OUT/mailarchive_$arch" ./cmd/mailarchive
done

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
lipo -create -output "$APP/Contents/MacOS/MailArchive" "$OUT/mailarchive_amd64" "$OUT/mailarchive_arm64"
rm "$OUT/mailarchive_amd64" "$OUT/mailarchive_arm64"

# Plist versions must be numeric (1.2.3); strip a leading "v" and suffixes.
PLIST_VERSION=$(printf '%s' "$VERSION" | sed -E 's/^v//; s/[^0-9.].*$//')
[ -n "$PLIST_VERSION" ] || PLIST_VERSION="0.0.0"

cat > "$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>MailArchive</string>
  <key>CFBundleDisplayName</key><string>MailArchive</string>
  <key>CFBundleIdentifier</key><string>app.mailarchive.desktop</string>
  <key>CFBundleExecutable</key><string>MailArchive</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$PLIST_VERSION</string>
  <key>CFBundleVersion</key><string>$PLIST_VERSION</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <!-- Tray-only app: no Dock icon, no menu bar. -->
  <key>LSUIElement</key><true/>
  <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
EOF

# Ad-hoc signature (required on Apple Silicon; no Developer ID needed).
codesign --force --deep --sign - "$APP"
codesign --verify --verbose "$APP"

(cd "$OUT" && ditto -c -k --keepParent MailArchive.app "MailArchive_darwin_universal.zip")
echo "built $OUT/MailArchive_darwin_universal.zip"
