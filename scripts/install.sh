#!/bin/sh
# Installer for gg (ggrep) on macOS and Linux (amd64 / arm64).
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | sh
#
# Environment variables:
#   GG_VERSION      Release tag to install (e.g. v0.4.0). Defaults to latest release.
#   GG_INSTALL_DIR  Destination directory (default: $HOME/.local/bin).
#   GG_LINK_RG      Set to 1 to also run `gg --link-rg` after install.
#   GG_FORCE_RG     Set to 1 to pass `--force-rg` when GG_LINK_RG=1.
#   GG_NO_VERIFY    Set to 1 to skip SHA-256 checksum verification.
#
# Flags (when invoked directly):
#   -v <tag>        Release tag to install
#   -b <dir>        Destination directory
#   --link-rg       Also run `gg --link-rg` after install
#   --force-rg      Pass `--force-rg` when --link-rg is set
#   -h              Show help

set -eu

REPO="ironpark/ggrep"
BIN_NAME="gg"
VERSION="${GG_VERSION:-}"
INSTALL_DIR="${GG_INSTALL_DIR:-${HOME}/.local/bin}"
LINK_RG="${GG_LINK_RG:-0}"
FORCE_RG="${GG_FORCE_RG:-0}"
NO_VERIFY="${GG_NO_VERIFY:-0}"

usage() {
    cat <<EOF
Install gg (ggrep) prebuilt SIMD binary for macOS or Linux.

Usage:
  install.sh [-v VERSION] [-b INSTALL_DIR] [--link-rg] [--force-rg]

Options:
  -v VERSION      Release tag to install (e.g. v0.4.0; default: latest)
  -b INSTALL_DIR  Install directory (default: \$HOME/.local/bin)
  --link-rg       Also symlink rg -> gg via \`gg --link-rg\`
  --force-rg      Overwrite an existing non-gg rg when --link-rg is set
  -h              Show help

Environment variables:
  GG_VERSION, GG_INSTALL_DIR, GG_LINK_RG=1, GG_FORCE_RG=1, GG_NO_VERIFY=1
EOF
}

while [ "$#" -gt 0 ]; do
    case "$1" in
        -v|--version)
            [ "$#" -ge 2 ] || { echo "error: $1 requires an argument" >&2; exit 1; }
            VERSION="$2"
            shift 2
            ;;
        -b|--bin-dir|--install-dir)
            [ "$#" -ge 2 ] || { echo "error: $1 requires an argument" >&2; exit 1; }
            INSTALL_DIR="$2"
            shift 2
            ;;
        --link-rg)
            LINK_RG=1
            shift
            ;;
        --force-rg)
            FORCE_RG=1
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "error: unknown option: $1" >&2
            usage >&2
            exit 1
            ;;
    esac
done

say() {
    printf '%s\n' "$*"
}

err() {
    printf 'error: %s\n' "$*" >&2
    exit 1
}

need_cmd() {
    command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

detect_os() {
    os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    case "$os" in
        darwin) echo "darwin" ;;
        linux)  echo "linux" ;;
        *)      err "unsupported OS: $os (supported: darwin, linux; on Windows use install.ps1)" ;;
    esac
}

detect_arch() {
    os="$1"
    arch="$(uname -m)"
    # Prefer native arm64 binary when running under Rosetta 2 on Apple Silicon.
    if [ "$os" = "darwin" ] && [ "$arch" = "x86_64" ]; then
        if [ "$(sysctl -in sysctl.proc_translated 2>/dev/null || echo 0)" = "1" ]; then
            arch="arm64"
        fi
    fi
    case "$arch" in
        x86_64|amd64)  echo "amd64" ;;
        arm64|aarch64) echo "arm64" ;;
        *)             err "unsupported architecture: $arch (supported: amd64, arm64)" ;;
    esac
}

download() {
    url="$1"
    out="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --retry 3 -o "$out" "$url"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$out" "$url"
    else
        err "either curl or wget is required"
    fi
}

resolve_latest_version() {
    latest_url="https://github.com/${REPO}/releases/latest"
    tag=""
    if command -v curl >/dev/null 2>&1; then
        effective="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)"
        tag="${effective##*/}"
    elif command -v wget >/dev/null 2>&1; then
        effective="$(wget --spider -S --max-redirect=5 "$latest_url" 2>&1 | awk '/^[[:space:]]*[Ll]ocation:/ {loc=$2} END {print loc}' | tr -d '\r')"
        tag="${effective##*/}"
    else
        err "either curl or wget is required"
    fi
    case "$tag" in
        v*) echo "$tag" ;;
        *)  err "could not determine latest release tag from ${latest_url} (specify GG_VERSION=vX.Y.Z)" ;;
    esac
}

verify_sha256() {
    file="$1"
    checksums="$2"
    archive_name="$3"

    expected="$(awk -v name="$archive_name" '$2 == name || $2 == "*" name {print $1; exit}' "$checksums")"
    [ -n "$expected" ] || err "checksum entry for ${archive_name} not found in checksums.txt"

    if command -v sha256sum >/dev/null 2>&1; then
        actual="$(sha256sum "$file" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
        actual="$(shasum -a 256 "$file" | awk '{print $1}')"
    else
        say "warning: sha256sum/shasum not found; skipping checksum verification"
        return 0
    fi

    if [ "$actual" != "$expected" ]; then
        err "SHA-256 mismatch for ${archive_name}: expected ${expected}, got ${actual}"
    fi
}

main() {
    need_cmd tar

    os="$(detect_os)"
    arch="$(detect_arch "$os")"

    if [ -z "$VERSION" ]; then
        VERSION="$(resolve_latest_version)"
    fi
    case "$VERSION" in
        v*) ;;
        *)  VERSION="v${VERSION}" ;;
    esac

    stage="ggrep_${VERSION}_${os}_${arch}"
    archive="${stage}.tar.gz"
    base_url="https://github.com/${REPO}/releases/download/${VERSION}"

    tmpdir="$(mktemp -d 2>/dev/null || mktemp -d -t ggrep-install)"
    trap 'rm -rf "$tmpdir"' EXIT INT TERM

    say "Downloading ${archive} (${VERSION}, ${os}/${arch})..."
    download "${base_url}/${archive}" "${tmpdir}/${archive}"

    if [ "$NO_VERIFY" != "1" ]; then
        download "${base_url}/checksums.txt" "${tmpdir}/checksums.txt"
        verify_sha256 "${tmpdir}/${archive}" "${tmpdir}/checksums.txt" "${archive}"
        say "Verified SHA-256 checksum."
    fi

    tar -xzf "${tmpdir}/${archive}" -C "$tmpdir"
    src_bin="${tmpdir}/${stage}/${BIN_NAME}"
    [ -f "$src_bin" ] || err "extracted archive did not contain ${stage}/${BIN_NAME}"

    mkdir -p "$INSTALL_DIR"
    dest="${INSTALL_DIR}/${BIN_NAME}"
    if command -v install >/dev/null 2>&1; then
        install -m 0755 "$src_bin" "$dest"
    else
        cp "$src_bin" "$dest"
        chmod 0755 "$dest"
    fi

    say "Installed ${BIN_NAME} to ${dest}"
    "$dest" --version || true

    if [ "$LINK_RG" = "1" ]; then
        if [ "$FORCE_RG" = "1" ]; then
            "$dest" --link-rg --force-rg
        else
            "$dest" --link-rg
        fi
    fi

    case ":${PATH}:" in
        *":${INSTALL_DIR}:"*) ;;
        *)
            say ""
            say "NOTE: ${INSTALL_DIR} is not in your PATH. Add it to your shell profile:"
            say "  export PATH=\"${INSTALL_DIR}:\$PATH\""
            ;;
    esac
}

main
