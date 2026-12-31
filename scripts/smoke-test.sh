#!/usr/bin/env bash
# assetry 022 隔离冒烟测试脚本（双层验证：无头端到端集成 + 隔离 HOME 实机 macOS GUI 冒烟）
# 安全红线：绝不读写用户真实 ~/assetry/，绝不修改宿主机 com.apple.screencapture 偏好（前后逐字节比对）。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin:$PATH"
cd "$ROOT_DIR"

KEEP_ARTIFACTS="${ASSETRY_SMOKE_KEEP_ARTIFACTS:-0}"
ARTIFACT_DIR="${ASSETRY_SMOKE_ARTIFACT_DIR:-/tmp/assetry-smoke-artifacts}"
SKIP_GUI="${ASSETRY_SMOKE_SKIP_GUI:-0}"

SANDBOX_HOME="$(mktemp -d "${TMPDIR:-/tmp}/assetry-smoke-home.XXXXXX")"
APP_PID=""
HOST_SC_BEFORE="$(mktemp "${TMPDIR:-/tmp}/assetry-sc-before.XXXXXX")"
HOST_SC_AFTER="$(mktemp "${TMPDIR:-/tmp}/assetry-sc-after.XXXXXX")"

snapshot_screencapture() {
    local out="$1"
    defaults export com.apple.screencapture - >"$out" 2>/dev/null || printf '' >"$out"
}

cleanup() {
    local exit_code=$?
    if [[ -n "$APP_PID" ]] && kill -0 "$APP_PID" 2>/dev/null; then
        kill -TERM "$APP_PID" 2>/dev/null || true
        for _ in $(seq 1 25); do
            kill -0 "$APP_PID" 2>/dev/null || break
            sleep 0.2
        done
        if kill -0 "$APP_PID" 2>/dev/null; then
            kill -KILL "$APP_PID" 2>/dev/null || true
        fi
    fi
    rm -f "$HOST_SC_BEFORE" "$HOST_SC_AFTER"
    if [[ "$KEEP_ARTIFACTS" != "1" ]]; then
        rm -rf "$SANDBOX_HOME"
    else
        echo "ℹ️  已保留隔离沙盒目录：$SANDBOX_HOME"
    fi
    exit "$exit_code"
}
trap cleanup EXIT

snapshot_screencapture "$HOST_SC_BEFORE"
mkdir -p "$ARTIFACT_DIR"

echo "============================================================"
echo " assetry 022 隔离冒烟测试"
echo " 隔离 HOME：$SANDBOX_HOME"
echo " 产物目录：$ARTIFACT_DIR"
echo "============================================================"

echo "==> [Phase 1/5] 构建最新二进制与 Swift Helper"
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry
if [[ ! -x "$ROOT_DIR/ocr-helper/.build/debug/assetry-ocr-helper" ]]; then
    (cd ocr-helper && swift build)
fi
HELPER_BIN="$ROOT_DIR/ocr-helper/.build/debug/assetry-ocr-helper"
test -x "$HELPER_BIN"

echo "==> [Phase 2/5] 无头 CLI & Swift Helper 协议冒烟"
./bin/assetry --check
HOME="$SANDBOX_HOME" ./bin/assetry --restore-screencapture
"$HELPER_BIN" --check
PING_OUT="$(printf '{"op":"ping","id":1}\n' | "$HELPER_BIN" --serve)"
grep -q '"proto":2' <<<"$PING_OUT"
grep -q '"text":"pong"' <<<"$PING_OUT"
echo "  [OK] CLI --check / --restore-screencapture / Swift --serve ping 握手通过"

echo "==> [Phase 3/5] 022 核心集成、高优池、聚焦降噪与零依赖前端回归"
CGO_ENABLED=0 go test -race -v -run 'TestSmoke022EndToEndRefactoredStack|TestFocusScanSkipsWatchedMountsAndFallsBack' ./internal/ui/...
CGO_ENABLED=0 go test -race -v -run 'TestPoolHighPriority' ./internal/core/ocrhelper/...
node --test test/frontend/composables.test.ts test/frontend/components-sfc.test.ts
echo "  [OK] Go 端到端集成 + 高优车道 + 聚焦降噪 + 前端 Composable/SFC 冒烟全部通过"

if [[ "$SKIP_GUI" == "1" ]]; then
    echo "==> [Phase 4/5] 已按 ASSETRY_SMOKE_SKIP_GUI=1 跳过实机 GUI 冒烟"
else
    echo "==> [Phase 4/5] 隔离 HOME 实机 macOS GUI 冒烟（cua-driver）"
    if ! command -v cua-driver >/dev/null 2>&1; then
        echo "错误：未找到 cua-driver，无法执行实机 GUI 冒烟"
        exit 1
    fi

    # 1. 在隔离 HOME 下准备真实可见数据目录与测试素材（PNG + Markdown + HTML）
    INBOX_DIR="$SANDBOX_HOME/assetry/files"
    mkdir -p "$INBOX_DIR"
    python3 - "$INBOX_DIR" <<'PY'
import struct, zlib, sys
from pathlib import Path

def write_png(path: Path, w: int, h: int, rgb):
    raw = b"".join(b"\x00" + bytes(rgb) * w for _ in range(h))
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)
    ihdr = struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
    path.write_bytes(png)

root = Path(sys.argv[1])
write_png(root / "smoke-ocean.png", 320, 240, (36, 114, 198))
write_png(root / "smoke-amber.png", 240, 320, (214, 138, 42))
write_png(root / "smoke-forest.png", 280, 280, (46, 148, 92))
(root / "smoke-guide.md").write_text("# 冒烟测试指南\n\n这是 022 重构后的真实桌面冒烟笔记。\n", encoding="utf-8")
(root / "smoke-card.html").write_text("<!doctype html><html><body style='background:#181818;color:#fff;font-family:sans-serif;padding:20px'><h2>Smoke HTML</h2></body></html>", encoding="utf-8")
PY

    # 2. 启动隔离实例（关闭自动截屏接管，绑定独立桥接端口，收集运行日志）
    SMOKE_PORT=41645
    APP_LOG="$ARTIFACT_DIR/assetry-smoke.log"
    HOME="$SANDBOX_HOME" \
    ASSETRY_OCR_HELPER="$HELPER_BIN" \
    ASSETRY_BRIDGE_PORT="$SMOKE_PORT" \
        ASSETRY_ALLOW_MULTI_INSTANCE=1 \
        ./bin/assetry >"$APP_LOG" 2>&1 &
    APP_PID=$!

    # 等待本地桥接健康端点响应 HTTP 200
    BRIDGE_READY=0
    for _ in $(seq 1 40); do
        if ! kill -0 "$APP_PID" 2>/dev/null; then
            echo "错误：assetry 进程提前退出，日志如下："
            cat "$APP_LOG"
            exit 1
        fi
        if curl -sf "http://127.0.0.1:${SMOKE_PORT}/v1/health" >/dev/null 2>&1; then
            BRIDGE_READY=1
            break
        fi
        sleep 0.25
    done
    if [[ "$BRIDGE_READY" != "1" ]]; then
        echo "错误：等待本地桥接 /v1/health 超时，日志如下："
        cat "$APP_LOG"
        exit 1
    fi
    HEALTH_JSON="$(curl -sf "http://127.0.0.1:${SMOKE_PORT}/v1/health")"
    echo "  [OK] 本地桥接就绪 (port=$SMOKE_PORT): $HEALTH_JSON"

    # 3. 通过 Python + cua-driver 验证真实主窗/刘海窗几何、Vue 无障碍树、切页/搜索/选卡/外部修改
    python3 - "$APP_PID" "$INBOX_DIR" "$ARTIFACT_DIR" <<'PY'
import json, subprocess, sys, time
from pathlib import Path

pid = int(sys.argv[1])
inbox_dir = Path(sys.argv[2])
artifact_dir = Path(sys.argv[3])

def cua(tool: str, args: dict):
    cmd = ["cua-driver", "call", tool, json.dumps(args, ensure_ascii=False)]
    proc = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        raise RuntimeError(f"cua-driver {tool} 失败 (rc={proc.returncode}): {proc.stderr or proc.stdout}")
    return json.loads(proc.stdout)

# 等待主窗出现
main_win = None
notch_win = None
for _ in range(30):
    lw = cua("list_windows", {})
    wins = [w for w in lw.get("windows", []) if w.get("pid") == pid]
    for w in wins:
        b = w.get("bounds") or {}
        if w.get("title") == "assetry-notch":
            notch_win = w
        elif b.get("width", 0) >= 600 and b.get("height", 0) >= 400:
            main_win = w
    if main_win:
        break
    time.sleep(0.25)

if not main_win:
    raise RuntimeError(f"未发现 pid={pid} 的主窗口")

wid = main_win["window_id"]
print(f"  [OK] 主窗口已启动: window_id={wid}, bounds={main_win['bounds']}")
if notch_win:
    print(f"  [OK] 顶部刘海窗口已启动: window_id={notch_win['window_id']}, bounds={notch_win['bounds']}")

session_name = f"assetry-smoke-{pid}"
cua("start_session", {"session": session_name})

try:
    def observe(name: str, save_shot: bool = False):
        args = {
            "session": session_name,
            "pid": pid,
            "window_id": wid,
            "tree_format": "elements",
            "include_screenshot": save_shot,
        }
        shot_path = artifact_dir / f"shot-{name}.png"
        if save_shot:
            args["screenshot_out_file"] = str(shot_path)
        st = cua("get_window_state", args)
        (artifact_dir / f"state-{name}.json").write_text(json.dumps(st, ensure_ascii=False, indent=2), encoding="utf-8")
        elems = st.get("elements") or []
        return st, elems, (shot_path if save_shot and shot_path.exists() else None)

    def find_elem(elems, *, text_sub=None, role_sub=None, exact_label=None):
        for e in elems:
            role = str(e.get("role") or "").lower()
            label = str(e.get("label") or "")
            value = str(e.get("value") or "")
            combined = f"{label} {value}".strip()
            if role_sub and role_sub.lower() not in role:
                continue
            if exact_label is not None and label != exact_label:
                continue
            if text_sub and text_sub not in combined:
                continue
            if e.get("element_token"):
                return e
        return None

    def click_elem(e):
        cua("click", {"session": session_name, "element_token": e["element_token"]})

    # 等 Vue 首屏渲染完成（侧栏与资产树进 AX 树）
    st0, elems0, shot0 = None, [], None
    for _ in range(20):
        st0, elems0, _ = observe("01-initial", save_shot=False)
        if find_elem(elems0, exact_label="全部") and find_elem(elems0, text_sub="全部"):
            break
        time.sleep(0.3)

    all_btn = find_elem(elems0, exact_label="全部")
    if not all_btn:
        raise RuntimeError(f"首屏 AX 树未渲染出侧栏「全部」入口（共 {len(elems0)} 个元素），请查看 {artifact_dir / 'state-01-initial.json'}")
    st0, elems0, shot0 = observe("01-initial", save_shot=True)
    all_btn = find_elem(elems0, exact_label="全部")
    inbox_tree = find_elem(elems0, text_sub="全部 5")
    print(f"  [OK] Vue 3 主窗首屏已渲染（元素数={len(elems0)}，全部5项命中={bool(inbox_tree)}，截图={shot0}）")

    # 动作 1：点击「全部」切换到瀑布流画廊
    click_elem(all_btn)
    time.sleep(0.9)

    st1, elems1, shot1 = observe("02-all-gallery", save_shot=True)
    gallery_node = find_elem(elems1, exact_label="资产画廊") or find_elem(elems1, role_sub="table")
    count_five = find_elem(elems1, exact_label="5")
    if not gallery_node or not count_five:
        raise RuntimeError(f"切到「全部」后未看到资产画廊或 5 条计数（元素数={len(elems1)}），请查看 {artifact_dir / 'state-02-all-gallery.json'}")
    print(f"  [OK] 切到「全部」成功，资产画廊已渲染 5 张冒烟卡片（截图={shot1}）")

    # 动作 2：点击画廊首张卡片（基于 AXTable 资产画廊真实像素框左上角偏移），验证右侧检查器弹出
    gf = gallery_node.get("screenshot_frame") or {"x": 240, "y": 130, "w": 860, "h": 580}
    cua("click", {
        "session": session_name,
        "target": {"kind": "window", "pid": pid, "window_id": wid},
        "x": gf["x"] + 120,
        "y": gf["y"] + 120,
    })
    time.sleep(0.8)

    st2, elems2, shot2 = observe("03-inspector-open", save_shot=True)
    has_inspector = bool(
        find_elem(elems2, text_sub="复制路径")
        or find_elem(elems2, text_sub="关闭详情")
        or find_elem(elems2, text_sub="移入废纸篓")
        or find_elem(elems2, text_sub="添加标签")
        or find_elem(elems2, text_sub="smoke-ocean")
    )
    if not has_inspector:
        raise RuntimeError(f"点击画廊卡片后未检测到右侧检查器控件，请查看 {artifact_dir / 'state-03-inspector-open.json'}")
    print(f"  [OK] 点击卡片后右侧检查器已正常展开（元素数={len(elems2)}，截图={shot2}）")

    # 动作 3：关闭检查器恢复宽工具栏（强制刷新截图帧以同步最新坐标），聚焦搜索框并验证过滤结果从 5 变为 1
    close_insp = find_elem(elems2, exact_label="关闭检查器")
    if close_insp:
        click_elem(close_insp)
        time.sleep(0.5)
        st2, elems2, _ = observe("03b-inspector-closed", save_shot=True)

    search_node = find_elem(elems2, role_sub="textfield", text_sub="搜索") or find_elem(elems2, role_sub="textfield")
    if not search_node:
        raise RuntimeError("未定位到顶栏搜索输入框")
    sf = search_node.get("screenshot_frame")
    cua("bring_to_front", {"session": session_name, "pid": pid, "window_id": wid})
    time.sleep(0.25)
    if sf:
        cua("click", {
            "session": session_name,
            "target": {"kind": "window", "pid": pid, "window_id": wid},
            "x": sf["x"] + sf["w"] / 2,
            "y": sf["y"] + sf["h"] / 2,
            "delivery_mode": "foreground",
        })
        time.sleep(0.25)
    cua("type_text", {
        "session": session_name,
        "target": {"kind": "window", "pid": pid, "window_id": wid},
        "text": "smoke-ocean",
        "delivery_mode": "foreground",
    })
    cua("press_key", {
        "session": session_name,
        "target": {"kind": "window", "pid": pid, "window_id": wid},
        "key": "Return",
        "delivery_mode": "foreground",
    })
    time.sleep(0.9)
    st3, elems3, shot3 = observe("04-search", save_shot=True)
    search_after = find_elem(elems3, role_sub="textfield", text_sub="搜索") or find_elem(elems3, role_sub="textfield")
    png_one = find_elem(elems3, exact_label="PNG 1")
    clear_btn = find_elem(elems3, exact_label="清空筛选")
    if not (search_after and "smoke-ocean" in str(search_after.get("value") or "") and (png_one or clear_btn)):
        raise RuntimeError(f"搜索 smoke-ocean 后未见到过滤结果与格式计数（search={search_after}, png_one={bool(png_one)}, clear_btn={bool(clear_btn)}），请查看 {artifact_dir / 'state-04-search.json'}")
    print(f"  [OK] 搜索框输入 smoke-ocean 并命中过滤（PNG 1={bool(png_one)}，清空筛选={bool(clear_btn)}，截图={shot3}）")

    # 动作 4：切到「待整理」验证多视图切换无崩溃
    triage_btn = find_elem(elems3, exact_label="待整理")
    if triage_btn:
        click_elem(triage_btn)
        time.sleep(0.6)
        _, elems_triage, shot_triage = observe("05-triage", save_shot=True)
        if len(elems_triage) < 10:
            raise RuntimeError("切到「待整理」后页面元素异常缺失")
        print(f"  [OK] 切到「待整理」视图正常渲染（元素数={len(elems_triage)}，截图={shot_triage}）")

    # 动作 5：外部修改「全部」（files/）里的 Markdown，确认运行态稳定不崩溃
    (inbox_dir / "smoke-guide.md").write_text("# 冒烟测试指南\n\n已由外部脚本实时修改。\n", encoding="utf-8")
    time.sleep(1.0)
    _, elems_final, _ = observe("06-after-external-edit", save_shot=False)
    if len(elems_final) < 10:
        raise RuntimeError("外部改文件后窗口 AX 树异常缺失")
    print(f"  [OK] 外部改文件后主窗运行稳定，无崩溃（元素数={len(elems_final)}）")
finally:
    try:
        cua("end_session", {"session": session_name})
    except Exception:
        pass
PY

    # 4. 优雅退出并检查日志、数据库完整性与零孤儿进程
    kill -TERM "$APP_PID"
    EXITED=0
    for _ in $(seq 1 25); do
        if ! kill -0 "$APP_PID" 2>/dev/null; then
            EXITED=1
            break
        fi
        sleep 0.2
    done
    if [[ "$EXITED" != "1" ]]; then
        echo "错误：assetry 未在 5 秒内响应 SIGTERM 退出"
        exit 1
    fi
    APP_PID=""
    if grep -E 'panic:|fatal error:|DATA RACE' "$APP_LOG" >/dev/null 2>&1; then
        echo "错误：运行日志检测到 panic/fatal/race："
        cat "$APP_LOG"
        exit 1
    fi
    HUB_DB="$SANDBOX_HOME/assetry/.assetry/hub.sqlite"
    test -f "$HUB_DB"
    QC="$(sqlite3 "$HUB_DB" 'PRAGMA quick_check;')"
    if [[ "$QC" != "ok" ]]; then
        echo "错误：隔离库 hub.sqlite quick_check 失败：$QC"
        exit 1
    fi
    ITEM_CNT="$(sqlite3 "$HUB_DB" 'SELECT COUNT(*) FROM items WHERE deleted_at IS NULL;')"
    echo "  [OK] 优雅退出成功，hub.sqlite quick_check=ok，已入库条目=${ITEM_CNT}，日志零 panic"
fi

echo "==> [Phase 5/5] 宿主机零污染核验（com.apple.screencapture 前后逐字节一致）"
snapshot_screencapture "$HOST_SC_AFTER"
if ! cmp -s "$HOST_SC_BEFORE" "$HOST_SC_AFTER"; then
    echo "错误：宿主机 com.apple.screencapture 在冒烟前后发生变化！"
    exit 1
fi
echo "  [OK] 宿主机 com.apple.screencapture 前后逐字节一致，零污染"
echo "============================================================"
echo " ✅ assetry 022 隔离冒烟测试全部通过"
echo "============================================================"
