#!/usr/bin/env bash
# assetry 统一构建与自检脚本：覆盖 Go (mygo) 主程序与小型 Swift Vision OCR Helper。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$ROOT_DIR"

mkdir -p bin

echo "==> [1/5] go build (mygo 主程序, CGO_ENABLED=0)"
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry

echo "==> [2/5] go test (core 领域与状态机单测)"
go test -v ./internal/core/...

echo "==> [3/5] ./bin/assetry --check"
./bin/assetry --check

echo "==> [4/5] swift build & test (ocr-helper Apple Vision)"
pushd ocr-helper >/dev/null
swift build

DEV_DIR="$(xcode-select -p 2>/dev/null || true)"
CLT_FW="/Library/Developer/CommandLineTools/Library/Developer/Frameworks"
CLT_LIB="/Library/Developer/CommandLineTools/Library/Developer/usr/lib"

if [[ "$DEV_DIR" == "/Library/Developer/CommandLineTools"* && -d "$CLT_FW/Testing.framework" ]]; then
    swift test \
        -Xswiftc "-F${CLT_FW}" \
        -Xlinker "-F${CLT_FW}" \
        -Xlinker -rpath -Xlinker "${CLT_FW}" \
        -Xlinker -rpath -Xlinker "${CLT_LIB}"
else
    swift test
fi

echo "==> [5/5] assetry-ocr-helper --check"
swift run assetry-ocr-helper --check
popd >/dev/null
