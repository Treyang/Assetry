#!/usr/bin/env bash
# assetry 统一构建与自检脚本：覆盖 Go (mygo) 主程序与小型 Swift Vision OCR Helper。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$ROOT_DIR"

mkdir -p bin

echo "==> [1/6] gofmt 检查 (cmd + internal)"
UNFORMATTED="$(gofmt -l cmd internal)"
if [[ -n "$UNFORMATTED" ]]; then
    echo "以下 Go 文件未通过 gofmt，请先执行 gofmt -w："
    echo "$UNFORMATTED"
    exit 1
fi

echo "==> [2/6] go build (mygo 主程序, CGO_ENABLED=0)"
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry

echo "==> [3/6] go test (core 领域与状态机单测)"
go test -v ./internal/core/...

echo "==> [4/6] ./bin/assetry --check"
./bin/assetry --check

echo "==> [5/6] swift build & test (ocr-helper Apple Vision)"
# Swift 模块缓存会记录构建时的绝对路径；项目目录搬迁后缓存失效会直接编译失败。
# 在 .build 内记录本次构建根路径，路径变化时只清理 ocr-helper/.build 后重建，产物位置保持不变。
OCR_BUILD_DIR="$ROOT_DIR/ocr-helper/.build"
OCR_BUILD_ROOT_MARKER="$OCR_BUILD_DIR/.assetry-build-root"
if [[ -d "$OCR_BUILD_DIR" && "$(cat "$OCR_BUILD_ROOT_MARKER" 2>/dev/null || true)" != "$ROOT_DIR" ]]; then
    echo "==> OCR Helper 构建缓存来自其他绝对路径，仅清理 ocr-helper/.build 后重建"
    rm -rf "$OCR_BUILD_DIR"
fi
mkdir -p "$OCR_BUILD_DIR"
printf '%s\n' "$ROOT_DIR" > "$OCR_BUILD_ROOT_MARKER"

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

echo "==> [6/6] assetry-ocr-helper --check"
swift run assetry-ocr-helper --check
popd >/dev/null
