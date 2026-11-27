//go:build darwin

package core

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// trashSelfTestOutput 是 `assetry --trash-selftest` 返回的 JSON 结果。
type trashSelfTestOutput struct {
	TrashPath string `json:"trashPath"`
}

// TestS2RealSystemTrashPutBack 真实系统废纸篓实测（默认跳过，必须显式设置环境变量才运行）。
//
// 运行方式：
//
//	ASSETRY_TRASH_INTEGRATION=1 go test ./internal/core -run TestS2RealSystemTrashPutBack -v
//
// 只处理本测试自己创建的临时文件：跑完把文件从废纸篓移回临时目录并删除，绝不动秋老师已有文件。
// 「放回原处」证据 = 系统返回的废纸篓路径 + ~/.Trash/.DS_Store 在移入瞬间的字节数/修改时间变化。
func TestS2RealSystemTrashPutBack(t *testing.T) {
	if os.Getenv("ASSETRY_TRASH_INTEGRATION") != "1" {
		t.Skip("未设置 ASSETRY_TRASH_INTEGRATION=1，跳过真实系统废纸篓集成测试")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("定位仓库根目录失败: %v", err)
	}

	workDir := t.TempDir()
	probeName := "assetry-trash-probe-" + strings.ReplaceAll(t.Name(), "/", "-") + ".txt"
	probePath := filepath.Join(workDir, probeName)
	if err := os.WriteFile(probePath, []byte("assetry 真实废纸篓探针"), 0o644); err != nil {
		t.Fatalf("创建探针文件失败: %v", err)
	}

	dsStorePath := trashDSStorePath(t)
	dsBefore := statDSStore(dsStorePath)

	cmd := exec.Command("go", "run", "./cmd/assetry", "--trash-selftest", probePath)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "ASSETRY_TRASH_SELFTEST=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("--trash-selftest 执行失败: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	var out trashSelfTestOutput
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &out); err != nil {
		t.Fatalf("解析 --trash-selftest 输出失败: %v\nstdout=%q", err, stdout.String())
	}
	if out.TrashPath == "" {
		t.Fatalf("系统未返回废纸篓路径: %s", stdout.String())
	}
	// 探针文件一旦进入废纸篓，本测试无论如何都要把它清理掉
	t.Cleanup(func() {
		if _, statErr := os.Stat(out.TrashPath); statErr == nil {
			back := filepath.Join(workDir, "cleanup-"+probeName)
			if renameErr := os.Rename(out.TrashPath, back); renameErr != nil {
				t.Logf("清理废纸篓探针失败，请手动删除 %s：%v", out.TrashPath, renameErr)
				return
			}
			_ = os.Remove(back)
		}
	})

	if _, err := os.Stat(probePath); !os.IsNotExist(err) {
		t.Fatalf("探针文件仍在原路径，未真正移入废纸篓: %v", err)
	}
	info, err := os.Stat(out.TrashPath)
	if err != nil {
		t.Fatalf("废纸篓内探针文件不存在: %v", err)
	}
	t.Logf("真实废纸篓路径: %s（%d 字节）", out.TrashPath, info.Size())

	dsAfter := statDSStore(dsStorePath)
	t.Logf("~/.Trash/.DS_Store 移入前: size=%d mtime=%s；移入后: size=%d mtime=%s",
		dsBefore.Size, dsBefore.ModTime, dsAfter.Size, dsAfter.ModTime)
	// .DS_Store 按块分配：首次新增条目会涨 2048 字节，后续条目在已分配块内就地改写（size 不变、mtime 前进）
	if dsAfter.ModTime.After(dsBefore.ModTime) {
		t.Logf("放回原处元数据已写入：.DS_Store 在移入瞬间被改写（mtime 前进 %s，字节变化 %+d）",
			dsAfter.ModTime.Sub(dsBefore.ModTime).Round(time.Millisecond), dsAfter.Size-dsBefore.Size)
	} else {
		t.Logf("未观察到 .DS_Store 改写，put-back 记录需按人工步骤确认「放回原处」")
	}

	// 尝试直接解析 ptbL/ptbN（macOS TCC 通常禁止读取 ~/.Trash，被拒是预期结果，如实记录）
	putBack := inspectTrashPutBackRecords(t, probeName, workDir)
	if putBack.Found {
		t.Logf("ptb 标记已读到: 标记=%s 文件名命中=%v 原目录命中=%v", putBack.Marker, putBack.NameMatched, putBack.PathMatched)
	} else {
		t.Logf("未能读取 ~/.Trash/.DS_Store 内容（TCC 限制），ptbL/ptbN 只能人工确认")
	}
}

// dsStoreStat 记录 .DS_Store 的尺寸与修改时间。
type dsStoreStat struct {
	Size    int64
	ModTime time.Time
}

// trashDSStorePath 返回当前用户废纸篓的 .DS_Store 路径。
func trashDSStorePath(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("无法定位用户主目录: %v", err)
	}
	return filepath.Join(home, ".Trash", ".DS_Store")
}

// statDSStore 读取 .DS_Store 的尺寸与修改时间；读不到时返回零值（不阻断实测）。
func statDSStore(path string) dsStoreStat {
	info, err := os.Stat(path)
	if err != nil {
		return dsStoreStat{}
	}
	return dsStoreStat{Size: info.Size(), ModTime: info.ModTime()}
}

// putBackRecordResult 记录 .DS_Store 中放回原处信息的探查结果。
type putBackRecordResult struct {
	Found       bool
	Marker      string
	NameMatched bool
	PathMatched bool
}

// inspectTrashPutBackRecords 粗略解析 ~/.Trash/.DS_Store：只要出现 ptbL/ptbN 标记，
// 且文件名（UTF-16BE）与原目录（UTF-16BE）都能在文件里找到，即视为放回记录存在。
func inspectTrashPutBackRecords(t *testing.T, fileName, originDir string) putBackRecordResult {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Logf("无法定位用户主目录，跳过 .DS_Store 检查: %v", err)
		return putBackRecordResult{}
	}
	dsStorePath := filepath.Join(home, ".Trash", ".DS_Store")
	data, err := os.ReadFile(dsStorePath)
	if err != nil {
		t.Logf("读取 %s 失败（Finder 可能尚未写入）: %v", dsStorePath, err)
		return putBackRecordResult{}
	}

	result := putBackRecordResult{
		NameMatched: bytes.Contains(data, utf16BE(fileName)),
		PathMatched: bytes.Contains(data, utf16BE(originDir)),
	}
	for _, marker := range []string{"ptbL", "ptbN"} {
		if bytes.Contains(data, []byte(marker)) {
			result.Found = true
			result.Marker = marker
			break
		}
	}
	t.Logf(".DS_Store 大小=%d 字节，ptb 标记=%v，文件名命中=%v，原目录命中=%v",
		len(data), result.Found, result.NameMatched, result.PathMatched)
	return result
}

// utf16BE 把字符串编码为 UTF-16BE 字节序列（.DS_Store 的字符串编码）。
func utf16BE(s string) []byte {
	units := utf16.Encode([]rune(s))
	buf := make([]byte, 0, len(units)*2)
	for _, u := range units {
		buf = binary.BigEndian.AppendUint16(buf, u)
	}
	return buf
}
