#!/bin/sh
# MailArchive installer for macOS and Linux.
# Installs for the current user only – no admin rights, nothing system-wide.
#
#   Install / update:  curl -fsSL https://github.com/BlackIc3/MailArchive/releases/latest/download/install.sh | sh
#   Uninstall:         curl -fsSL https://github.com/BlackIc3/MailArchive/releases/latest/download/install.sh | sh -s -- --uninstall
#
# Your archived e-mails are never touched by this script.
set -eu

# Release assets; MAILARCHIVE_BASE_URL overrides it (e.g. for testing a fork).
BASE_URL="${MAILARCHIVE_BASE_URL:-https://github.com/BlackIc3/MailArchive/releases/latest/download}"

case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in
  de*) LANG_DE=1 ;;
  *) LANG_DE=0 ;;
esac
if [ "$(uname -s)" = Darwin ] && defaults read -g AppleLanguages 2>/dev/null | sed -n 2p | grep -Eq '^[[:space:]]*"?de'; then
  LANG_DE=1
fi

say() { if [ "$LANG_DE" = 1 ]; then printf '%s\n' "$1"; else printf '%s\n' "$2"; fi; }
die() { say "Fehler: $1" "Error: $2" >&2; exit 1; }

UNINSTALL=0
for arg in "$@"; do
  case "$arg" in
    --uninstall) UNINSTALL=1 ;;
    *) die "Unbekannte Option $arg" "unknown option $arg" ;;
  esac
done

OS=$(uname -s)
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  arm64 | aarch64) ARCH=arm64 ;;
  *) die "Nicht unterstützte Prozessor-Architektur: $(uname -m)" "unsupported CPU architecture: $(uname -m)" ;;
esac

case "$OS" in
  Darwin)
    ASSET=MailArchive_darwin_universal.zip
    APP_DIR="$HOME/Applications/MailArchive.app"
    PROC=MailArchive
    ;;
  Linux)
    ASSET="MailArchive_linux_${ARCH}.tar.gz"
    DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
    APP_DIR="$DATA_HOME/mailarchive"
    BIN_LINK="$HOME/.local/bin/mailarchive"
    DESKTOP_FILE="$DATA_HOME/applications/mailarchive.desktop"
    ICON_FILE="$DATA_HOME/icons/hicolor/scalable/apps/mailarchive.svg"
    PROC=mailarchive
    ;;
  *) die "Nicht unterstütztes Betriebssystem: $OS" "unsupported operating system: $OS" ;;
esac

stop_running() {
  if pkill -x "$PROC" 2>/dev/null; then
    say "Beende laufendes MailArchive …" "Stopping running MailArchive …"
    i=0
    while pgrep -x "$PROC" >/dev/null 2>&1 && [ $i -lt 20 ]; do sleep 0.5; i=$((i + 1)); done
  fi
}

if [ "$UNINSTALL" = 1 ]; then
  stop_running
  rm -rf "$APP_DIR"
  if [ "$OS" = Linux ]; then
    rm -f "$BIN_LINK" "$DESKTOP_FILE" "$ICON_FILE"
  fi
  say "MailArchive wurde entfernt. Deine archivierten E-Mails (Standard: ~/Documents/MailArchive) wurden NICHT gelöscht." \
      "MailArchive was removed. Your archived e-mails (default: ~/Documents/MailArchive) were NOT deleted."
  exit 0
fi

download() { # url dest
  if command -v curl >/dev/null 2>&1; then
    curl -fSL --progress-bar -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --show-progress -O "$2" "$1"
  else
    die "curl oder wget wird benötigt." "curl or wget is required."
  fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

say "Lade MailArchive herunter …" "Downloading MailArchive …"
download "$BASE_URL/$ASSET" "$TMP/$ASSET" || die "Download fehlgeschlagen." "download failed."
download "$BASE_URL/checksums.txt" "$TMP/checksums.txt" 2>/dev/null || die "Prüfsummen konnten nicht geladen werden." "could not download checksums."

EXPECTED=$(awk -v f="$ASSET" '$2 == f || $2 == "*"f { print $1 }' "$TMP/checksums.txt")
ACTUAL=$(sha256 "$TMP/$ASSET")
[ -n "$EXPECTED" ] && [ "$EXPECTED" = "$ACTUAL" ] || die "Prüfsumme stimmt nicht – Download beschädigt?" "checksum mismatch – corrupted download?"

stop_running

if [ "$OS" = Darwin ]; then
  mkdir -p "$HOME/Applications"
  ditto -x -k "$TMP/$ASSET" "$TMP/unpacked"
  rm -rf "$APP_DIR"
  mv "$TMP/unpacked/MailArchive.app" "$APP_DIR"
  # curl downloads carry no quarantine flag; remove it defensively anyway.
  xattr -dr com.apple.quarantine "$APP_DIR" 2>/dev/null || true
  say "Installiert nach $APP_DIR" "Installed to $APP_DIR"
  open "$APP_DIR"
else
  mkdir -p "$APP_DIR" "$(dirname "$BIN_LINK")" "$(dirname "$DESKTOP_FILE")" "$(dirname "$ICON_FILE")"
  tar -xzf "$TMP/$ASSET" -C "$TMP"
  install -m 0755 "$TMP/mailarchive" "$APP_DIR/mailarchive"
  install -m 0644 "$TMP/mailarchive.svg" "$ICON_FILE"
  ln -sf "$APP_DIR/mailarchive" "$BIN_LINK"
  cat > "$DESKTOP_FILE" <<EOF
[Desktop Entry]
Type=Application
Name=MailArchive
Comment=E-Mail-Postfächer archivieren / Archive e-mail mailboxes
Exec=$APP_DIR/mailarchive
Icon=mailarchive
Terminal=false
Categories=Network;Email;Utility;
EOF
  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$(dirname "$DESKTOP_FILE")" 2>/dev/null || true
  say "Installiert nach $APP_DIR (im Anwendungsmenü als „MailArchive“)" "Installed to $APP_DIR (find it as “MailArchive” in your app menu)"
  nohup "$APP_DIR/mailarchive" >/dev/null 2>&1 &
fi

say "MailArchive wird gestartet – es öffnet sich gleich im Browser." "Starting MailArchive – it will open in your browser."
