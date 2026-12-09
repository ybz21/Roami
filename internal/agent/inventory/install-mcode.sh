#!/usr/bin/env bash
set -euo pipefail

export MCODE_INSTALL_DIR="${HOME:?}/.minimax-code"
export MCODE_NO_MODIFY_PATH=1
curl -fsSL https://filecdn.minimax.chat/public/install.sh | bash
"$MCODE_INSTALL_DIR/bin/mcode" --version
