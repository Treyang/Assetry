#!/usr/bin/env bash
# assetry macOS 本地 .app 打包脚本（023）
# 能力：
#   1. 构建 Vue 3 前端产物（frontend/dist/）、纯 Go 主程序（CGO_ENABLED=0，零 selftest）、Swift release 版 assetry-ocr-helper；
#   2. 使用 macOS 原生 Swift CoreGraphics + sips + iconutil 生成高分 AppIcon.icns（零外部依赖）；
#   3. 组装标准 dist/Assetry.app（Contents/Info.plist + MacOS/assetry + MacOS/assetry-ocr-helper + Resources/AppIcon.icns、LICENSE.txt、ThirdPartyNotices.txt）；
#   4. 校验 Info.plist、零 selftest 隔离与本地 ad-hoc 签名（codesign --force --deep --sign -）；
#   5. 传入 --install 时安全替换安装到 /Applications/Assetry.app。
#
# 用法：
#   ./scripts/package-app.sh                 # 仅产出 dist/Assetry.app
#   ./scripts/package-app.sh --install       # 打包并安装到 /Applications/Assetry.app
#   ./scripts/package-app.sh --skip-build    # 跳过前端/Go/Swift 重编，仅重新组装已有产物

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

INSTALL=0
SKIP_BUILD=0
OUT_DIR="$ROOT/dist"
APP_NAME="Assetry.app"
BUNDLE_ID="dev.assetry.app"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --install)
      INSTALL=1
      shift
      ;;
    --skip-build)
      SKIP_BUILD=1
      shift
      ;;
    --output)
      OUT_DIR="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '2,15p' "$0"
      exit 0
      ;;
    *)
      echo "未知参数：$1" >&2
      exit 2
      ;;
  esac
done

for tool in go swift pnpm sips iconutil plutil codesign; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "错误：缺少必要工具 $tool" >&2
    exit 1
  fi
done

# 从 internal/core/store.go 提取单一事实源版本号（兼容单值或 AppName, AppVersion 并列声明）
APP_VERSION="$(sed -n 's/.*AppVersion[[:space:]]*=[[:space:]]*\("[^"]*",[[:space:]]*\)*"\([^"]*\)".*/\2/p' internal/core/store.go | head -n 1)"
if [[ -z "$APP_VERSION" ]]; then
  APP_VERSION="0.1.0-alpha"
fi
SHORT_VERSION="${APP_VERSION%%-*}"
BUILD_NUMBER="$(git rev-list --count HEAD 2>/dev/null || echo "1")"

echo "============================================================"
echo " assetry macOS .app 打包"
echo " 版本：$APP_VERSION (short=$SHORT_VERSION, build=$BUILD_NUMBER)"
echo " 目标：$OUT_DIR/$APP_NAME"
echo "============================================================"

if [[ "$SKIP_BUILD" -eq 0 ]]; then
  echo "==> [1/5] 构建前端静态产物 (frontend/dist)"
  pnpm --dir frontend build

  echo "==> [2/5] 编译纯 Go 主程序 (CGO_ENABLED=0，零 selftest)"
  mkdir -p "$ROOT/bin"
  CGO_ENABLED=0 go build -o "$ROOT/bin/assetry" ./cmd/assetry

  echo "==> [3/5] 编译 Swift OCR/缩略图/嵌入 Helper (release)"
  swift build --package-path "$ROOT/ocr-helper" -c release
fi

HELPER_BIN="$ROOT/ocr-helper/.build/release/assetry-ocr-helper"
if [[ ! -x "$HELPER_BIN" ]]; then
  HELPER_BIN="$ROOT/ocr-helper/.build/arm64-apple-macosx/release/assetry-ocr-helper"
fi
if [[ ! -x "$HELPER_BIN" ]]; then
  HELPER_BIN="$ROOT/ocr-helper/.build/x86_64-apple-macosx/release/assetry-ocr-helper"
fi
if [[ ! -x "$ROOT/bin/assetry" ]]; then
  echo "错误：未找到主程序二进制 $ROOT/bin/assetry" >&2
  exit 1
fi
if [[ ! -x "$HELPER_BIN" ]]; then
  echo "错误：未找到 Swift release Helper 二进制，请先去掉 --skip-build" >&2
  exit 1
fi

# 守卫：正式打包产物严禁包含 selftest 符号
if strings "$ROOT/bin/assetry" | grep -q "ASSETRY_TRASH_SELFTEST"; then
  echo "错误：检测到正式主程序包含测试专用 selftest 入口，中止打包！" >&2
  exit 1
fi

# 预热并定位当前 mygo 版本对应的原生 libSqlitecore.dylib（打包后 .app 严禁依赖缓存或网络下载）
"$ROOT/bin/assetry" --check >/dev/null
MYGO_DIR="$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)"
GOARCH_HOST="$(go env GOARCH)"
SQLITE_MANIFEST="$MYGO_DIR/plugins/sqlite/internal/sqlitecore/mygo-plugin.json"
SQLITE_SHA256="$(python3 - "$SQLITE_MANIFEST" "darwin-${GOARCH_HOST}" <<'PY'
import json, sys
manifest_path, target = sys.argv[1], sys.argv[2]
with open(manifest_path, "r", encoding="utf-8") as f:
    data = json.load(f)
for lib in data.get("libraries", []):
    if lib.get("name") == "Sqlitecore":
        entry = lib.get("files", {}).get(target)
        if entry and entry.get("sha256"):
            print(entry["sha256"])
            sys.exit(0)
sys.exit(1)
PY
)"
SQLITE_DYLIB="$HOME/Library/Caches/mygo/natives/${SQLITE_SHA256}/libSqlitecore.dylib"
if [[ ! -f "$SQLITE_DYLIB" ]]; then
  echo "错误：未在缓存中找到 libSqlitecore.dylib（期望路径：$SQLITE_DYLIB）" >&2
  exit 1
fi
ACTUAL_SHA256="$(shasum -a 256 "$SQLITE_DYLIB" | awk '{print $1}')"
if [[ "$ACTUAL_SHA256" != "$SQLITE_SHA256" ]]; then
  echo "错误：libSqlitecore.dylib 校验和不匹配（期望 $SQLITE_SHA256，实际 $ACTUAL_SHA256）" >&2
  exit 1
fi

echo "==> [4/5] 生成 AppIcon.icns 与组装 $APP_NAME"
STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/assetry-package.XXXXXX")"
trap 'rm -rf "$STAGE_DIR"' EXIT

ICONSET_DIR="$STAGE_DIR/AppIcon.iconset"
mkdir -p "$ICONSET_DIR"
BASE_PNG="$STAGE_DIR/icon_1024.png"

# 用系统自带 Swift CoreGraphics 直接矢量绘制 1024x1024 macOS 图标（还原 IconSvg.vue 品牌徽标）
swift - "$BASE_PNG" <<'SWIFT'
import AppKit
import CoreGraphics
import Foundation

let outPath = CommandLine.arguments[1]
let size = 1024
let colorSpace = CGColorSpaceCreateDeviceRGB()
guard let ctx = CGContext(
  data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
  space: colorSpace, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
) else {
  fputs("无法创建 CGContext\n", stderr)
  exit(1)
}

ctx.setAllowsAntialiasing(true)
ctx.setShouldAntialias(true)
ctx.interpolationQuality = .high

// macOS 标准 Dock 图标安全区（100px 留白，824x824 主体）
let inset: CGFloat = 100
let rect = CGRect(x: inset, y: inset, width: CGFloat(size) - inset * 2, height: CGFloat(size) - inset * 2)
let radius: CGFloat = 186
let squircle = CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)

// 外阴影（贴近 macOS 原生图标层次）
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -18), blur: 34, color: CGColor(red: 0, green: 0, blue: 0, alpha: 0.28))
ctx.addPath(squircle)
ctx.setFillColor(CGColor(red: 0.11, green: 0.11, blue: 0.105, alpha: 1.0))
ctx.fillPath()
ctx.restoreGState()

// 暖炭黑微渐变底色（呼应 assetry 刘海暖炭黑与 Pond 质感）
ctx.saveGState()
ctx.addPath(squircle)
ctx.clip()
let gradColors = [
  CGColor(red: 0.175, green: 0.17, blue: 0.16, alpha: 1.0),
  CGColor(red: 0.095, green: 0.095, blue: 0.09, alpha: 1.0),
] as CFArray
if let grad = CGGradient(colorsSpace: colorSpace, colors: gradColors, locations: [0.0, 1.0]) {
  ctx.drawLinearGradient(grad, start: CGPoint(x: 512, y: rect.maxY), end: CGPoint(x: 512, y: rect.minY), options: [])
}
// 顶部 10% 暖象牙内高光描边
ctx.addPath(CGPath(roundedRect: rect.insetBy(dx: 3, dy: 3), cornerWidth: radius - 3, cornerHeight: radius - 3, transform: nil))
ctx.setStrokeColor(CGColor(red: 0.97, green: 0.96, blue: 0.93, alpha: 0.14))
ctx.setLineWidth(6)
ctx.strokePath()
ctx.restoreGState()

// 映射 IconSvg.vue logo (viewBox 0..24，Y 轴翻转到 CoreGraphics 坐标系)
let glyphOrigin: CGFloat = 212
let glyphScale: CGFloat = 600.0 / 24.0
func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint {
  return CGPoint(x: glyphOrigin + x * glyphScale, y: CGFloat(size) - (glyphOrigin + y * glyphScale))
}

let ivory = CGColor(red: 0.969, green: 0.961, blue: 0.941, alpha: 0.96)
let amber = CGColor(red: 0.91, green: 0.615, blue: 0.295, alpha: 1.0)

// 1) 外圆角方框 <rect x="3.75" y="3.75" width="16.5" height="16.5" rx="4.5" />
let boxRect = CGRect(
  x: glyphOrigin + 3.75 * glyphScale,
  y: CGFloat(size) - (glyphOrigin + (3.75 + 16.5) * glyphScale),
  width: 16.5 * glyphScale,
  height: 16.5 * glyphScale
)
ctx.addPath(CGPath(roundedRect: boxRect, cornerWidth: 4.5 * glyphScale, cornerHeight: 4.5 * glyphScale, transform: nil))
ctx.setStrokeColor(ivory)
ctx.setLineWidth(1.65 * glyphScale)
ctx.setLineCap(.round)
ctx.setLineJoin(.round)
ctx.strokePath()

// 2) 中央拱门 <path d="M8.5 15.5V11a3.5 3.5 0 0 1 7 0v4.5" />
let arch = CGMutablePath()
arch.move(to: pt(8.5, 15.5))
arch.addLine(to: pt(8.5, 11.0))
arch.addArc(center: pt(12.0, 11.0), radius: 3.5 * glyphScale, startAngle: .pi, endAngle: 0, clockwise: true)
arch.addLine(to: pt(15.5, 15.5))
ctx.addPath(arch)
ctx.setStrokeColor(ivory)
ctx.setLineWidth(1.65 * glyphScale)
ctx.setLineCap(.round)
ctx.setLineJoin(.round)
ctx.strokePath()

// 3) 底部琥珀暖点 <circle cx="12" cy="16.2" r="1.4" />
let dotCenter = pt(12.0, 16.2)
let dotR = 1.65 * glyphScale
ctx.setFillColor(amber)
ctx.fillEllipse(in: CGRect(x: dotCenter.x - dotR, y: dotCenter.y - dotR, width: dotR * 2, height: dotR * 2))

guard let cgImage = ctx.makeImage() else {
  fputs("无法导出图标位图\n", stderr)
  exit(1)
}
let rep = NSBitmapImageRep(cgImage: cgImage)
guard let pngData = rep.representation(using: .png, properties: [:]) else {
  fputs("无法编码 PNG\n", stderr)
  exit(1)
}
try pngData.write(to: URL(fileURLWithPath: outPath))
SWIFT

for sz in 16 32 128 256 512; do
  sips -z "$sz" "$sz" "$BASE_PNG" --out "$ICONSET_DIR/icon_${sz}x${sz}.png" >/dev/null
  dbl=$((sz * 2))
  sips -z "$dbl" "$dbl" "$BASE_PNG" --out "$ICONSET_DIR/icon_${sz}x${sz}@2x.png" >/dev/null
done

STAGED_APP="$STAGE_DIR/$APP_NAME"
mkdir -p "$STAGED_APP/Contents/MacOS" "$STAGED_APP/Contents/Frameworks" "$STAGED_APP/Contents/Resources"
iconutil -c icns "$ICONSET_DIR" -o "$STAGED_APP/Contents/Resources/AppIcon.icns"

cp "$ROOT/bin/assetry" "$STAGED_APP/Contents/MacOS/assetry"
cp "$HELPER_BIN" "$STAGED_APP/Contents/MacOS/assetry-ocr-helper"
cp "$SQLITE_DYLIB" "$STAGED_APP/Contents/Frameworks/libSqlitecore.dylib"
cp "$ROOT/LICENSE" "$STAGED_APP/Contents/Resources/LICENSE.txt"
cp "$ROOT/NOTICE" "$STAGED_APP/Contents/Resources/ThirdPartyNotices.txt"
chmod 755 "$STAGED_APP/Contents/MacOS/assetry" "$STAGED_APP/Contents/MacOS/assetry-ocr-helper" "$STAGED_APP/Contents/Frameworks/libSqlitecore.dylib"

cat >"$STAGED_APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>assetry</string>
  <key>CFBundleExecutable</key>
  <string>assetry</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>${BUNDLE_ID}</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>assetry</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${SHORT_VERSION}</string>
  <key>CFBundleVersion</key>
  <string>${BUILD_NUMBER}</string>
  <key>LSApplicationCategoryType</key>
  <string>public.app-category.productivity</string>
  <key>LSMinimumSystemVersion</key>
  <string>15.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSPrincipalClass</key>
  <string>NSApplication</string>
  <key>NSSupportsAutomaticGraphicsSwitching</key>
  <true/>
</dict>
</plist>
PLIST

plutil -lint "$STAGED_APP/Contents/Info.plist" >/dev/null
cmp -s "$ROOT/LICENSE" "$STAGED_APP/Contents/Resources/LICENSE.txt"
cmp -s "$ROOT/NOTICE" "$STAGED_APP/Contents/Resources/ThirdPartyNotices.txt"

echo "==> [5/5] 本地 ad-hoc 签名并落位成品"
codesign --force --deep --sign - "$STAGED_APP"
codesign --verify --deep --strict "$STAGED_APP"

mkdir -p "$OUT_DIR"
FINAL_APP="$OUT_DIR/$APP_NAME"
rm -rf "$FINAL_APP"
ditto "$STAGED_APP" "$FINAL_APP"
codesign --verify --deep --strict "$FINAL_APP"

# 验证内嵌二进制健康自检与 Swift Helper 握手
"$FINAL_APP/Contents/MacOS/assetry" --check
PING_OUT="$(printf '{"id":"pack","op":"ping"}\n' | "$FINAL_APP/Contents/MacOS/assetry-ocr-helper" --serve)"
echo "$PING_OUT" | grep -q '"proto":2'
echo "$PING_OUT" | grep -q '"status":"ready"'
echo "  [OK] 成品自检通过：$FINAL_APP"

if [[ "$INSTALL" -eq 1 ]]; then
  TARGET_APP="/Applications/$APP_NAME"
  if pgrep -f "$TARGET_APP/Contents/MacOS/assetry" >/dev/null 2>&1; then
    echo "错误：检测到 $TARGET_APP 正在运行，请先退出后再执行 --install" >&2
    exit 1
  fi
  echo "==> 安装到 $TARGET_APP"
  rm -rf "$TARGET_APP"
  ditto "$FINAL_APP" "$TARGET_APP"
  codesign --verify --deep --strict "$TARGET_APP"
  echo "  [OK] 已安装并校验通过：$TARGET_APP"
fi

echo "============================================================"
echo " ✅ assetry .app 打包完成"
echo "============================================================"
