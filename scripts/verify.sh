#!/usr/bin/env bash
# assetry 统一构建与自检脚本：覆盖 Go (mygo) 主程序与小型 Swift Vision OCR Helper。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
cd "$ROOT_DIR"

mkdir -p bin

echo "==> [1/11] gofmt 检查 (cmd + internal + frontend)"
UNFORMATTED="$(gofmt -l cmd internal frontend)"
if [[ -n "$UNFORMATTED" ]]; then
    echo "以下 Go 文件未通过 gofmt，请先执行 gofmt -w："
    echo "$UNFORMATTED"
    exit 1
fi

echo "==> [2/11] go build (mygo 主程序, CGO_ENABLED=0)"
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry

echo "==> [3/11] go test -v (cmd + core + facade + UI 单测)"
go test -v ./cmd/... ./internal/...

echo "==> [4/11] ./bin/assetry --check"
./bin/assetry --check

echo "==> [5/11] swift build & test (ocr-helper Apple Vision)"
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

echo "==> [6/11] assetry-ocr-helper --check"
swift run assetry-ocr-helper --check
popd >/dev/null

echo "==> [7/11] 测试专用构建守卫（自测入口不得进正式产物）"
# 真实废纸篓自测只允许存在于 -tags assetry_selftest 的测试专用构建里：
# 带 tag 必须能编译且确有 --trash-selftest；默认构建的产物里不能出现该参数。
SELFTEST_GUARD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/assetry-selftest-guard.XXXXXX")"
trap 'rm -rf "$SELFTEST_GUARD_DIR"' EXIT
CGO_ENABLED=0 go build -tags assetry_selftest -o "$SELFTEST_GUARD_DIR/assetry-selftest" ./cmd/assetry
SELFTEST_HELP="$("$SELFTEST_GUARD_DIR/assetry-selftest" --help 2>&1 || true)"
if ! grep -q -- "-trash-selftest" <<<"$SELFTEST_HELP"; then
    echo "测试专用构建缺少 --trash-selftest 自测入口，请检查 cmd/assetry 下的 build tag 文件"
    exit 1
fi
CGO_ENABLED=0 go build -o "$SELFTEST_GUARD_DIR/assetry" ./cmd/assetry
if grep -a -q "trash-selftest" "$SELFTEST_GUARD_DIR/assetry"; then
    echo "默认构建仍包含自测入口 --trash-selftest，正式产物不允许带自测入口"
    exit 1
fi
echo "守卫通过：测试专用构建含 --trash-selftest，默认构建不含"

echo "==> [8/11] internal/core 界面状态守卫（视图状态不得回流 core）"
# 006 拍板：刘海、主窗、提示条与卡片外观状态只属于 internal/ui。
# internal/core 非测试代码一旦出现下列标识即失败，防止后续改动把界面状态又搬回 core。
FORBIDDEN_IDENTIFIERS='NotchState|NotchPresentationState|IsNotchPinned|IsNotchSearchExpanded|IsNotchQuickTextOpen|NotchStatusHint|MainBannerToast|bannerUndoToast|SelectedItemID|QuickLookItemID|IsInspectorVisible|IsSidebarCollapsed|MockVisualStyle|AccentHex|DimensionsText|FileSizeText|AnomalyMode|SearchKindGroup|SearchExts|SearchTags|SearchAllSpaces|SearchShowMoreExts|SidebarTagsExpanded|NotchLine|TileStyle|DismissedUIDs'
CORE_VIEW_STATE_HITS="$(grep -rnE --include='*.go' --exclude='*_test.go' "$FORBIDDEN_IDENTIFIERS" internal/core || true)"
if [[ -n "$CORE_VIEW_STATE_HITS" ]]; then
    echo "internal/core 非测试代码出现界面状态标识（应移入 internal/ui）："
    echo "$CORE_VIEW_STATE_HITS"
    exit 1
fi
echo "守卫通过：internal/core 非测试代码不含界面状态标识"

echo "==> [9/11] 浏览器扩展静态检查（JS 语法 + MV3 清单权限守卫）"
# 扩展是纯原生 JS、零构建：这里只用系统 node 做语法检查，并守住 004 拍板的最小权限，
# 防止以后顺手加上 cookies / webRequest / <all_urls> 这类高危权限
if ! command -v node >/dev/null 2>&1; then
    echo "未找到 node：浏览器扩展静态检查需要 Node.js（brew install node）"
    exit 1
fi
EXT_JS_COUNT=0
while IFS= read -r -d '' js; do
    node --check "$js"
    EXT_JS_COUNT=$((EXT_JS_COUNT + 1))
done < <(find browser-extension -name '*.js' -print0)
if [[ "$EXT_JS_COUNT" -eq 0 ]]; then
    echo "browser-extension/ 下没有找到 JS 文件，请检查目录"
    exit 1
fi
node -e '
const fs = require("fs");
const m = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
const fail = (msg) => { console.error("manifest.json 守卫未通过：" + msg); process.exit(1); };
if (m.manifest_version !== 3) fail("manifest_version 必须是 3");
const forbidden = ["cookies", "webRequest", "webRequestBlocking", "debugger", "<all_urls>", "*://*/*"];
const declared = [...(m.permissions || []), ...(m.optional_permissions || []), ...(m.host_permissions || []), ...(m.optional_host_permissions || [])];
const bad = declared.filter((p) => forbidden.includes(p));
if (bad.length) fail("出现高危权限 " + bad.join(", "));
const optionalHosts = m.optional_host_permissions || [];
if (optionalHosts.some((h) => !["http://*/*", "https://*/*"].includes(h)) || new Set(optionalHosts).size !== optionalHosts.length) fail("optional_host_permissions 只允许 http/https 通配，供用户右键时按需授权");
const allowedHosts = ["https://x.com/*", "https://twitter.com/*", "https://pbs.twimg.com/*", "http://127.0.0.1/*"];
const extraHosts = (m.host_permissions || []).filter((h) => !allowedHosts.includes(h));
if (extraHosts.length) fail("host_permissions 超出 004 拍板范围：" + extraHosts.join(", "));
console.log("manifest.json 守卫通过：MV3，权限 " + (m.permissions || []).join(", ") + "；主机 " + (m.host_permissions || []).join(", "));
' browser-extension/manifest.json
echo "扩展静态检查通过：${EXT_JS_COUNT} 个 JS 文件语法正确"

echo "==> [10/11] 浏览器扩展纯逻辑单测（node --test）"
# P0-3：扩展本体保持 MV3 零构建；纯逻辑单测放仓库根 test/extension/，用 node:vm 加载原脚本，
# 不建 package.json、不新增 npm 依赖，也不进扩展打包目录。
if ! command -v node >/dev/null 2>&1; then
    echo "未找到 node：扩展纯逻辑单测需要 Node.js（brew install node）"
    exit 1
fi
node --version
node --test test/extension/

echo "==> [11/11] Vue 3 前端类型检查、构建与嵌入式资源验证"
if ! command -v pnpm >/dev/null 2>&1; then
    echo "未找到 pnpm：前端检查需要 pnpm"
    exit 1
fi
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend typecheck
pnpm --dir frontend build
# 028 主入口只含 Vue，预览依赖按需加载。
node -e '
const fs = require("fs");
const m = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
const deps = Object.keys(m.dependencies || {}).sort();
if (deps.join(",") !== "fflate,pdfjs-dist,three,vue") {
  console.error("前端运行时依赖守卫失败：仅允许 vue 与三项已批准的预览依赖，实际 " + deps.join(", "));
  process.exit(1);
}
console.log("前端运行时依赖守卫通过", deps);
' frontend/package.json
# 前端纯逻辑单测（017 M1-B）：分页去重/刷新窗口规划与瀑布流按列二分查找，零 npm 依赖直跑 node --test
node --test --test-concurrency=1 test/frontend/
CGO_ENABLED=0 go test -v ./frontend/...
# 前端构建完成后重新编译 bin/assetry，确保 go:embed 始终嵌入最新 frontend/dist 静态产物（防旧前端滞留二进制）
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry
LATEST_FE_JS="$(grep -oE 'index-[A-Za-z0-9_-]+\.js' frontend/dist/index.html | head -n 1)"
if [[ -z "$LATEST_FE_JS" ]] || ! grep -a -q "$LATEST_FE_JS" bin/assetry; then
    echo "go:embed 守卫失败：bin/assetry 未嵌入最新前端构建产物 ($LATEST_FE_JS)"
    exit 1
fi
echo "go:embed 守卫通过：bin/assetry 已嵌入最新前端产物 $LATEST_FE_JS"

echo "==> [守卫] internal/ui 异步收容守卫（非测试代码禁调同步文件收容接口）"
# 013 P1：UI 非测试代码必须改用 BeginFileIngest / BeginImageBytesIngest 异步收容，
# 禁止直接调用同步文件/图片/剪贴板收容入口（IngestFiles / IngestImageBytes / IngestClipboard）。
UI_SYNC_INGEST_PATTERN='\.IngestFiles\(|\.IngestImageBytes\(|\.IngestClipboard\('
UI_SYNC_INGEST_HITS="$(grep -rnE --include='*.go' --exclude='*_test.go' "$UI_SYNC_INGEST_PATTERN" internal/ui || true)"
if [[ -n "$UI_SYNC_INGEST_HITS" ]]; then
    echo "internal/ui 非测试代码出现禁用的同步文件收容调用（应改用 BeginFileIngest / BeginImageBytesIngest）："
    echo "$UI_SYNC_INGEST_HITS"
    exit 1
fi
echo "守卫通过：internal/ui 非测试代码不含同步文件收容调用"

echo "==> [守卫] internal/core 子包依赖边界与零 CGO 守卫（R1-R5）"
# 013 P2：守住子包单向依赖 DAG 与零 CGO 底线：
# - R1：core 子包生产代码禁止反向依赖根包 assetry/internal/core
# - R2：internal/core/bridge 生产代码保持独立，不依赖 core 或其子包
# - R3：internal/core/ingest 生产与测试代码禁止依赖 sqlite 或 schema
# - R4：internal/core/... 禁止依赖 mygo/ui
# - R5：全仓保持 CGO_ENABLED=0，所有包 CgoFiles 必须为空
DEPS_FILE="$SELFTEST_GUARD_DIR/core-deps.txt"
CGO_ENABLED=0 go list -f '{{.ImportPath}}|{{join .Imports " "}}|{{join .TestImports " "}}|{{join .XTestImports " "}}|{{len .CgoFiles}}' ./... > "$DEPS_FILE"
if [[ ! -s "$DEPS_FILE" ]]; then
    echo "R1-R5 守卫失败：go list 未返回任何包列表"
    exit 1
fi
EXPECTED_CORE_PKGS=(
    "assetry/internal/core"
    "assetry/internal/core/ai"
    "assetry/internal/core/appconfig"
    "assetry/internal/core/bridge"
    "assetry/internal/core/capture"
    "assetry/internal/core/identity"
    "assetry/internal/core/ingest"
    "assetry/internal/core/libfs"
    "assetry/internal/core/model"
    "assetry/internal/core/ocrhelper"
    "assetry/internal/core/pace"
    "assetry/internal/core/schema"
)
for expected_pkg in "${EXPECTED_CORE_PKGS[@]}"; do
    if ! grep -q "^${expected_pkg}|" "$DEPS_FILE"; then
        echo "R1-R5 守卫失败：缺少预期包 $expected_pkg"
        exit 1
    fi
done
while IFS='|' read -r pkg imports test_imports xtest_imports cgo_count; do
    if [[ ! "$cgo_count" =~ ^[0-9]+$ ]] || [[ "$cgo_count" -ne 0 ]]; then
        echo "R5 守卫失败：$pkg CgoFiles=$cgo_count 非零或异常"
        exit 1
    fi
    if [[ "$pkg" == assetry/internal/core/* ]]; then
        for imp in $imports; do
            if [[ "$imp" == "assetry/internal/core" ]]; then
                echo "R1 守卫失败：子包 $pkg 生产代码禁止反向依赖 assetry/internal/core"
                exit 1
            fi
        done
    fi
    if [[ "$pkg" == "assetry/internal/core/bridge" ]]; then
        for imp in $imports; do
            if [[ "$imp" == "assetry/internal/core" || "$imp" == assetry/internal/core/* ]]; then
                echo "R2 守卫失败：bridge 生产代码禁止依赖 $imp"
                exit 1
            fi
        done
    fi
    if [[ "$pkg" == "assetry/internal/core/ingest" ]]; then
        for imp in $imports $test_imports $xtest_imports; do
            if [[ "$imp" == "assetry/internal/core/schema" || "$imp" == assetry/internal/core/schema/* || "$imp" == *"sqlite"* ]]; then
                echo "R3 守卫失败：ingest 禁止依赖 $imp"
                exit 1
            fi
        done
    fi
    if [[ "$pkg" == "assetry/internal/core" || "$pkg" == assetry/internal/core/* ]]; then
        for imp in $imports $test_imports $xtest_imports; do
            if [[ "$imp" == *"mygo/ui"* || "$imp" == "assetry/internal/ui" || "$imp" == assetry/internal/ui/* ]]; then
                echo "R4 守卫失败：$pkg 禁止依赖 $imp"
                exit 1
            fi
        done
    fi
done < "$DEPS_FILE"
echo "守卫通过：R1-R5 子包依赖边界与零 CGO 校验全部通过"

echo "==> [守卫] R6 插件依赖边界与 iframe 安全守卫（017 M2）"
# R6：internal/plugin 只允许依赖标准库、core/model、core/appconfig、core/identity、
# core/libfs 与 mygo 根包；禁止 core 根包、facade、mygo/ui、sqlite 插件。
R6_PLUGIN_SEEN=0
while IFS='|' read -r pkg imports test_imports xtest_imports cgo_count; do
    if [[ "$pkg" == "assetry/internal/plugin" ]]; then
        R6_PLUGIN_SEEN=1
        for imp in $imports; do
            firstseg="${imp%%/*}"
            if [[ "$firstseg" != *.* ]]; then
                continue
            fi
            case "$imp" in
                assetry/internal/core/model|assetry/internal/core/appconfig|assetry/internal/core/identity|assetry/internal/core/libfs|github.com/egoist/mygo)
                    ;;
                *)
                    echo "R6 守卫失败：internal/plugin 禁止依赖 $imp（仅允许标准库、core/model、core/appconfig、core/identity、core/libfs、mygo 根包）"
                    exit 1
                    ;;
            esac
        done
    fi
done < "$DEPS_FILE"
if [[ "$R6_PLUGIN_SEEN" -ne 1 ]]; then
    echo "R6 守卫失败：缺少预期包 assetry/internal/plugin"
    exit 1
fi
echo "守卫通过：R6 internal/plugin 依赖边界校验通过"
# iframe 安全守卫：受信 Vue 主窗前端源码严禁出现 assetry-plugin:（插件页禁 iframe 嵌入主窗）。
IFRAME_HITS="$(grep -rn "assetry-plugin:" frontend/src 2>/dev/null || true)"
if [[ -n "$IFRAME_HITS" ]]; then
    echo "iframe 安全守卫失败：frontend/src 出现 assetry-plugin:（插件页严禁通过 iframe 嵌入受信主窗）："
    echo "$IFRAME_HITS"
    exit 1
fi
echo "守卫通过：frontend/src 不含 assetry-plugin:"

echo "==> [守卫] R7 截屏接管子包依赖边界守卫（017 M4）"
# R7：internal/core/capture 只允许依赖标准库、purego 与叶子子包 appconfig/libfs/model；
# 禁止 sqlite/schema/mygo/ui 与 core 根包（截屏状态机不得直连数据库或界面层）。
R7_CAPTURE_SEEN=0
while IFS='|' read -r pkg imports test_imports xtest_imports cgo_count; do
    if [[ "$pkg" == "assetry/internal/core/capture" ]]; then
        R7_CAPTURE_SEEN=1
        for imp in $imports; do
            firstseg="${imp%%/*}"
            if [[ "$firstseg" != *.* ]]; then
                continue
            fi
            case "$imp" in
                assetry/internal/core/appconfig|assetry/internal/core/libfs|assetry/internal/core/model|github.com/ebitengine/purego|github.com/ebitengine/purego/objc)
                    ;;
                *)
                    echo "R7 守卫失败：internal/core/capture 禁止依赖 $imp（仅允许标准库、purego、core/appconfig、core/libfs、core/model）"
                    exit 1
                    ;;
            esac
        done
    fi
done < "$DEPS_FILE"
if [[ "$R7_CAPTURE_SEEN" -ne 1 ]]; then
    echo "R7 守卫失败：缺少预期包 assetry/internal/core/capture"
    exit 1
fi
echo "守卫通过：R7 internal/core/capture 依赖边界校验通过"

echo "==> [守卫] 018 pace 叶子子包依赖边界守卫（M2）"
# pace：internal/core/pace 只允许依赖标准库与 purego（含 objc 子包）；
# 禁止 core 根包、mygo/ui 与任何业务子包（系统采样与策略必须保持纯叶子）。
PACE_SEEN=0
while IFS='|' read -r pkg imports test_imports xtest_imports cgo_count; do
    if [[ "$pkg" == "assetry/internal/core/pace" ]]; then
        PACE_SEEN=1
        for imp in $imports; do
            firstseg="${imp%%/*}"
            if [[ "$firstseg" != *.* ]]; then
                continue
            fi
            case "$imp" in
                github.com/ebitengine/purego|github.com/ebitengine/purego/objc)
                    ;;
                *)
                    echo "pace 守卫失败：internal/core/pace 禁止依赖 $imp（仅允许标准库、purego）"
                    exit 1
                    ;;
            esac
        done
    fi
done < "$DEPS_FILE"
if [[ "$PACE_SEEN" -ne 1 ]]; then
    echo "pace 守卫失败：缺少预期包 assetry/internal/core/pace"
    exit 1
fi
echo "守卫通过：018 pace 子包依赖边界校验通过"

echo "==> [守卫] 依赖白名单、零 Xcode 与敏感目录忽略守卫"
# Go 直接依赖白名单（新增第三方 Go 依赖须先征得用户同意并更新此处）：
GO_DIRECT_DEPS="$(awk '
  /^require \(/ { in_req=1; next }
  in_req && /^\)/ { in_req=0; next }
  in_req && $0 !~ /\/\/ indirect/ && $1 != "" { print $1 }
  /^require [^ (]/ && $0 !~ /\/\/ indirect/ { print $2 }
' go.mod | sort | paste -sd, -)"
if [[ "$GO_DIRECT_DEPS" != "github.com/ebitengine/purego,github.com/egoist/mygo" ]]; then
    echo "Go 直接依赖白名单守卫失败：仅允许 purego 与 mygo，实际 $GO_DIRECT_DEPS"
    exit 1
fi
# SwiftPM 零第三方依赖 + 禁 Xcode 工程/xcodebuild（本机无 Xcode.app）：
if grep -qE '\.package\(' ocr-helper/Package.swift; then
    echo "SwiftPM 依赖守卫失败：ocr-helper/Package.swift 不允许新增外部包依赖"
    exit 1
fi
if find . -maxdepth 4 -name '*.xcodeproj' -not -path './references/*' | grep -q .; then
    echo "Xcode 守卫失败：仓库中不允许存在 .xcodeproj 工程"
    exit 1
fi
if grep -rnE '(^|[^a-zA-Z0-9_-])xcodebuild([^a-zA-Z0-9_-]|$)' scripts cmd internal ocr-helper/Sources 2>/dev/null | grep -v 'scripts/verify.sh:'; then
    echo "Xcode 守卫失败：脚本与源码中严禁调用 xcodebuild"
    exit 1
fi
# 浏览器扩展保持纯原生零构建（无 npm 依赖）：
if [[ -e browser-extension/package.json || -d browser-extension/node_modules ]]; then
    echo "扩展零构建守卫失败：browser-extension/ 不允许引入 package.json 或 node_modules"
    exit 1
fi
# .gitignore 必须屏蔽密钥、外部参考仓与构建目录，且 Git 不得跟踪它们：
for pat in '^\.env$' '^\.env\.\*$' '^/references/$' '^/dist/$'; do
    if ! grep -qE "$pat" .gitignore; then
        echo ".gitignore 守卫失败：缺少规则 $pat"
        exit 1
    fi
done
TRACKED_FORBIDDEN="$({
    git ls-files | grep -E '(^|/)\.env(\.|$)' | grep -vE '(^|/)\.env\.example$' || true
    git ls-files | grep -E '^references/|\.xcodeproj/|(^|/)\.DS_Store$' || true
} | sort -u)"
if [[ -n "$TRACKED_FORBIDDEN" ]]; then
    echo "敏感/禁止目录追踪守卫失败：以下文件不得纳入 Git 追踪："
    echo "$TRACKED_FORBIDDEN"
    exit 1
fi
echo "守卫通过：Go/Swift/扩展依赖白名单、零 Xcode 与 .gitignore 追踪校验全部通过"

echo "==> [竞态] CGO_ENABLED=0 go test -race ./internal/core/... ./internal/facade/... ./internal/plugin/..."
CGO_ENABLED=0 go test -race ./internal/core/... ./internal/facade/... ./internal/plugin/...

