#!/usr/bin/env bash
# assetry 统一构建与自检脚本：覆盖 Go (mygo) 主程序与小型 Swift Vision OCR Helper。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$ROOT_DIR"

mkdir -p bin

echo "==> [1/7] gofmt 检查 (cmd + internal)"
UNFORMATTED="$(gofmt -l cmd internal)"
if [[ -n "$UNFORMATTED" ]]; then
    echo "以下 Go 文件未通过 gofmt，请先执行 gofmt -w："
    echo "$UNFORMATTED"
    exit 1
fi

echo "==> [2/7] go build (mygo 主程序, CGO_ENABLED=0)"
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry

echo "==> [3/7] go test (core 领域与状态机单测)"
go test -v ./internal/core/...

echo "==> [4/7] ./bin/assetry --check"
./bin/assetry --check

echo "==> [5/7] swift build & test (ocr-helper Apple Vision)"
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

echo "==> [6/7] assetry-ocr-helper --check"
swift run assetry-ocr-helper --check
popd >/dev/null

echo "==> [7/7] 测试专用构建守卫（自测入口不得进正式产物）"
# 真实废纸篓自测与引导窗尺寸自检只允许存在于 -tags assetry_selftest 的测试专用构建里：
# 带 tag 必须能编译且确有 --trash-selftest 与 --onboarding-size-check；默认构建的产物里不能出现这些参数。
SELFTEST_GUARD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/assetry-selftest-guard.XXXXXX")"
trap 'rm -rf "$SELFTEST_GUARD_DIR"' EXIT
CGO_ENABLED=0 go build -tags assetry_selftest -o "$SELFTEST_GUARD_DIR/assetry-selftest" ./cmd/assetry
if ! "$SELFTEST_GUARD_DIR/assetry-selftest" --help 2>&1 | grep -q -- "-trash-selftest"; then
    echo "测试专用构建缺少 --trash-selftest 自测入口，请检查 cmd/assetry 下的 build tag 文件"
    exit 1
fi
if ! "$SELFTEST_GUARD_DIR/assetry-selftest" --help 2>&1 | grep -q -- "-onboarding-size-check"; then
    echo "测试专用构建缺少 --onboarding-size-check 自测入口，请检查 cmd/assetry 下的 build tag 文件"
    exit 1
fi
CGO_ENABLED=0 go build -o "$SELFTEST_GUARD_DIR/assetry" ./cmd/assetry
if grep -a -q "trash-selftest" "$SELFTEST_GUARD_DIR/assetry"; then
    echo "默认构建仍包含自测入口 --trash-selftest，正式产物不允许带自测入口"
    exit 1
fi
if grep -a -q "onboarding-size-check" "$SELFTEST_GUARD_DIR/assetry"; then
    echo "默认构建仍包含自测入口 --onboarding-size-check，正式产物不允许带自测入口"
    exit 1
fi
echo "守卫通过：测试专用构建含 --trash-selftest 与 --onboarding-size-check，默认构建不含"
