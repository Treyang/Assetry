//go:build darwin

package libfs

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
// 运行方式（带自测专用构建 tag）：
//
//	ASSETRY_TRASH_INTEGRATION=1 go test -count=1 -v -run TestS2RealSystemTrashPutBack ./internal/core/
//	ASSETRY_TRASH_INTEGRATION=1 ASSETRY_TRASH_INTEGRATION_BASE=/Volumes/Tree go test -count=1 -v -run TestS2RealSystemTrashPutBack ./internal/core/
//
// 探针目录根由 ASSETRY_TRASH_INTEGRATION_BASE 指定（默认系统临时目录），测试在其下用 os.MkdirTemp
// 建一次性子目录，跑完删除。只处理本测试自己创建的探针文件：按完整路径删除，
// 绝不清空或遍历用户废纸篓。
//
// 两段实测：
//  1. 移入：经子进程 `--trash-selftest`（测试专用构建）调用 mygo 的 TrashItemResult，取回系统返回的废纸篓路径；
//  2. 取回：在本进程内直接调用生产代码的 PutBack 把探针放回原路径，校验内容逐字节一致、
//     废纸篓里那一项已经不在、目标目录没有留下暂存残留。
func TestS2RealSystemTrashPutBack(t *testing.T) {
	if os.Getenv("ASSETRY_TRASH_INTEGRATION") != "1" {
		t.Skip("未设置 ASSETRY_TRASH_INTEGRATION=1，跳过真实系统废纸篓集成测试")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("定位仓库根目录失败: %v", err)
	}

	baseDir := os.Getenv("ASSETRY_TRASH_INTEGRATION_BASE")
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	baseInfo, err := os.Stat(baseDir)
	if err != nil {
		t.Fatalf("探针目录根不可用（%s）: %v", baseDir, err)
	}
	if !baseInfo.IsDir() {
		t.Fatalf("探针目录根不是目录: %s", baseDir)
	}
	workDir, err := os.MkdirTemp(baseDir, "assetry-trash-integration-*")
	if err != nil {
		t.Fatalf("在探针目录根 %s 下建一次性目录失败: %v", baseDir, err)
	}
	t.Logf("探针目录根: %s（一次性子目录 %s）", baseDir, workDir)
	t.Cleanup(func() {
		if rmErr := os.RemoveAll(workDir); rmErr != nil {
			t.Logf("清理一次性探针目录失败，请手动删除 %s：%v", workDir, rmErr)
		}
	})

	probeName := fmt.Sprintf("assetry-trash-probe-%d-%d.txt", os.Getpid(), time.Now().UnixNano())
	probePath := filepath.Join(workDir, probeName)
	payload := []byte("assetry 真实废纸篓探针\n放回后必须逐字节一致\n")
	if err := os.WriteFile(probePath, payload, 0o644); err != nil {
		t.Fatalf("创建探针文件失败: %v", err)
	}

	dsStorePath := trashDSStorePath(t)
	dsBefore := statDSStore(dsStorePath)

	// 1. 移入真实废纸篓：走测试专用构建（-tags assetry_selftest）的自测入口
	out := moveProbeIntoRealTrash(t, repoRoot, probePath)
	if out.TrashPath == "" {
		t.Fatalf("系统未返回废纸篓路径")
	}
	t.Logf("系统返回的真实废纸篓路径: %s", out.TrashPath)

	// 探针一旦进入废纸篓，本测试无论如何都要按完整路径把它清掉
	t.Cleanup(func() {
		if _, statErr := os.Stat(out.TrashPath); statErr != nil && !os.IsNotExist(statErr) {
			t.Logf("检查废纸篓内探针状态失败（stat 出错，仍将继续清理）: %v", statErr)
		}
		if rmErr := os.Remove(out.TrashPath); rmErr != nil && !os.IsNotExist(rmErr) {
			t.Logf("清理废纸篓探针失败，请手动删除 %s：%v", out.TrashPath, rmErr)
		}
	})

	if _, err := os.Stat(probePath); !os.IsNotExist(err) {
		t.Fatalf("探针文件仍在原路径，未真正移入废纸篓: %v", err)
	}
	info, err := os.Stat(out.TrashPath)
	if err != nil {
		t.Fatalf("废纸篓内探针文件不存在: %v", err)
	}
	if info.Size() != int64(len(payload)) {
		t.Fatalf("废纸篓内探针大小不符: got %d want %d", info.Size(), len(payload))
	}
	t.Logf("移入后：原路径已消失，废纸篓内探针 %d 字节", info.Size())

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

	// 尝试直接解析 ptbL/ptbN（macOS TCC 通常禁止读取 ~/.Trash/.DS_Store，被拒是预期结果，如实记录）
	putBack := inspectTrashPutBackRecords(t, probeName, workDir)
	if putBack.Found {
		t.Logf("ptb 标记已读到: 标记=%s 文件名命中=%v 原目录命中=%v", putBack.Marker, putBack.NameMatched, putBack.PathMatched)
	} else {
		t.Logf("未能读取 ~/.Trash/.DS_Store 内容（TCC 限制），ptbL/ptbN 只能人工确认")
	}

	// 2. 取回：直接走生产代码的 PutBack（与撤回同一条实现，纯文件系统操作，不需要应用主循环）
	if putErr := (SystemTrashService{}).PutBack(out.TrashPath, probePath); putErr != nil {
		// 如实记录现场：EPERM 必须连完整报错与执行进程一起落进证据里
		exe, exeErr := os.Executable()
		t.Logf("PutBack 原样报错: %v", putErr)
		t.Logf("执行进程：pid=%d exe=%s（exe 解析错误: %v）argv=%v", os.Getpid(), exe, exeErr, os.Args)
		if errors.Is(putErr, syscall.EPERM) {
			t.Logf("取回遇到 EPERM：报错文本 %q", putErr.Error())
		}
		t.Fatalf("生产代码 PutBack 未能把探针放回原处: %v（废纸篓路径: %s）", putErr, out.TrashPath)
	}

	// 3. 校验原路径内容逐字节一致
	restored, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatalf("放回后原路径不可读: %v", err)
	}
	if !bytes.Equal(restored, payload) {
		t.Fatalf("放回后内容不一致: got %q want %q", restored, payload)
	}
	t.Logf("放回后原路径内容逐字节一致（%d 字节）", len(restored))

	// 4. 校验废纸篓里那一项已经不在
	if _, statErr := os.Stat(out.TrashPath); !os.IsNotExist(statErr) {
		t.Fatalf("废纸篓内仍残留探针: %v（%s）", statErr, out.TrashPath)
	}
	t.Logf("废纸篓内探针已移除: %s", out.TrashPath)

	// 5. 目标目录不留放回暂存残留
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("读取探针目录失败: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".assetry-restore-") {
			t.Fatalf("目标目录留下放回暂存残留: %s", filepath.Join(workDir, entry.Name()))
		}
	}
	t.Logf("探针目录无暂存残留，剩余条目: %d", len(entries))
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
		t.Logf("读取 %s 失败：%s；原始报错: %v", dsStorePath, describeReadError(err), err)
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

// describeReadError 按真实错误类型说明文件读不到的原因：读不到 .DS_Store 通常是权限被拒
// （进程没有完全磁盘访问权限），不能一律写成「Finder 可能尚未写入」。
func describeReadError(err error) string {
	switch {
	case os.IsNotExist(err):
		return "文件不存在（Finder 尚未写入该废纸篓的 .DS_Store）"
	case os.IsPermission(err):
		return "权限被拒（macOS 隐私保护拦截；当前进程没有完全磁盘访问权限）"
	case errors.Is(err, syscall.EPERM):
		return "权限被拒（EPERM）"
	default:
		return "读取失败"
	}
}

// moveProbeIntoRealTrash 经测试专用构建（-tags assetry_selftest）的 --trash-selftest 入口
// 把探针文件移入真实废纸篓，返回自测输出（含系统给定的废纸篓内路径）。
func moveProbeIntoRealTrash(t *testing.T, repoRoot, probePath string) trashSelfTestOutput {
	t.Helper()
	cmd := exec.Command("go", "run", "-tags", "assetry_selftest", "./cmd/assetry", "--trash-selftest", probePath)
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
	return out
}

// TestS2RealSystemTrashCrossVolumePutBack 跨卷门控实测（默认跳过，必须显式设置两个环境变量才运行）：
// 探针放在内置盘的系统临时目录，经 `--trash-selftest` 移入真实废纸篓（启动卷），再用生产代码的
// PutBack 放回到 ASSETRY_TRASH_INTEGRATION_XVOL_BASE 指定卷上的目录，走 EXDEV 暂存复制分支。
//
// 运行方式：
//
//	ASSETRY_TRASH_INTEGRATION=1 ASSETRY_TRASH_INTEGRATION_XVOL_BASE=/Volumes/Tree \
//	  go test -count=1 -v -run TestS2RealSystemTrashCrossVolumePutBack ./internal/core/
//
// 断言四点：放回内容逐字节一致；废纸篓里那一项已经不在；目标目录里预置的用户文件原样保留；
// 目标目录里没有暂存残留。只处理本测试自己建的探针，按完整路径删除，绝不清空或遍历废纸篓。
func TestS2RealSystemTrashCrossVolumePutBack(t *testing.T) {
	if os.Getenv("ASSETRY_TRASH_INTEGRATION") != "1" {
		t.Skip("未设置 ASSETRY_TRASH_INTEGRATION=1，跳过真实系统废纸篓集成测试")
	}
	xvolBase := os.Getenv("ASSETRY_TRASH_INTEGRATION_XVOL_BASE")
	if xvolBase == "" {
		t.Skip("未设置 ASSETRY_TRASH_INTEGRATION_XVOL_BASE，跳过跨卷放回实测")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("定位仓库根目录失败: %v", err)
	}

	baseInfo, err := os.Stat(xvolBase)
	if err != nil {
		t.Fatalf("跨卷目标目录根不可用（%s）: %v", xvolBase, err)
	}
	if !baseInfo.IsDir() {
		t.Fatalf("跨卷目标目录根不是目录: %s", xvolBase)
	}

	// 探针放在内置盘的系统临时目录：与目标卷不同，PutBack 才会走 EXDEV 暂存复制分支
	sourceDir, err := os.MkdirTemp("", "assetry-xvol-source-*")
	if err != nil {
		t.Fatalf("在系统临时目录下建探针目录失败: %v", err)
	}
	t.Cleanup(func() {
		if rmErr := os.RemoveAll(sourceDir); rmErr != nil {
			t.Logf("清理内置盘探针目录失败，请手动删除 %s：%v", sourceDir, rmErr)
		}
	})
	targetDir, err := os.MkdirTemp(xvolBase, "assetry-xvol-target-*")
	if err != nil {
		t.Fatalf("在跨卷目标根 %s 下建一次性目录失败: %v", xvolBase, err)
	}
	t.Cleanup(func() {
		if rmErr := os.RemoveAll(targetDir); rmErr != nil {
			t.Logf("清理跨卷目标目录失败，请手动删除 %s：%v", targetDir, rmErr)
		}
	})
	t.Logf("内置盘探针目录: %s（目标卷目录 %s）", sourceDir, targetDir)

	probeName := fmt.Sprintf("assetry-xvol-probe-%d-%d.txt", os.Getpid(), time.Now().UnixNano())
	probePath := filepath.Join(sourceDir, probeName)
	payload := []byte("assetry 跨卷放回探针\n放回后必须逐字节一致\n")
	if err := os.WriteFile(probePath, payload, 0o644); err != nil {
		t.Fatalf("创建探针文件失败: %v", err)
	}

	// 目标目录预置一个匹配旧暂存命名规则（.<文件名>.assetry-restore-*.tmp）的用户文件：
	// 旧实现会在放回前把它当残留删掉，这里要求它原样保留。
	userFileName := "." + probeName + ".assetry-restore-user-notes.tmp"
	userContent := []byte("用户自己的批注文件，放回不得动它")
	if err := os.WriteFile(filepath.Join(targetDir, userFileName), userContent, 0o644); err != nil {
		t.Fatalf("创建预置用户文件失败: %v", err)
	}

	// 1. 移入真实废纸篓（启动卷）
	selfTest := moveProbeIntoRealTrash(t, repoRoot, probePath)
	trashPath := selfTest.TrashPath
	if trashPath == "" {
		t.Fatalf("系统未返回废纸篓路径，无法定位废纸篓内探针")
	}
	t.Logf("系统返回的真实废纸篓路径: %s", trashPath)
	t.Cleanup(func() {
		if rmErr := os.Remove(trashPath); rmErr != nil && !os.IsNotExist(rmErr) {
			t.Logf("清理废纸篓探针失败，请手动删除 %s：%v", trashPath, rmErr)
		}
	})

	if _, statErr := os.Stat(probePath); !os.IsNotExist(statErr) {
		t.Fatalf("探针文件仍在原路径，未真正移入废纸篓: %v", statErr)
	}
	trashInfo, err := os.Stat(trashPath)
	if err != nil {
		t.Fatalf("废纸篓内探针文件不存在: %v", err)
	}
	targetInfo, err := os.Stat(targetDir)
	if err != nil {
		t.Fatalf("读取跨卷目标目录失败: %v", err)
	}
	t.Logf("设备号：废纸篓内探针 %d，跨卷目标目录 %d（不同设备才证明走 EXDEV 暂存复制分支）",
		deviceOf(trashInfo), deviceOf(targetInfo))

	// 2. 取回：直接走生产代码的 PutBack
	dst := filepath.Join(targetDir, probeName)
	if putErr := (SystemTrashService{}).PutBack(trashPath, dst); putErr != nil {
		exe, exeErr := os.Executable()
		t.Logf("PutBack 原样报错: %v", putErr)
		t.Logf("执行进程：pid=%d exe=%s（exe 解析错误: %v）argv=%v", os.Getpid(), exe, exeErr, os.Args)
		if errors.Is(putErr, syscall.EPERM) {
			t.Logf("跨卷取回遇到 EPERM（macOS 隐私保护拦住打开废纸篓内的文件）：报错文本 %q", putErr.Error())
		}
		t.Fatalf("生产代码跨卷 PutBack 未能把探针放回目标目录: %v（废纸篓路径: %s）", putErr, trashPath)
	}

	// 断言 1：放回内容逐字节一致
	restored, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("放回后目标文件不可读: %v", err)
	}
	if !bytes.Equal(restored, payload) {
		t.Fatalf("跨卷放回内容不一致: got %q want %q", restored, payload)
	}
	t.Logf("跨卷放回后内容逐字节一致（%d 字节）", len(restored))

	// 断言 2：废纸篓里那一项已经不在
	if _, statErr := os.Stat(trashPath); !os.IsNotExist(statErr) {
		t.Fatalf("废纸篓内仍残留探针: %v（%s）", statErr, trashPath)
	}
	t.Logf("废纸篓内探针已移除: %s", trashPath)

	// 断言 3：预置的用户文件原样保留
	keptUserContent, err := os.ReadFile(filepath.Join(targetDir, userFileName))
	if err != nil {
		t.Fatalf("预置的用户文件被删除或读不到: %v", err)
	}
	if !bytes.Equal(keptUserContent, userContent) {
		t.Fatalf("预置的用户文件内容被改动: got %q want %q", keptUserContent, userContent)
	}
	t.Logf("预置用户文件原样保留: %s", userFileName)

	// 断言 4：目标目录没有暂存残留
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatalf("读取跨卷目标目录失败: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != probeName && entry.Name() != userFileName {
			t.Fatalf("目标目录多出意外条目（可能是暂存残留）: %s", filepath.Join(targetDir, entry.Name()))
		}
	}
	t.Logf("跨卷目标目录无暂存残留，剩余条目: %d", len(entries))

	// 探针源目录也已清空
	if leftover, readErr := os.ReadDir(sourceDir); readErr != nil {
		t.Fatalf("读取内置盘探针目录失败: %v", readErr)
	} else if len(leftover) != 0 {
		t.Fatalf("内置盘探针目录残留 %d 个条目", len(leftover))
	}
}

// deviceOf 读取路径所在设备号（用于确认跨卷）；拿不到时返回 0。
func deviceOf(info os.FileInfo) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev)
	}
	return 0
}
