#!/usr/bin/env sh
set -eu

REPO="Haslab-dev/RakitKode"
BIN_NAME="rakit"
INSTALL_DIR="${RAKIT_INSTALL_DIR:-/usr/local/bin}"
VERSION="${RAKIT_VERSION:-latest}"

need_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "Error: '$1' is required." >&2
    exit 1
  fi
}

need_cmd uname
if command -v curl >/dev/null 2>&1; then
  FETCH="curl -fL --progress-bar"
elif command -v wget >/dev/null 2>&1; then
  if wget --help 2>&1 | grep -q -- '--show-progress'; then
    FETCH="wget -q --show-progress -O-"
  else
    FETCH="wget -qO-"
  fi
else
  echo "Error: curl or wget is required." >&2
  exit 1
fi

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  darwin) GOOS="darwin" ;;
  linux) GOOS="linux" ;;
  msys*|mingw*|cygwin*)
    echo "Detected Windows shell. Use PowerShell instead:" >&2
    echo "  irm https://raw.githubusercontent.com/$REPO/main/install.ps1 | iex" >&2
    exit 1
    ;;
  *)
    echo "Error: unsupported OS '$OS'." >&2
    exit 1
    ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH="amd64" ;;
  arm64|aarch64) GOARCH="arm64" ;;
  *)
    echo "Error: unsupported architecture '$ARCH'." >&2
    exit 1
    ;;
esac

ASSET="rakit-${GOOS}-${GOARCH}"
if [ "$VERSION" = "latest" ]; then
  URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
else
  URL="https://github.com/${REPO}/releases/download/${VERSION}/${ASSET}"
fi

TMP_FILE="$(mktemp)"
trap 'rm -f "$TMP_FILE"' EXIT

echo "Downloading ${ASSET} (${VERSION}) from ${REPO}..."
if ! $FETCH "$URL" > "$TMP_FILE"; then
  echo "Error: failed to download $URL" >&2
  exit 1
fi
chmod +x "$TMP_FILE"

mkdir -p "$INSTALL_DIR" 2>/dev/null || true
if [ -w "$INSTALL_DIR" ]; then
  mv "$TMP_FILE" "${INSTALL_DIR}/${BIN_NAME}"
elif command -v sudo >/dev/null 2>&1; then
  echo "Installing to ${INSTALL_DIR}/${BIN_NAME} (sudo required)..."
  sudo mkdir -p "$INSTALL_DIR"
  sudo mv "$TMP_FILE" "${INSTALL_DIR}/${BIN_NAME}"
  sudo chmod +x "${INSTALL_DIR}/${BIN_NAME}"
else
  FALLBACK_DIR="$HOME/.local/bin"
  mkdir -p "$FALLBACK_DIR"
  mv "$TMP_FILE" "${FALLBACK_DIR}/${BIN_NAME}"
  INSTALL_DIR="$FALLBACK_DIR"
fi

echo "Installed ${BIN_NAME} to ${INSTALL_DIR}/${BIN_NAME}"
if command -v "$BIN_NAME" >/dev/null 2>&1; then
  "$BIN_NAME" version || true
else
  echo "Add ${INSTALL_DIR} to your PATH to run '${BIN_NAME}' globally."
fi
