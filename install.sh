#!/usr/bin/env bash
set -euo pipefail

REPO="${TAVI_REPO:-devloom1024/tavi}"
GITHUB_BASE_URL="${TAVI_GITHUB_BASE_URL:-https://github.com}"
GITHUB_BASE_URL="${GITHUB_BASE_URL%/}"
GITHUB_API_URL="${TAVI_GITHUB_API_URL:-https://api.github.com}"
GITHUB_API_URL="${GITHUB_API_URL%/}"
TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-}}"
INSTALL_DIR="${TAVI_INSTALL_DIR:-${INSTALL_DIR:-$HOME/.local/bin}}"
VERSION="${TAVI_VERSION:-latest}"
NO_MODIFY_PATH="${TAVI_NO_MODIFY_PATH:-0}"

usage() {
    cat <<'EOF'
Install Tavi from GitHub Releases.

Usage:
  install.sh [--version <vX.Y.Z|latest>] [--dir <install-dir>] [--no-modify-path]

Environment variables:
  TAVI_VERSION           Release tag to install (default: latest)
  TAVI_INSTALL_DIR       Target directory (default: ~/.local/bin)
  TAVI_NO_MODIFY_PATH    Set to 1 to skip updating shell profile PATH
  TAVI_GITHUB_BASE_URL   GitHub base URL override (default: https://github.com)
  TAVI_REPO              GitHub repository (default: devloom1024/tavi)
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --version)
            [ $# -ge 2 ] || { echo "Error: --version requires a value" >&2; exit 1; }
            VERSION="$2"
            shift 2
            ;;
        --dir)
            [ $# -ge 2 ] || { echo "Error: --dir requires a value" >&2; exit 1; }
            INSTALL_DIR="$2"
            shift 2
            ;;
        --no-modify-path)
            NO_MODIFY_PATH="1"
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Error: unknown argument: $1" >&2
            usage >&2
            exit 1
            ;;
    esac
done

need_cmd() {
    if ! command -v "$1" >/dev/null 2>&1; then
        echo "Error: required command not found: $1" >&2
        exit 1
    fi
}

download_file() {
    local url="$1"
    local dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$url" -o "$dest"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" "$url"
    else
        echo "Error: curl or wget is required to download Tavi" >&2
        exit 1
    fi
}

resolve_latest_tag() {
    local latest_url="${GITHUB_BASE_URL}/${REPO}/releases/latest"
    local effective=""
    if command -v curl >/dev/null 2>&1; then
        effective="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)"
    fi
    case "$effective" in
        */releases/tag/*)
            printf '%s\n' "${effective##*/releases/tag/}"
            return 0
            ;;
    esac
    return 1
}

sha256_file() {
    local file="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print tolower($1)}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print tolower($1)}'
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 "$file" | awk '{print tolower($NF)}'
    else
        echo "Error: sha256sum, shasum, or openssl is required for checksum verification" >&2
        exit 1
    fi
}

lookup_checksum() {
    local checksums_file="$1"
    local target="$2"
    awk -v target="$target" '
        /^[[:space:]]*$/ || /^[[:space:]]*#/ { next }
        {
            hash = tolower($1)
            name = $2
            sub(/^\*/, "", name)
            sub(/^\.\//, "", name)
            if (name == target) {
                print hash
                exit
            }
        }
    ' "$checksums_file"
}

detect_os() {
    case "$(uname -s)" in
        Linux)  printf 'linux' ;;
        Darwin) printf 'darwin' ;;
        *)
            echo "Error: unsupported operating system: $(uname -s)" >&2
            exit 1
            ;;
    esac
}

detect_arch() {
    case "$(uname -m)" in
        x86_64|amd64)   printf 'amd64' ;;
        arm64|aarch64)  printf 'arm64' ;;
        *)
            echo "Error: unsupported architecture: $(uname -m)" >&2
            exit 1
            ;;
    esac
}

path_contains() {
    local dir="$1"
    case ":$PATH:" in
        *":$dir:"*) return 0 ;;
        *)          return 1 ;;
    esac
}

configure_shell_path() {
    local dir="$1"
    if [ "$NO_MODIFY_PATH" = "1" ] || path_contains "$dir"; then
        return 0
    fi

    local shell_name
    shell_name="$(basename "${SHELL:-}")"
    local profile=""
    local line=""

    case "$shell_name" in
        zsh)
            profile="${ZDOTDIR:-$HOME}/.zshrc"
            line="export PATH=\"${dir}:\$PATH\""
            ;;
        bash)
            if [ "$(uname -s)" = "Darwin" ] && [ -f "$HOME/.bash_profile" ] && [ ! -f "$HOME/.bashrc" ]; then
                profile="$HOME/.bash_profile"
            else
                profile="$HOME/.bashrc"
            fi
            line="export PATH=\"${dir}:\$PATH\""
            ;;
        fish)
            profile="${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish"
            line="fish_add_path \"${dir}\""
            ;;
        *)
            profile="$HOME/.profile"
            line="export PATH=\"${dir}:\$PATH\""
            ;;
    esac

    mkdir -p -- "$(dirname "$profile")"
    if [ -f "$profile" ] && grep -Fq "$dir" "$profile"; then
        echo "PATH entry for ${dir} already present in ${profile}"
        return 0
    fi

    {
        printf '\n# Added by Tavi installer\n'
        printf '%s\n' "$line"
    } >> "$profile"

    echo "Updated ${profile} to include ${dir} in PATH."
    echo "Restart your terminal or run: source \"${profile}\""
}

download_api_asset() {
    local url="$1"
    local dest="$2"
    need_cmd curl
    curl -fsSL \
        -H "Authorization: Bearer ${TOKEN}" \
        -H "Accept: application/octet-stream" \
        -H "User-Agent: tavi-installer" \
        "$url" -o "$dest"
}

fetch_release_json() {
    local tag_spec="$1"
    local dest="$2"
    local endpoint
    if [ "$tag_spec" = "latest" ]; then
        endpoint="${GITHUB_API_URL}/repos/${REPO}/releases/latest"
    else
        endpoint="${GITHUB_API_URL}/repos/${REPO}/releases/tags/${tag_spec}"
    fi
    need_cmd curl
    curl -fsSL \
        -H "Authorization: Bearer ${TOKEN}" \
        -H "Accept: application/vnd.github+json" \
        -H "User-Agent: tavi-installer" \
        "$endpoint" -o "$dest"
}

extract_api_tag() {
    local json_file="$1"
    if command -v python3 >/dev/null 2>&1; then
        python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("tag_name",""))' "$json_file"
    else
        sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$json_file" | head -n 1
    fi
}

extract_api_asset_url() {
    local json_file="$1"
    local target="$2"
    if command -v python3 >/dev/null 2>&1; then
        python3 -c 'import json,sys
data=json.load(open(sys.argv[1]))
for a in data.get("assets",[]):
    if a.get("name")==sys.argv[2]:
        print(a.get("url",""))
        break' "$json_file" "$target"
    else
        awk -v target="$target" '
            /"url":/ { gsub(/.*"url":[[:space:]]*"|".*/, ""); last_url=$0 }
            /"name":/ { gsub(/.*"name":[[:space:]]*"|".*/, ""); if ($0 == target && last_url != "") { print last_url; exit } }
        ' "$json_file"
    fi
}

main() {
    local os arch tag download_base use_api
    os="$(detect_os)"
    arch="$(detect_arch)"
    use_api=0

    tmp_dir="$(mktemp -d)"
    trap 'rm -rf "$tmp_dir"' EXIT

    if [ "$VERSION" = "latest" ]; then
        if tag="$(resolve_latest_tag)"; then
            download_base="${GITHUB_BASE_URL}/${REPO}/releases/download/${tag}"
        elif [ -n "$TOKEN" ]; then
            use_api=1
            fetch_release_json "latest" "${tmp_dir}/release.json"
            tag="$(extract_api_tag "${tmp_dir}/release.json")"
            [ -n "$tag" ] || { echo "Error: could not resolve latest release tag" >&2; exit 1; }
        else
            tag="latest"
            download_base="${GITHUB_BASE_URL}/${REPO}/releases/latest/download"
        fi
    else
        case "$VERSION" in
            v*) tag="$VERSION" ;;
            *)  tag="v${VERSION}" ;;
        esac
        download_base="${GITHUB_BASE_URL}/${REPO}/releases/download/${tag}"
    fi

    echo "Installing Tavi (${tag}) for ${os}/${arch}..."
    if [ "$use_api" = "1" ]; then
        local checksums_url
        checksums_url="$(extract_api_asset_url "${tmp_dir}/release.json" "checksums.txt")"
        [ -n "$checksums_url" ] || { echo "Error: checksums.txt not found in release ${tag}" >&2; exit 1; }
        download_api_asset "$checksums_url" "${tmp_dir}/checksums.txt"
    else
        if ! download_file "${download_base}/checksums.txt" "${tmp_dir}/checksums.txt" 2>/dev/null; then
            if [ -n "$TOKEN" ]; then
                use_api=1
                fetch_release_json "$tag" "${tmp_dir}/release.json"
                local checksums_url
                checksums_url="$(extract_api_asset_url "${tmp_dir}/release.json" "checksums.txt")"
                [ -n "$checksums_url" ] || { echo "Error: checksums.txt not found in release ${tag}" >&2; exit 1; }
                download_api_asset "$checksums_url" "${tmp_dir}/checksums.txt"
            else
                download_file "${download_base}/checksums.txt" "${tmp_dir}/checksums.txt"
            fi
        fi
    fi

    local archive_asset="tavi-${os}-${arch}.tar.gz"
    local raw_asset="tavi-${os}-${arch}"
    local asset=""
    local expected_hash=""

    expected_hash="$(lookup_checksum "${tmp_dir}/checksums.txt" "$archive_asset")"
    if [ -n "$expected_hash" ]; then
        asset="$archive_asset"
    else
        expected_hash="$(lookup_checksum "${tmp_dir}/checksums.txt" "$raw_asset")"
        if [ -n "$expected_hash" ]; then
            asset="$raw_asset"
        fi
    fi

    if [ -z "$asset" ] || [ -z "$expected_hash" ]; then
        echo "Error: no matching release asset found in checksums.txt for ${os}/${arch}" >&2
        exit 1
    fi

    local asset_path="${tmp_dir}/${asset}"
    if [ "$use_api" = "1" ]; then
        local asset_api_url
        asset_api_url="$(extract_api_asset_url "${tmp_dir}/release.json" "$asset")"
        [ -n "$asset_api_url" ] || { echo "Error: asset ${asset} not found in release ${tag}" >&2; exit 1; }
        download_api_asset "$asset_api_url" "$asset_path"
    else
        download_file "${download_base}/${asset}" "$asset_path"
    fi

    local actual_hash
    actual_hash="$(sha256_file "$asset_path")"
    if [ "$actual_hash" != "$expected_hash" ]; then
        echo "Error: SHA-256 checksum mismatch for ${asset}" >&2
        echo "  expected: ${expected_hash}" >&2
        echo "  actual:   ${actual_hash}" >&2
        exit 1
    fi

    local extracted_bin=""
    if [ "$asset" = "$archive_asset" ]; then
        need_cmd tar
        mkdir -p -- "${tmp_dir}/extract"
        tar -xzf "$asset_path" -C "${tmp_dir}/extract"
        extracted_bin="${tmp_dir}/extract/tavi"
        if [ ! -f "$extracted_bin" ]; then
            echo "Error: archive ${asset} does not contain tavi binary" >&2
            exit 1
        fi
    else
        extracted_bin="$asset_path"
    fi

    mkdir -p -- "$INSTALL_DIR"
    INSTALL_DIR="$(cd -- "$INSTALL_DIR" && pwd -P)"
    local staged="${INSTALL_DIR}/.tavi.tmp.$$"
    local target="${INSTALL_DIR}/tavi"
    cp -- "$extracted_bin" "$staged"
    chmod 0755 "$staged"
    mv -f -- "$staged" "$target"

    echo "Installed Tavi to ${target}"
    "$target" version || true

    configure_shell_path "$INSTALL_DIR"
}

main "$@"
