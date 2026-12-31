#!/bin/sh
# Install the T3 Harbor host agent (t3harbor-agent) from GitHub Releases.
set -eu

REPO="myflv/t3-harbor"
BIN="t3harbor-agent"
VERSION="${T3HARBOR_VERSION:-}"
INSTALL_DIR="${T3HARBOR_INSTALL_DIR:-}"

usage() {
  cat <<'EOF'
Usage: install.sh [--version vX.Y.Z] [--dir DIR]

Install the T3 Harbor host agent (t3harbor-agent) from GitHub Releases.

  --version vX.Y.Z   release tag to install (default: latest release)
  --dir DIR          installation directory (default: /usr/local/bin)

Environment variables T3HARBOR_VERSION and T3HARBOR_INSTALL_DIR are also
supported.
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      [ $# -ge 2 ] || { echo "error: --version requires a value" >&2; exit 2; }
      VERSION="$2"
      shift 2
      ;;
    --version=*)
      VERSION="${1#*=}"
      shift
      ;;
    --dir)
      [ $# -ge 2 ] || { echo "error: --dir requires a value" >&2; exit 2; }
      INSTALL_DIR="$2"
      shift 2
      ;;
    --dir=*)
      INSTALL_DIR="${1#*=}"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

need() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "error: required command not found: $1" >&2
    exit 1
  }
}
need curl
need tar
need uname

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *)
    echo "error: unsupported operating system: $os (supported: linux, darwin)" >&2
    exit 1
    ;;
esac

machine=$(uname -m)
case "$machine" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *)
    echo "error: unsupported architecture: $machine (supported: amd64, arm64)" >&2
    exit 1
    ;;
esac

if [ -z "$VERSION" ]; then
  VERSION=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" | sed 's#.*/tag/##')
fi
case "$VERSION" in
  v*) ;;
  *) VERSION="v${VERSION}" ;;
esac
NUM_VERSION="${VERSION#v}"

asset="${BIN}_${NUM_VERSION}_${os}_${arch}.tar.gz"
checksums="${BIN}_${NUM_VERSION}_checksums.txt"
base="https://github.com/${REPO}/releases/download/${VERSION}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

echo "downloading ${BIN} ${VERSION} (${os}/${arch})..."
curl -fsSL "${base}/${asset}" -o "${tmp}/${asset}"
curl -fsSL "${base}/${checksums}" -o "${tmp}/${checksums}"

expected=$(awk -v f="$asset" '$2 == f { print $1; exit }' "${tmp}/${checksums}")
if [ -z "$expected" ]; then
  echo "error: checksum for ${asset} not found in ${checksums}" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "${tmp}/${asset}" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "${tmp}/${asset}" | awk '{print $1}')
else
  echo "error: sha256sum or shasum is required for checksum verification" >&2
  exit 1
fi
if [ "$expected" != "$actual" ]; then
  echo "error: checksum mismatch for ${asset}" >&2
  exit 1
fi

tar -xzf "${tmp}/${asset}" -C "${tmp}"
if [ ! -f "${tmp}/${BIN}" ]; then
  echo "error: ${BIN} not found in archive" >&2
  exit 1
fi

if [ -z "$INSTALL_DIR" ]; then
  INSTALL_DIR="/usr/local/bin"
fi

parent_dir=$(dirname "$INSTALL_DIR")
if [ "$(id -u)" -eq 0 ] || [ -w "$parent_dir" ] || [ -w "$INSTALL_DIR" ]; then
  mkdir -p "$INSTALL_DIR"
  install -m 0755 "${tmp}/${BIN}" "${INSTALL_DIR}/${BIN}"
else
  if ! command -v sudo >/dev/null 2>&1; then
    echo "error: ${INSTALL_DIR} is not writable and sudo is unavailable;" >&2
    echo "       re-run with --dir \"\$HOME/.local/bin\"" >&2
    exit 1
  fi
  sudo mkdir -p "$INSTALL_DIR"
  sudo install -m 0755 "${tmp}/${BIN}" "${INSTALL_DIR}/${BIN}"
fi

echo "installed ${BIN} ${NUM_VERSION} to ${INSTALL_DIR}/${BIN}"
case ":$PATH:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "note: ${INSTALL_DIR} is not in your PATH; add it before running ${BIN}." ;;
esac
