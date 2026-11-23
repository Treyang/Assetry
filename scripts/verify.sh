#!/usr/bin/env bash
# astudio 统一构建与自检脚本：自动适配完整 Xcode 与纯 CommandLineTools 工具链。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

echo "==> [1/3] swift build"
swift build

echo "==> [2/3] swift test"
DEV_DIR="$(xcode-select -p 2>/dev/null || true)"
CLT_FW="/Library/Developer/CommandLineTools/Library/Developer/Frameworks"
CLT_LIB="/Library/Developer/CommandLineTools/Library/Developer/usr/lib"

if [[ "$DEV_DIR" == "/Library/Developer/CommandLineTools"* && -d "$CLT_FW/Testing.framework" ]]; then
    # 纯 CommandLineTools 环境下 Swift Testing framework 需显式补充查找与 rpath 路径
    swift test \
        -Xswiftc "-F${CLT_FW}" \
        -Xlinker "-F${CLT_FW}" \
        -Xlinker -rpath -Xlinker "${CLT_FW}" \
        -Xlinker -rpath -Xlinker "${CLT_LIB}"
else
    swift test
fi

echo "==> [3/3] swift run AStudio --check"
swift run AStudio --check
