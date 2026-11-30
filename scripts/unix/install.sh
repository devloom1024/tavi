#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(dirname "$(dirname "$SCRIPT_DIR")")"
cd "$PROJECT_DIR"

if [ -f .env ]; then
    set -a
    source .env
    set +a
fi

install_dir="${INSTALL_DIR:-$HOME/.local/bin}"
bash "$SCRIPT_DIR/build.sh"

binary="bin/tavi"
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) binary="${binary}.exe" ;; esac
mkdir -p -- "$install_dir"
install_dir="$(cd -- "$install_dir" && pwd -P)"
cp -- "$binary" "$install_dir/"
installed="$install_dir/${binary##*/}"
echo "已安装到 $installed"

if [[ ! "$(command -v tavi || true)" -ef "$installed" ]]; then
    printf '要在当前终端用 tavi 调用此版本，请运行 export PATH=%q:"$PATH"\n' "$install_dir"
fi
