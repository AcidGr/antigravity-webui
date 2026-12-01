#!/usr/bin/env bash
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN_DIR="$DIR/bin"
RELEASES_URL="https://antigravity-hub-auto-updater-974169037036.us-central1.run.app/releases"

MODE="update"
FORCE="no"
for arg in "$@"; do
  case "$arg" in
    --check) MODE="check" ;;
    --force) FORCE="yes" ;;
    -h|--help)
      echo "Usage: $(basename "$0") [--check] [--force]"
      echo "  --check   Check remote latest version without downloading (exit 0 = up to date, exit 10 = update available)"
      echo "  --force   Re-download even if local version matches remote"
      exit 0
      ;;
    *)
      echo "[update-ls] Unknown option: $arg" >&2
      exit 2
      ;;
  esac
done

case "$(uname -m)" in
  aarch64|arm64) HUB_SLUG="linux-arm" ;;
  x86_64|amd64)  HUB_SLUG="linux-x64" ;;
  *)
    echo "[update-ls] Unsupported architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

echo "[update-ls] Checking Google official Antigravity release feed..."
JSON="$(curl -fsSL --max-time 15 "$RELEASES_URL")"

read -r VERSION EXEC_ID < <(
  python3 -c '
import json, sys
data = json.loads(sys.argv[1])
item = data[0] if isinstance(data, list) else data
print(item["version"], item["execution_id"])
' "$JSON"
)

if [ -z "$VERSION" ] || [ -z "$EXEC_ID" ]; then
  echo "[update-ls] Failed to resolve latest release from Google feed." >&2
  exit 1
fi

CURRENT_VER=""
if [ -x "$BIN_DIR/language_server" ] && [ -f "$BIN_DIR/version.txt" ]; then
  CURRENT_VER="$(tr -d '[:space:]' < "$BIN_DIR/version.txt")"
fi

if [ "$MODE" = "check" ]; then
  echo "  Local version  : ${CURRENT_VER:-not installed}"
  echo "  Remote version : ${VERSION} (${HUB_SLUG})"
  if [ -n "$CURRENT_VER" ] && [ "$CURRENT_VER" = "$VERSION" ]; then
    echo "  Status         : Up to date."
    exit 0
  else
    echo "  Status         : Update available (${CURRENT_VER:-none} -> ${VERSION})."
    exit 10
  fi
fi

if [ -x "$BIN_DIR/language_server" ] && [ "$CURRENT_VER" = "$VERSION" ] && [ "$FORCE" != "yes" ]; then
  echo "[update-ls] Already up to date: Antigravity $VERSION ($HUB_SLUG)"
  exit 0
fi

TAR_URL="https://storage.googleapis.com/antigravity-public/antigravity-hub/${VERSION}-${EXEC_ID}/${HUB_SLUG}/Antigravity.tar.gz"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "[update-ls] Downloading official Antigravity ${VERSION} (${HUB_SLUG})..."
echo "[update-ls] URL: $TAR_URL"
curl -fL --progress-bar "$TAR_URL" -o "$TMP_DIR/Antigravity.tar.gz"

echo "[update-ls] Locating language_server inside archive..."
MEMBER="$(
  tar -tzf "$TMP_DIR/Antigravity.tar.gz" | awk '
    !found && /(^|\/)resources\/bin\/language_server$/ { found = $0 }
    !fallback && /(^|\/)language_server(_linux_(x64|arm64))?$/ { fallback = $0 }
    END { if (found != "") print found; else if (fallback != "") print fallback }
  '
)"

if [ -z "$MEMBER" ]; then
  echo "[update-ls] Could not find language_server inside archive." >&2
  exit 1
fi

echo "[update-ls] Extracting $MEMBER..."
tar -xzf "$TMP_DIR/Antigravity.tar.gz" -O "$MEMBER" > "$TMP_DIR/language_server"
chmod 0755 "$TMP_DIR/language_server"

mkdir -p "$BIN_DIR"
if [ -f "$BIN_DIR/language_server" ]; then
  cp -f "$BIN_DIR/language_server" "$BIN_DIR/language_server.bak"
fi
install -m 0755 "$TMP_DIR/language_server" "$BIN_DIR/language_server"
printf '%s\n' "$VERSION" > "$BIN_DIR/version.txt"

echo "[update-ls] Done! Installed official language_server ${VERSION} at $BIN_DIR/language_server"
