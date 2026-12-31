package facade

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

// MARK: - 测试替身

// samplePNG 是一张合法的 1x1 透明 PNG（用于媒体协议与生图元数据单测）。
var samplePNG = mustDecodeBase64("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AAAwAB/AF/1w1WAAAAAElFTkSuQmCC")

func mustDecodeBase64(s string) []byte {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return raw
}

// mainJob 是一次主线程投递：done 在闭包真正执行完后关闭。
type mainJob struct {
	fn   func()
	done chan struct{}
}

// mainRunner 是单测专用的单线程事件循环：所有投递的闭包在同一个 goroutine 上串行执行。
type mainRunner struct {
	jobs             chan mainJob
	executed         atomic.Int64
	serialViolations atomic.Int64
	active           atomic.Int32
}

func newMainRunner() *mainRunner {
	r := &mainRunner{jobs: make(chan mainJob)}
	go func() {
		for job := range r.jobs {
			if !r.active.CompareAndSwap(0, 1) {
				// 同一个闭包被并发执行：说明有调用绕过主线程排队
				r.serialViolations.Add(1)
			}
			job.fn()
			r.active.Store(0)
			r.executed.Add(1)
			close(job.done)
		}
	}()
	return r
}

// runOnMain 与 mygo.RunOnMain 语义一致：投递后阻塞到闭包执行完。
func (r *mainRunner) runOnMain(fn func()) {
	done := make(chan struct{})
	r.jobs <- mainJob{fn: fn, done: done}
	<-done
}

// gatedRunner 是可开关的单线程事件循环：闸门关闭时闭包排队不执行，用来验证「方法确实走了主线程投递」。
type gatedRunner struct {
	jobs chan mainJob
	mu   sync.Mutex
	hold chan struct{}
}

func newGatedRunner() *gatedRunner {
	r := &gatedRunner{jobs: make(chan mainJob), hold: make(chan struct{})}
	go func() {
		for job := range r.jobs {
			r.mu.Lock()
			hold := r.hold
			r.mu.Unlock()
			<-hold
			job.fn()
			close(job.done)
		}
	}()
	return r
}

// runOnMain 与 mygo.RunOnMain 语义一致：投递后阻塞到闭包执行完。
func (r *gatedRunner) runOnMain(fn func()) {
	done := make(chan struct{})
	r.jobs <- mainJob{fn: fn, done: done}
	<-done
}

// resetGate 为下一次投递换上一道新闸门并返回它的开口通道。
func (r *gatedRunner) resetGate() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hold = make(chan struct{})
	return r.hold
}

// tempTrashService 是单测废纸篓替身：绝不触碰用户真实废纸篓。
type tempTrashService struct {
	root string
}

func (s *tempTrashService) MoveToTrash(path string) (string, error) {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", err
	}
	dst, err := libfs.ResolveAvailablePath(s.root, filepath.Base(path))
	if err != nil {
		return "", err
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (s *tempTrashService) PutBack(trashPath, dst string) error {
	return libfs.PlaceFileNoReplace(trashPath, dst)
}

// MARK: - 夹具

// fixture 是一套真实的 Hub 库：两个可写挂载 + 多类型文件 + 单线程主线程跑道。
type fixture struct {
	t         *testing.T
	hubDir    string
	shelfDir  string
	secondDir string
	store     *core.LibraryStore
	runner    *mainRunner
	svc       *Service
	shelfUID  string
	secondUID string

	opened  []openCall
	copied  []string
	dropped []dropCall
	rescans []string
	reasons []string
}

type openCall struct {
	action string
	target string
}

type dropCall struct {
	paths  []string
	target string
}

// newFixture 会真实建库、登记两个挂载并完成一次磁盘对账（全部在测试 goroutine 上同步完成）。
func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	f := &fixture{
		t:         t,
		hubDir:    filepath.Join(base, "hub"),
		shelfDir:  filepath.Join(base, "主书架"),
		secondDir: filepath.Join(base, "副书架"),
	}
	f.writeFiles(map[string][]byte{
		"cover.png":           samplePNG,
		"prompt-shot.png":     samplePNG,
		"prompt-shot.md":      []byte("a cinematic prompt, masterpiece, best quality"),
		"note.md":             []byte("# 笔记\n\n第一版正文"),
		"paper.pdf":           []byte("%PDF-1.4 fake pdf payload"),
		"proj/readme.md":      []byte("项目说明：记录小项目"),
		"proj/a/b/c/deep.txt": []byte("更深的正文"),
	})
	f.writeSecond(map[string][]byte{
		"moved-target.md": []byte("# 目标文件夹里的笔记"),
	})

	store := core.NewLibraryStore()
	store.SetTrashService(&tempTrashService{root: filepath.Join(base, "trash")})
	if err := store.OpenHub(f.hubDir); err != nil {
		t.Fatalf("打开 Hub 失败: %v", err)
	}
	t.Cleanup(store.Close)
	f.store = store

	shelf, err := store.AddMount(f.shelfDir, core.AddMountOptions{
		DisplayName: "主书架",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateGallery,
	})
	if err != nil {
		t.Fatalf("挂载主书架失败: %v", err)
	}
	second, err := store.AddMount(f.secondDir, core.AddMountOptions{
		DisplayName: "副书架",
		DefaultTier: model.MountDefaultTierSource,
		Template:    model.MountTemplateDocs,
	})
	if err != nil {
		t.Fatalf("挂载副书架失败: %v", err)
	}
	f.shelfUID = shelf.UID
	f.secondUID = second.UID
	if _, err := store.ReconcileMount(shelf.UID); err != nil {
		t.Fatalf("扫描主书架失败: %v", err)
	}
	if _, err := store.ReconcileMount(second.UID); err != nil {
		t.Fatalf("扫描副书架失败: %v", err)
	}

	f.runner = newMainRunner()
	f.svc = NewService(Options{
		Store:     store,
		RunOnMain: f.runner.runOnMain,
		System: SystemHooks{
			OpenHandler: func(action, target string) error {
				f.opened = append(f.opened, openCall{action: action, target: target})
				return nil
			},
			ClipboardWriter: func(text string) error {
				f.copied = append(f.copied, text)
				return nil
			},
			DropIngest: func(paths []string, targetMountUID string) (int, error) {
				f.dropped = append(f.dropped, dropCall{paths: paths, target: targetMountUID})
				return len(paths), nil
			},
			RescanMount: func(mountUID string) error {
				f.rescans = append(f.rescans, mountUID)
				return nil
			},
			OnStateChanged: func(reason string) {
				f.reasons = append(f.reasons, reason)
			},
		},
	})
	return f
}

func (f *fixture) writeFiles(files map[string][]byte) {
	f.t.Helper()
	for rel, content := range files {
		f.writeFile(filepath.Join(f.shelfDir, filepath.FromSlash(rel)), content)
	}
}

func (f *fixture) writeSecond(files map[string][]byte) {
	f.t.Helper()
	for rel, content := range files {
		f.writeFile(filepath.Join(f.secondDir, filepath.FromSlash(rel)), content)
	}
}

func (f *fixture) writeFile(abs string, content []byte) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(abs, content, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// itemByRel 按挂载内相对路径取条目。
func (f *fixture) itemByRel(mountUID, rel string) model.AssetItem {
	f.t.Helper()
	for _, item := range f.store.Items() {
		if item.MountUID == mountUID && item.RelativePath == rel {
			return item
		}
	}
	f.t.Fatalf("找不到条目 %s/%s", mountUID, rel)
	return model.AssetItem{}
}

// absPath 返回挂载内相对路径的真实绝对路径。
func (f *fixture) absPath(mountDir, rel string) string {
	return filepath.Join(mountDir, filepath.FromSlash(rel))
}

// MARK: - dispatchMain 契约

// TestDispatchMainCancellationAndPanicSafety 验证取消解阻塞、panic 转 error 与主线程不可用时不死等。
func TestDispatchMainCancellationAndPanicSafety(t *testing.T) {
	t.Run("排队期间取消立刻返回", func(t *testing.T) {
		f := newFixture(t)
		gate := newGatedRunner()
		svc := NewService(Options{Store: f.store, RunOnMain: gate.runOnMain})
		hold := gate.resetGate()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, err := svc.Search(ctx, SearchRequest{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("取消后应返回 ctx 错误，实际 %v", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("取消解阻塞过慢: %v", elapsed)
		}
		// 放开闸门：被跳过的闭包不得死锁或改坏状态
		close(hold)
		waitFor(t, 2*time.Second, func() bool {
			_, err := f.svc.GetBootstrap(context.Background())
			return err == nil
		})
	})

	t.Run("主线程不可用返回明确错误", func(t *testing.T) {
		f := newFixture(t)
		dropping := NewService(Options{
			Store:     f.store,
			RunOnMain: func(func()) {}, // 模拟事件循环关闭后丢弃闭包
		})
		done := make(chan error, 1)
		go func() {
			_, err := dropping.Search(context.Background(), SearchRequest{})
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errMainThreadUnavailable) {
				t.Fatalf("应返回主线程不可用错误，实际 %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("主线程丢弃闭包后门面一直阻塞")
		}
	})

	t.Run("闭包 panic 转成错误", func(t *testing.T) {
		f := newFixture(t)
		svc := NewService(Options{
			Store:     f.store,
			RunOnMain: f.runner.runOnMain,
			System: SystemHooks{
				ClipboardWriter: func(string) error { panic("模拟剪贴板写入 panic") },
			},
		})
		cover := f.itemByRel(f.shelfUID, "cover.png")
		_, err := svc.CopyRef(context.Background(), CopyRefRequest{ItemID: cover.ID, Kind: "path"})
		if err == nil || !strings.Contains(err.Error(), "主线程执行异常") {
			t.Fatalf("闭包 panic 应转成错误返回，实际 %v", err)
		}
		// 主线程跑道在 panic 后仍可继续服务
		if _, err := svc.GetBootstrap(context.Background()); err != nil {
			t.Fatalf("panic 后门面应继续可用: %v", err)
		}
	})

	t.Run("未连接资产库明确报错", func(t *testing.T) {
		svc := NewService(Options{RunOnMain: func(fn func()) { fn() }})
		if _, err := svc.GetBootstrap(context.Background()); err == nil || !strings.Contains(err.Error(), "尚未连接资产库") {
			t.Fatalf("缺少 LibraryStore 应返回明确错误，实际 %v", err)
		}
	})

	t.Run("非 Hub 模式明确报错", func(t *testing.T) {
		svc := NewService(Options{Store: core.NewLibraryStore(), RunOnMain: func(fn func()) { fn() }})
		if _, err := svc.Search(context.Background(), SearchRequest{}); err == nil || !strings.Contains(err.Error(), "Hub 模式") {
			t.Fatalf("非 Hub 模式应返回明确错误，实际 %v", err)
		}
	})
}

// TestEveryStoreMethodDispatchesToMainThread 逐个方法验证：闸门没开时调用必须阻塞在排队上，
// 从而证明没有任何方法绕过 runOnMain 直接从后台 goroutine 读写 LibraryStore。
func TestEveryStoreMethodDispatchesToMainThread(t *testing.T) {
	f := newFixture(t)
	gate := newGatedRunner()
	svc := NewService(Options{
		Store:     f.store,
		RunOnMain: gate.runOnMain,
		System: SystemHooks{
			OpenHandler: func(action, target string) error {
				f.opened = append(f.opened, openCall{action: action, target: target})
				return nil
			},
			ClipboardWriter: func(text string) error {
				f.copied = append(f.copied, text)
				return nil
			},
			DropIngest: func(paths []string, target string) (int, error) {
				f.dropped = append(f.dropped, dropCall{paths: paths, target: target})
				return len(paths), nil
			},
			RescanMount: func(mountUID string) error {
				f.rescans = append(f.rescans, mountUID)
				return nil
			},
			OnStateChanged: func(reason string) {
				f.reasons = append(f.reasons, reason)
			},
		},
	})

	cover := f.itemByRel(f.shelfUID, "cover.png")
	note := f.itemByRel(f.shelfUID, "note.md")
	pdf := f.itemByRel(f.shelfUID, "paper.pdf")

	// SaveTextFile 需要一个正确的三元组基线
	noteAbs := f.absPath(f.shelfDir, "note.md")
	raw, err := os.ReadFile(noteAbs)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(noteAbs)
	if err != nil {
		t.Fatal(err)
	}

	newMountDir := filepath.Join(t.TempDir(), "新挂载")
	if err := os.MkdirAll(newMountDir, 0o755); err != nil {
		t.Fatal(err)
	}

	calls := []struct {
		name string
		run  func(ctx context.Context) error
	}{
		{"GetBootstrap", func(ctx context.Context) error { _, err := svc.GetBootstrap(ctx); return err }},
		{"Search", func(ctx context.Context) error { _, err := svc.Search(ctx, SearchRequest{Query: "笔记"}); return err }},
		{"GetItem", func(ctx context.Context) error { _, err := svc.GetItem(ctx, cover.ID); return err }},
		{"ReadTextFile", func(ctx context.Context) error { _, err := svc.ReadTextFile(ctx, note.ID); return err }},
		{"SaveTextFile", func(ctx context.Context) error {
			_, err := svc.SaveTextFile(ctx, SaveTextRequest{
				ItemID:  note.ID,
				Content: "# 笔记\n\n主线程投递后的正文",
				Expected: TextBaselineDTO{
					Size:    int64(len(raw)),
					MtimeNs: strconv.FormatInt(info.ModTime().UnixNano(), 10),
					Sha256:  libfs.HashTextContent(raw),
				},
			})
			return err
		}},
		{"CreateNote", func(ctx context.Context) error {
			_, err := svc.CreateNote(ctx, CreateNoteRequest{MountUID: f.shelfUID, Title: "投递验证笔记", Body: "# 投递验证"})
			return err
		}},
		{"UpdateItemMeta", func(ctx context.Context) error {
			title := "投递验证标题"
			_, err := svc.UpdateItemMeta(ctx, UpdateItemMetaRequest{ItemID: cover.ID, Title: &title})
			return err
		}},
		{"AddTag", func(ctx context.Context) error {
			_, err := svc.AddTag(ctx, BatchTagRequest{ItemIDs: []string{cover.ID}, Tag: "投递验证"})
			return err
		}},
		{"RemoveTag", func(ctx context.Context) error {
			_, err := svc.RemoveTag(ctx, RemoveTagRequest{ItemID: cover.ID, Tag: "投递验证"})
			return err
		}},
		{"SetTier", func(ctx context.Context) error {
			_, err := svc.SetTier(ctx, SetTierRequest{ItemIDs: []string{cover.ID}, Tier: "source"})
			return err
		}},
		{"MoveToMount", func(ctx context.Context) error {
			_, err := svc.MoveToMount(ctx, MoveToMountRequest{ItemIDs: []string{pdf.ID}, TargetMountUID: f.secondUID})
			return err
		}},
		{"DeleteItems", func(ctx context.Context) error {
			_, err := svc.DeleteItems(ctx, DeleteItemsRequest{ItemIDs: []string{cover.ID}})
			return err
		}},
		{"UndoDelete", func(ctx context.Context) error { _, err := svc.UndoDelete(ctx); return err }},
		{"OpenItem", func(ctx context.Context) error {
			return svc.OpenItem(ctx, OpenItemRequest{ItemID: cover.ID, Action: "reveal"})
		}},
		{"CopyRef", func(ctx context.Context) error {
			_, err := svc.CopyRef(ctx, CopyRefRequest{ItemID: cover.ID, Kind: "markdown"})
			return err
		}},
		{"AddMount", func(ctx context.Context) error {
			_, err := svc.AddMount(ctx, AddMountRequest{Path: newMountDir, DisplayName: "投递验证挂载"})
			return err
		}},
		{"CreateWorkspaceMount", func(ctx context.Context) error {
			_, err := svc.CreateWorkspaceMount(ctx, CreateWorkspaceRequest{Name: "投递验证工作区"})
			return err
		}},
		{"UpdateMountCapability", func(ctx context.Context) error {
			_, err := svc.UpdateMountCapability(ctx, f.secondUID, "read_only")
			return err
		}},
		{"RescanMount", func(ctx context.Context) error { return svc.RescanMount(ctx, f.secondUID) }},
		{"IngestDroppedFiles", func(ctx context.Context) error {
			_, err := svc.IngestDroppedFiles(ctx, DropFilesRequest{Paths: []string{"/tmp/example.png"}, TargetMountUID: f.shelfUID})
			return err
		}},
		{"ListTreeNodes", func(ctx context.Context) error { _, err := svc.ListTreeNodes(ctx, f.shelfUID); return err }},
		{"RemoveMount", func(ctx context.Context) error {
			for _, m := range f.store.Mounts() {
				if m.DisplayName == "投递验证挂载" {
					return svc.RemoveMount(ctx, m.UID)
				}
			}
			return errors.New("找不到投递验证挂载")
		}},
	}

	for _, call := range calls {
		call := call
		t.Run(call.name, func(t *testing.T) {
			hold := gate.resetGate()
			done := make(chan error, 1)
			go func() { done <- call.run(context.Background()) }()
			select {
			case err := <-done:
				t.Fatalf("%s 在闸门关闭时就返回了（err=%v）：说明没走主线程投递", call.name, err)
			case <-time.After(80 * time.Millisecond):
			}
			close(hold)
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("%s 在主线程执行后返回错误: %v", call.name, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%s 放开闸门后仍未返回（疑似死锁）", call.name)
			}
		})
	}
}

// MARK: - 并发串行化

// TestConcurrentCallsSerializedOnMainThread 用 20 个并发 goroutine 混合调用读写方法，
// 断言每一次调用都排进同一条主线程跑道串行执行（-race 零竞态）。
func TestConcurrentCallsSerializedOnMainThread(t *testing.T) {
	f := newFixture(t)
	cover := f.itemByRel(f.shelfUID, "cover.png")
	promptShot := f.itemByRel(f.shelfUID, "prompt-shot.png")
	note := f.itemByRel(f.shelfUID, "note.md")
	deep := f.itemByRel(f.shelfUID, "proj/a/b/c/deep.txt")
	readme := f.itemByRel(f.shelfUID, "proj/readme.md")
	targets := []model.AssetItem{cover, promptShot, note, deep, readme}

	const goroutines = 20
	const callsPerGoroutine = 5
	const expectedDispatches = goroutines * callsPerGoroutine

	var wg sync.WaitGroup
	errCh := make(chan error, expectedDispatches)
	start := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for round := 0; round < callsPerGoroutine; round++ {
				ctx := context.Background()
				item := targets[(worker+round)%len(targets)]
				var err error
				switch (worker + round) % 6 {
				case 0:
					_, err = f.svc.Search(ctx, SearchRequest{Query: "笔记", Limit: 50})
				case 1:
					_, err = f.svc.AddTag(ctx, BatchTagRequest{ItemIDs: []string{item.ID}, Tag: fmt.Sprintf("并发标签-%d", worker)})
				case 2:
					tier := "asset"
					if round%2 == 1 {
						tier = "source"
					}
					_, err = f.svc.SetTier(ctx, SetTierRequest{ItemIDs: []string{item.ID}, Tier: tier})
				case 3:
					_, err = f.svc.CreateNote(ctx, CreateNoteRequest{
						MountUID: f.shelfUID,
						Title:    fmt.Sprintf("并发笔记-%d-%d", worker, round),
						Body:     "# 并发笔记\n\n正文",
					})
				case 4:
					// 未确认的删除只会挂起待确认，不会真的删文件，适合做并发读写压力
					_, err = f.svc.DeleteItems(ctx, DeleteItemsRequest{ItemIDs: []string{item.ID}})
				case 5:
					_, err = f.svc.UndoDelete(ctx)
				}
				if err != nil {
					errCh <- fmt.Errorf("worker %d round %d: %w", worker, round, err)
				}
			}
		}(i)
	}
	close(start)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("并发调用主线程投递疑似死锁")
	}
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发调用不应返回错误: %v", err)
	}
	if got := f.runner.serialViolations.Load(); got != 0 {
		t.Fatalf("检测到 %d 次并发执行（主线程未被串行化）", got)
	}
	if got := f.runner.executed.Load(); got != expectedDispatches {
		t.Fatalf("主线程应执行 %d 个闭包（每次调用一个），实际 %d", expectedDispatches, got)
	}
	// 串行执行后条目依然可读，标签确实落到了同一条目上
	refreshed, err := f.svc.GetItem(context.Background(), cover.ID)
	if err != nil {
		t.Fatalf("并发后读取条目失败: %v", err)
	}
	if refreshed.ID != cover.ID {
		t.Fatalf("并发后条目 ID 异常: %v", refreshed.ID)
	}
}

// MARK: - 首屏与检索

func TestGetBootstrapCountsMountsAndTags(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.AddTag(context.Background(), BatchTagRequest{ItemIDs: []string{f.itemByRel(f.shelfUID, "cover.png").ID, f.itemByRel(f.shelfUID, "prompt-shot.png").ID}, Tag: "共用标签"}); err != nil {
		t.Fatalf("打标签失败: %v", err)
	}
	resp, err := f.svc.GetBootstrap(context.Background())
	if err != nil {
		t.Fatalf("GetBootstrap 失败: %v", err)
	}
	if resp.HubDataDir == "" || resp.HubDataDir != f.store.HubDataDir() {
		t.Fatalf("数据目录不正确: %q", resp.HubDataDir)
	}
	if resp.IsReadOnly {
		t.Fatal("新库不应处于只读保护")
	}
	if resp.Counts.All != len(f.store.Items()) || resp.Counts.All < 7 {
		t.Fatalf("全部条目数不正确: %+v", resp.Counts)
	}
	if resp.Counts.Assets != 0 || resp.Counts.Collections != 0 {
		t.Fatalf("025 规格：未精选前资产计数应为 0: %+v", resp.Counts)
	}
	if _, err := f.svc.CurateAsset(context.Background(), CurateAssetRequest{ItemID: f.itemByRel(f.shelfUID, "cover.png").ID}); err != nil {
		t.Fatalf("精选上树失败: %v", err)
	}
	if respAfter, err := f.svc.GetBootstrap(context.Background()); err != nil || respAfter.Counts.Assets != 1 {
		t.Fatalf("精选 1 项后资产计数应为 1: %+v err=%v", respAfter.Counts, err)
	}
	if resp.CanUndoDelete {
		t.Fatal("未删除任何条目时不应可撤回")
	}
	var shelf MountDTO
	foundShelf := false
	for _, m := range resp.Mounts {
		if m.UID == f.shelfUID {
			shelf = m
			foundShelf = true
		}
	}
	if !foundShelf {
		t.Fatal("首屏必须返回主书架挂载")
	}
	if shelf.Name != "主书架" || shelf.Capability != "read_write" || shelf.Kind != string(model.MountKindUser) || shelf.IsSystem {
		t.Fatalf("挂载投影不正确: %+v", shelf)
	}
	if shelf.ItemCount == 0 {
		t.Fatalf("挂载条目数不应为 0: %+v", shelf)
	}
	// 文件夹视图严格以用户手动选择的模板为准（主书架 gallery，副书架 docs），不再按文本占比覆写
	if shelf.ViewMode != "gallery" {
		t.Fatalf("主书架模板为 gallery，视图应保持 gallery，实际 %q", shelf.ViewMode)
	}
	var second MountDTO
	foundSecond := false
	for _, m := range resp.Mounts {
		if m.UID == f.secondUID {
			second = m
			foundSecond = true
		}
	}
	if !foundSecond || second.ViewMode != "docs" {
		t.Fatalf("副书架模板为 docs，视图应保持 docs，实际 found=%v mode=%q", foundSecond, second.ViewMode)
	}
	if len(resp.Tags) == 0 || resp.Tags[0].Tag != "共用标签" || resp.Tags[0].Count != 2 {
		t.Fatalf("标签统计不正确: %+v", resp.Tags)
	}
	// 内置收件箱挂载必须标记为系统挂载
	hasSystem := false
	for _, m := range resp.Mounts {
		if m.IsSystem {
			hasSystem = true
		}
	}
	if !hasSystem {
		t.Fatal("内置收件箱/收藏夹挂载应标记 isSystem")
	}
}

func TestSearchFollowsM1FullLibrarySemantics(t *testing.T) {
	f := newFixture(t)
	collection, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{Title: "收藏夹灵感", Body: "收藏夹里的正文", Tags: []string{"灵感"}})
	if err != nil {
		t.Fatalf("新建收藏夹笔记失败: %v", err)
	}
	if collection.Space != string(model.ItemSpaceCollection) {
		t.Fatalf("无 MountUID 的新建笔记应落在收藏夹空间，实际 %q", collection.Space)
	}

	// 在主书架范围内搜关键词：默认扩展到整个资产库，但收藏夹与资产库相互独立，不应命中收藏夹笔记
	full, err := f.svc.Search(context.Background(), SearchRequest{Query: "收藏夹里的正文", Scope: "mount", MountUID: f.shelfUID})
	if err != nil {
		t.Fatalf("默认资产库检索失败: %v", err)
	}
	if full.Total != 0 {
		t.Fatalf("资产库默认检索不应命中收藏夹笔记，实际 %d", full.Total)
	}
	inCollections, err := f.svc.Search(context.Background(), SearchRequest{Query: "收藏夹里的正文", Scope: "collections"})
	if err != nil || inCollections.Total != 1 || inCollections.Groups[0].Cover.Space != string(model.ItemSpaceCollection) {
		t.Fatalf("收藏夹范围内搜索应命中收藏夹笔记: resp=%+v err=%v", inCollections, err)
	}
	if inCollections.Groups[0].MemberCount != 1 || inCollections.Groups[0].DisplayTitle == "" {
		t.Fatalf("组卡投影不正确: %+v", inCollections.Groups[0])
	}

	// 锁定范围后只搜主书架，不应再命中收藏夹
	pinned, err := f.svc.Search(context.Background(), SearchRequest{Query: "收藏夹里的正文", Scope: "mount", MountUID: f.shelfUID, ScopePinned: true})
	if err != nil {
		t.Fatalf("锁定范围检索失败: %v", err)
	}
	if pinned.Total != 0 {
		t.Fatalf("锁定主书架范围后不应命中收藏夹条目，实际 %d", pinned.Total)
	}

	// 无搜索词时按范围展示，并返回动态格式候选与高频标签
	all, err := f.svc.Search(context.Background(), SearchRequest{Scope: "all", Limit: 2})
	if err != nil {
		t.Fatalf("全部范围检索失败: %v", err)
	}
	if all.Total <= len(all.Groups) || len(all.Groups) != 2 {
		t.Fatalf("Limit 应只裁剪返回组卡而保留全量总数: total=%d groups=%d", all.Total, len(all.Groups))
	}
	hasPNG := false
	for _, ext := range all.AvailableExts {
		if ext.Ext == ".png" && ext.Label == "PNG" && ext.Count > 0 {
			hasPNG = true
		}
	}
	if !hasPNG {
		t.Fatalf("动态格式候选应包含 PNG: %+v", all.AvailableExts)
	}
	for _, tag := range all.TopTags {
		if tag.Tag == "灵感" {
			t.Fatalf("资产库「全部」的高频标签候选不应包含收藏夹标签: %+v", all.TopTags)
		}
	}

	// 资产层 / 未打标 / 收藏夹范围（025：扫描默认进入原始资料，需显式精选后出现在资产层）
	if _, err := f.svc.CurateAsset(context.Background(), CurateAssetRequest{ItemID: f.itemByRel(f.shelfUID, "cover.png").ID}); err != nil {
		t.Fatalf("精选上树失败: %v", err)
	}
	assets, err := f.svc.Search(context.Background(), SearchRequest{Scope: "assets"})
	if err != nil || assets.Total != 1 {
		t.Fatalf("资产层检索失败: total=%d err=%v", assets.Total, err)
	}
	collections, err := f.svc.Search(context.Background(), SearchRequest{Scope: "collections"})
	if err != nil || collections.Total != 1 {
		t.Fatalf("收藏夹检索失败: total=%d err=%v", collections.Total, err)
	}
	untagged, err := f.svc.Search(context.Background(), SearchRequest{Scope: "untagged"})
	if err != nil || untagged.Total == 0 {
		t.Fatalf("未打标检索失败: total=%d err=%v", untagged.Total, err)
	}

	// 非法参数必须失败关闭
	if _, err := f.svc.Search(context.Background(), SearchRequest{Scope: "幽灵范围"}); err == nil {
		t.Fatal("非法范围应报错")
	}
	if _, err := f.svc.Search(context.Background(), SearchRequest{KindGroup: "幽灵类型"}); err == nil {
		t.Fatal("非法大类型应报错")
	}
}

func TestGetItemDetailWithPromptMetaSourceLinksAndCopy(t *testing.T) {
	f := newFixture(t)
	shot := f.itemByRel(f.shelfUID, "prompt-shot.png")
	note := f.itemByRel(f.shelfUID, "note.md")
	collection, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{Title: "来源收藏", Body: "来源正文"})
	if err != nil {
		t.Fatalf("新建收藏夹笔记失败: %v", err)
	}
	if err := f.store.AddItemRelation(note.UID, collection.UID, model.RelationSavedFrom); err != nil {
		t.Fatalf("写入血缘失败: %v", err)
	}

	// 按 UID 也能查到同一条目
	byID, err := f.svc.GetItem(context.Background(), shot.ID)
	if err != nil {
		t.Fatalf("按 ID 取详情失败: %v", err)
	}
	byUID, err := f.svc.GetItem(context.Background(), shot.UID)
	if err != nil {
		t.Fatalf("按 UID 取详情失败: %v", err)
	}
	if byUID.ID != byID.ID {
		t.Fatalf("按 UID 与按 ID 查到的条目不一致: %s vs %s", byUID.ID, byID.ID)
	}
	if !strings.HasPrefix(byID.MediaURL, "assetry-media://item/") || !strings.HasPrefix(byID.ThumbURL, "assetry-media://thumb/") {
		t.Fatalf("媒体地址不正确: %+v", byID)
	}
	if !byID.CanEditText {
		t.Fatal("可写文件夹内的文件应可编辑正文")
	}
	if len(byID.Members) == 0 || byID.Members[0].ID != shot.ID {
		t.Fatalf("成员列表应包含自身: %+v", byID.Members)
	}
	if byID.MountName != "主书架" || byID.RelativePath != "prompt-shot.png" || byID.LocalFilePath == "" {
		t.Fatalf("详情路径字段不正确: %+v", byID)
	}

	// 来源链接只取 sources 方向
	noteDetail, err := f.svc.GetItem(context.Background(), note.ID)
	if err != nil {
		t.Fatalf("取笔记详情失败: %v", err)
	}
	if len(noteDetail.SourceLinks) != 1 || noteDetail.SourceLinks[0].UID != collection.UID || noteDetail.SourceLinks[0].Kind != string(model.RelationSavedFrom) {
		t.Fatalf("来源链接不正确: %+v", noteDetail.SourceLinks)
	}
	if noteDetail.SourceLinks[0].Title == "" {
		t.Fatal("来源链接应带可读标题")
	}

	// 打开：reveal 必须落在真实文件绝对路径上
	if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: shot.ID, Action: "reveal"}); err != nil {
		t.Fatalf("打开条目失败: %v", err)
	}
	shotAbs := f.store.ItemAbsPath(shot)
	if len(f.opened) != 1 || f.opened[0].action != "reveal" || f.opened[0].target != shotAbs {
		t.Fatalf("打开处理器入参不正确: %+v", f.opened)
	}
	// 纯链接条目只能走 external / default
	if _, err := f.svc.GetItem(context.Background(), "不存在的条目"); err == nil {
		t.Fatal("不存在的条目应报错")
	}

	// 复制路径与 Markdown 链接
	pathResp, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: shot.ID, Kind: "path"})
	if err != nil {
		t.Fatalf("复制路径失败: %v", err)
	}
	if pathResp.Text != shotAbs {
		t.Fatalf("复制路径内容不正确: %q", pathResp.Text)
	}
	mdResp, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: shot.ID, Kind: "markdown"})
	if err != nil {
		t.Fatalf("复制 Markdown 失败: %v", err)
	}
	if !strings.HasPrefix(mdResp.Text, "![") || !strings.Contains(mdResp.Text, "file://") {
		t.Fatalf("图片的 Markdown 引用应为 ![标题](file://...)，实际 %q", mdResp.Text)
	}
	if len(f.copied) != 2 || f.copied[0] != pathResp.Text {
		t.Fatalf("剪贴板写入不正确: %+v", f.copied)
	}
	if _, err := f.svc.CopyRef(context.Background(), CopyRefRequest{ItemID: shot.ID, Kind: "幽灵"}); err == nil {
		t.Fatal("非法复制类型应报错")
	}
}

// MARK: - 新建与编辑

func TestCreateNoteJournalAndCollectionPaths(t *testing.T) {
	f := newFixture(t)
	detail, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{
		MountUID: f.shelfUID,
		Title:    "随手笔记",
		Body:     "# 随手笔记\n\n正文内容",
		Tags:     []string{"记录", "记录", " "},
	})
	if err != nil {
		t.Fatalf("挂载内新建笔记失败: %v", err)
	}
	if detail.Space != string(model.ItemSpaceMount) || detail.MountName != "主书架" {
		t.Fatalf("挂载笔记归属不正确: %+v", detail)
	}
	noteDisk, readErr := os.ReadFile(f.store.ItemAbsPath(model.AssetItem{RelativePath: detail.RelativePath, MountUID: detail.MountUID, MountID: 0}))
	if readErr != nil {
		t.Fatalf("读取笔记文件失败: %v", readErr)
	}
	if !strings.Contains(string(noteDisk), "正文内容") {
		t.Fatalf("笔记正文未写盘: %q", string(noteDisk))
	}
	if len(detail.Tags) != 1 || detail.Tags[0] != "记录" {
		t.Fatalf("新建笔记的标签应去重写入: %+v", detail.Tags)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, detail.RelativePath)); err != nil {
		t.Fatalf("笔记文件应真实写盘: %v", err)
	}

	// 日记模式：直接建/开当天日记并返回该日记条目（不额外多建一条空白笔记）
	journal, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{
		MountUID:     f.shelfUID,
		JournalToday: true,
	})
	if err != nil {
		t.Fatalf("日记模式新建/打开日记失败: %v", err)
	}
	if journal.ID == "" {
		t.Fatal("日记模式应返回当天日记条目")
	}
	now := time.Now()
	journalRel := filepath.ToSlash(filepath.Join(fmt.Sprintf("%04d", now.Year()), fmt.Sprintf("%02d", int(now.Month())), now.Format("2006-01-02")+".md"))
	if journal.RelativePath != journalRel {
		t.Fatalf("日记模式应直接返回当天日记相对路径: got=%q want=%q", journal.RelativePath, journalRel)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, journalRel)); err != nil {
		t.Fatalf("日记模式应确保当天日记文件存在: %v", err)
	}

	// 空标题也允许（按正文/默认标题生成），不得 panic 或覆盖已有文件
	if _, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{MountUID: f.shelfUID}); err != nil {
		t.Fatalf("空标题新建笔记失败: %v", err)
	}

	// 标题相同也不会覆盖：必须自动避让出新文件
	first, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{MountUID: f.shelfUID, Title: "同名笔记", Body: "# 一"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{MountUID: f.shelfUID, Title: "同名笔记", Body: "# 二"})
	if err != nil {
		t.Fatal(err)
	}
	if first.RelativePath == second.RelativePath {
		t.Fatalf("同名笔记必须自动避让，实际都写到 %s", first.RelativePath)
	}
	if !containsReason(f.reasons, "create") {
		t.Fatalf("新建成功后应触发状态变更通知: %+v", f.reasons)
	}
}

func TestUpdateItemMetaTitleAndNote(t *testing.T) {
	f := newFixture(t)
	cover := f.itemByRel(f.shelfUID, "cover.png")
	title := "手改标题"
	note := "手改备注"
	detail, err := f.svc.UpdateItemMeta(context.Background(), UpdateItemMetaRequest{ItemID: cover.ID, Title: &title, Note: &note})
	if err != nil {
		t.Fatalf("更新条目元数据失败: %v", err)
	}
	if detail.Title != title || detail.Note != note {
		t.Fatalf("元数据未生效: title=%q note=%q", detail.Title, detail.Note)
	}
	// 只更新备注时标题保持不变
	onlyNote := "只改备注"
	detail, err = f.svc.UpdateItemMeta(context.Background(), UpdateItemMetaRequest{ItemID: cover.ID, Note: &onlyNote})
	if err != nil {
		t.Fatalf("只更新备注失败: %v", err)
	}
	if detail.Title != title || detail.Note != onlyNote {
		t.Fatalf("nil 字段不应被覆盖: %+v", detail)
	}
	if _, err := f.svc.UpdateItemMeta(context.Background(), UpdateItemMetaRequest{ItemID: "不存在"}); err == nil {
		t.Fatal("不存在的条目应报错")
	}
}

func TestBatchTagTierAndMove(t *testing.T) {
	f := newFixture(t)
	cover := f.itemByRel(f.shelfUID, "cover.png")
	promptShot := f.itemByRel(f.shelfUID, "prompt-shot.png")

	res, err := f.svc.AddTag(context.Background(), BatchTagRequest{ItemIDs: []string{cover.ID, promptShot.ID}, Tag: "#灵感"})
	if err != nil || res.Affected != 2 {
		t.Fatalf("批量打标失败: affected=%d err=%v", res.Affected, err)
	}
	detail, err := f.svc.GetItem(context.Background(), cover.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Tags) != 1 || detail.Tags[0] != "灵感" {
		t.Fatalf("标签写入格式不正确: %+v", detail.Tags)
	}

	res, err = f.svc.RemoveTag(context.Background(), RemoveTagRequest{ItemID: cover.ID, Tag: "灵感"})
	if err != nil || res.Affected < 1 {
		t.Fatalf("移除标签失败: %+v err=%v", res, err)
	}
	detail, _ = f.svc.GetItem(context.Background(), cover.ID)
	if len(detail.Tags) != 0 {
		t.Fatalf("标签应已移除: %+v", detail.Tags)
	}

	res, err = f.svc.SetTier(context.Background(), SetTierRequest{ItemIDs: []string{cover.ID}, Tier: "source"})
	if err != nil || res.Affected != 1 {
		t.Fatalf("切换归属失败: %+v err=%v", res, err)
	}
	detail, _ = f.svc.GetItem(context.Background(), cover.ID)
	if detail.AssetTier != string(model.AssetTierSource) || !detail.TierLocked {
		t.Fatalf("切换归属后应锁定: tier=%q locked=%v", detail.AssetTier, detail.TierLocked)
	}
	if _, err := f.svc.SetTier(context.Background(), SetTierRequest{ItemIDs: []string{cover.ID}, Tier: "幽灵"}); err == nil {
		t.Fatal("非法归属应报错")
	}

	pdf := f.itemByRel(f.shelfUID, "paper.pdf")
	res, err = f.svc.MoveToMount(context.Background(), MoveToMountRequest{ItemIDs: []string{pdf.ID}, TargetMountUID: f.secondUID})
	if err != nil || res.Affected != 1 {
		t.Fatalf("批量移动失败: %+v err=%v", res, err)
	}
	if _, err := os.Stat(f.absPath(f.secondDir, "paper.pdf")); err != nil {
		t.Fatalf("文件应移动到目标挂载: %v", err)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, "paper.pdf")); !os.IsNotExist(err) {
		t.Fatalf("源挂载文件应已移走: %v", err)
	}
	moved, err := f.svc.GetItem(context.Background(), pdf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.MountUID != f.secondUID || moved.MountName != "副书架" {
		t.Fatalf("移动后归属不正确: %+v", moved)
	}
}

func TestSaveTextFileConflictPropagationAndRecovery(t *testing.T) {
	f := newFixture(t)
	note := f.itemByRel(f.shelfUID, "note.md")
	baseline, err := f.svc.ReadTextFile(context.Background(), note.ID)
	if err != nil {
		t.Fatalf("读取编辑基线失败: %v", err)
	}
	if !strings.Contains(baseline.Content, "第一版正文") || baseline.Sha256 == "" || baseline.Size == 0 {
		t.Fatalf("编辑基线不正确: %+v", baseline)
	}
	// 只读文件夹也允许读取（这里验证只读挂载可读，写入被拦截）
	if _, err := f.svc.UpdateMountCapability(context.Background(), f.secondUID, "read_only"); err != nil {
		t.Fatalf("切换只读失败: %v", err)
	}
	secondNote := f.itemByRel(f.secondUID, "moved-target.md")
	if _, err := f.svc.ReadTextFile(context.Background(), secondNote.ID); err != nil {
		t.Fatalf("只读文件夹内文件应允许读取: %v", err)
	}
	if _, err := f.svc.SaveTextFile(context.Background(), SaveTextRequest{
		ItemID:   secondNote.ID,
		Content:  "只读写入",
		Expected: TextBaselineDTO{Size: secondNote.SizeBytes, MtimeNs: "0", Sha256: ""},
	}); err == nil {
		t.Fatal("只读文件夹内的保存必须被拦截")
	}

	// 外部程序改写文件后，带着旧基线保存必须返回可识别的冲突
	noteAbs := f.absPath(f.shelfDir, "note.md")
	if err := os.WriteFile(noteAbs, []byte("# 笔记\n\n外部程序改写的正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SaveTextFile(context.Background(), SaveTextRequest{
		ItemID:  note.ID,
		Content: "# 笔记\n\n门面写入的正文",
		Expected: TextBaselineDTO{
			Size:    baseline.Size,
			MtimeNs: baseline.MtimeNs,
			Sha256:  baseline.Sha256,
		},
	})
	if err == nil || !strings.HasPrefix(err.Error(), "conflict: ") || !errors.Is(err, libfs.ErrExternalConflict) {
		t.Fatalf("外部修改后保存应返回 conflict 错误，实际 %v", err)
	}
	if disk, _ := os.ReadFile(noteAbs); !strings.Contains(string(disk), "外部程序改写") {
		t.Fatalf("冲突时绝不能覆盖外部修改: %q", string(disk))
	}

	// 重新读取基线后保存成功，磁盘与索引同步更新
	fresh, err := f.svc.ReadTextFile(context.Background(), note.ID)
	if err != nil {
		t.Fatalf("重新读取基线失败: %v", err)
	}
	// 回归 B3：通过真实 JSON 序列化/反序列化往返验证 mtimeNs 字符串不失真（不会受 JS 53 位精度截断）
	encodedFresh, err := json.Marshal(fresh)
	if err != nil {
		t.Fatalf("序列化 EditableTextDTO 失败: %v", err)
	}
	var decodedFresh EditableTextDTO
	if err := json.Unmarshal(encodedFresh, &decodedFresh); err != nil {
		t.Fatalf("反序列化 EditableTextDTO 失败: %v", err)
	}
	if decodedFresh.MtimeNs == "" || decodedFresh.MtimeNs != fresh.MtimeNs {
		t.Fatalf("JSON 往返后 mtimeNs 字符串应精确保持不变: got=%q want=%q", decodedFresh.MtimeNs, fresh.MtimeNs)
	}
	saved, err := f.svc.SaveTextFile(context.Background(), SaveTextRequest{
		ItemID:  note.ID,
		Content: "# 笔记\n\n门面写入的正文",
		Expected: TextBaselineDTO{
			Size:    decodedFresh.Size,
			MtimeNs: decodedFresh.MtimeNs,
			Sha256:  decodedFresh.Sha256,
		},
	})
	if err != nil {
		t.Fatalf("重新读取基线后保存应成功: %v", err)
	}
	if !strings.Contains(saved.Content, "门面写入的正文") {
		t.Fatalf("保存返回内容不正确: %q", saved.Content)
	}
	if disk, _ := os.ReadFile(noteAbs); !strings.Contains(string(disk), "门面写入的正文") {
		t.Fatalf("保存后磁盘内容未更新: %q", string(disk))
	}
	if !containsReason(f.reasons, "text:save") {
		t.Fatalf("保存成功后应触发状态变更通知: %+v", f.reasons)
	}
}

// MARK: - 删除与撤回

func TestDeleteItemsConfirmedLoopAndUndo(t *testing.T) {
	f := newFixture(t)
	note := f.itemByRel(f.shelfUID, "note.md")
	cover := f.itemByRel(f.shelfUID, "cover.png")

	// 0. 回归 B2：无待确认批次时直接传 Confirmed=true 绝不能绕过确认删文件
	bypassRes, err := f.svc.DeleteItems(context.Background(), DeleteItemsRequest{ItemIDs: []string{note.ID}, Confirmed: true})
	if err != nil {
		t.Fatalf("单次确认请求不应返回异常错误: %v", err)
	}
	if bypassRes.Outcome != "failed" {
		t.Fatalf("无挂起待确认批次时 Confirmed=true 必须失败拒绝，got=%+v", bypassRes)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, "note.md")); err != nil {
		t.Fatalf("被拦截的单次确认请求绝不能删除原文件: %v", err)
	}

	// 1. 首次删除命中库内原文件：只挂起待确认，磁盘文件必须还在
	res, err := f.svc.DeleteItems(context.Background(), DeleteItemsRequest{ItemIDs: []string{note.ID}})
	if err != nil {
		t.Fatalf("首次删除请求失败: %v", err)
	}
	if res.Outcome != "needs_confirm" || res.PendingTitle == "" || res.PendingCount != 1 || res.CanUndo {
		t.Fatalf("首次删除应返回待确认: %+v", res)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, "note.md")); err != nil {
		t.Fatalf("待确认阶段绝不能动磁盘文件: %v", err)
	}

	// 2. 确认匹配防线：挂起项之外的条目一律不得被确认执行，且不得覆盖既有挂起项
	mismatchRes, err := f.svc.DeleteItems(context.Background(), DeleteItemsRequest{ItemIDs: []string{cover.ID}, Confirmed: true})
	if err != nil || mismatchRes.Outcome != "failed" {
		t.Fatalf("不匹配条目确认必须失败且保留原挂起项: res=%+v err=%v", mismatchRes, err)
	}
	if pendingExactMatches(f.store, []string{cover.ID}, f.store.PendingInPlaceDelete) {
		t.Fatal("不在待确认批次内的条目绝不能匹配成功")
	}
	if pendingExactMatches(f.store, nil, f.store.PendingInPlaceDelete) || pendingExactMatches(f.store, []string{note.ID}, nil) {
		t.Fatal("空请求或空挂起项必须判为不匹配")
	}
	if !pendingExactMatches(f.store, []string{note.ID}, f.store.PendingInPlaceDelete) {
		t.Fatal("同一条目的确认应匹配当前挂起项")
	}

	// 3. 用匹配的条目确认：真正移入废纸篓并可撤回
	done, err := f.svc.DeleteItems(context.Background(), DeleteItemsRequest{ItemIDs: []string{note.ID}, Confirmed: true})
	if err != nil {
		t.Fatalf("确认删除失败: %v", err)
	}
	if done.Outcome != "performed" || !done.CanUndo {
		t.Fatalf("确认删除应执行且可撤回: %+v", done)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, "note.md")); !os.IsNotExist(err) {
		t.Fatalf("确认后文件应移出挂载目录: %v", err)
	}
	if got, _ := f.svc.GetItem(context.Background(), note.ID); got.ID != "" {
		t.Fatalf("删除后条目不应仍可查: %+v", got)
	}

	// 4. 撤回闭环：条目与文件都必须回来
	undo, err := f.svc.UndoDelete(context.Background())
	if err != nil {
		t.Fatalf("撤回删除失败: %v", err)
	}
	if !undo.Restored || undo.ItemID != note.ID || undo.Title == "" {
		t.Fatalf("撤回结果不正确: %+v", undo)
	}
	if _, err := os.Stat(f.absPath(f.shelfDir, "note.md")); err != nil {
		t.Fatalf("撤回后文件应回到原位置: %v", err)
	}
	restored, err := f.svc.GetItem(context.Background(), note.ID)
	if err != nil {
		t.Fatalf("撤回后条目应重新可查: %v", err)
	}
	if restored.RelativePath != "note.md" || restored.Missing {
		t.Fatalf("撤回后条目状态不正确: %+v", restored)
	}
	// 再撤一次应明确提示没有可撤回项
	again, err := f.svc.UndoDelete(context.Background())
	if err != nil {
		t.Fatalf("无撤回项时应返回空结果: %v", err)
	}
	if again.Restored || again.Message == "" {
		t.Fatalf("无撤回项的结果不正确: %+v", again)
	}
}

// MARK: - 挂载与文件夹树

func TestCreateWorkspaceMountAndListTreeNodes(t *testing.T) {
	f := newFixture(t)
	mount, err := f.svc.CreateWorkspaceMount(context.Background(), CreateWorkspaceRequest{Name: "生图工作区"})
	if err != nil {
		t.Fatalf("新建工作区挂载失败: %v", err)
	}
	wantRoot, err := libfs.EvalRealPath(filepath.Join(f.store.HubDataDir(), "workspaces", "生图工作区"))
	if err != nil {
		t.Fatalf("解析期望工作区路径失败: %v", err)
	}
	if mount.RootPath != wantRoot {
		t.Fatalf("工作区默认落点不正确: got=%s want=%s", mount.RootPath, wantRoot)
	}
	if info, err := os.Stat(mount.RootPath); err != nil || !info.IsDir() {
		t.Fatalf("工作区目录应真实创建: %v", err)
	}
	if mount.Name != "生图工作区" || mount.Capability != "read_write" || mount.IsSystem {
		t.Fatalf("工作区挂载投影不正确: %+v", mount)
	}
	if mount.ViewMode != "gallery" {
		t.Fatalf("空的工作区默认按画廊模板起步: %q", mount.ViewMode)
	}
	if _, ok := f.store.MountByUID(mount.UID); !ok {
		t.Fatal("工作区应已登记进挂载表")
	}
	if !containsReason(f.reasons, "mount:add") {
		t.Fatalf("新增挂载应触发状态通知: %+v", f.reasons)
	}

	// 非法工作区名必须失败关闭
	if _, err := f.svc.CreateWorkspaceMount(context.Background(), CreateWorkspaceRequest{Name: "../越界"}); err == nil {
		t.Fatal("非法工作区名应报错")
	}

	// 已存在的工作区文件夹：新建同名必须报错而不是覆盖
	if _, err := f.svc.CreateWorkspaceMount(context.Background(), CreateWorkspaceRequest{Name: "生图工作区"}); err == nil {
		t.Fatal("同名工作区已存在时应报错")
	}

	// 文件夹树：不限目录深度，proj/a/b/c/deep.txt 落到真实第 4 级目录 c
	nodes, err := f.svc.ListTreeNodes(context.Background(), f.shelfUID)
	if err != nil {
		t.Fatalf("列文件夹树失败: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Name != "proj" || nodes[0].Depth != 1 || nodes[0].Children == nil {
		t.Fatalf("一级目录树不正确或 Children 为 null: %+v", nodes)
	}
	if nodes[0].TotalCount != 2 || nodes[0].FileCount != 1 {
		t.Fatalf("proj 子树应含 2 个文件（直属 readme.md + 深层 deep.txt），实际 %+v", nodes[0])
	}
	if len(nodes[0].Children) != 1 || nodes[0].Children[0].Name != "a" || nodes[0].Children[0].Depth != 2 {
		t.Fatalf("二级目录树不正确: %+v", nodes[0].Children)
	}
	b := nodes[0].Children[0].Children
	if len(b) != 1 || b[0].Name != "b" || b[0].Depth != 3 || b[0].FileCount != 0 || b[0].TotalCount != 1 {
		t.Fatalf("三级目录 b 计数不正确: %+v", b)
	}
	c := b[0].Children
	if len(c) != 1 || c[0].Name != "c" || c[0].Path != "proj/a/b/c" || c[0].Depth != 4 || c[0].FileCount != 1 || c[0].TotalCount != 1 {
		t.Fatalf("第 4 级目录 c 应独立成节点并含 deep.txt: %+v", c)
	}
	if c[0].Children == nil || len(c[0].Children) != 0 {
		t.Fatalf("叶节点 Children 必须是非 nil 空数组，不能是 null: %+v", c[0].Children)
	}
	if empty, err := f.svc.ListTreeNodes(context.Background(), ""); err != nil || len(empty) != 0 {
		t.Fatalf("缺少挂载 UID 应返回空树: %+v err=%v", empty, err)
	}
}

func TestListTreeNodesUnlimitedDepthAndJSONChildren(t *testing.T) {
	f := newFixture(t)
	files := map[string][]byte{}
	for lv := 1; lv <= 12; lv++ {
		parts := make([]string, lv)
		for i := range parts {
			parts[i] = fmt.Sprintf("层%d", i+1)
		}
		files[strings.Join(parts, "/")+fmt.Sprintf("/item%d.md", lv)] = []byte(fmt.Sprintf("第%d层正文", lv))
	}
	f.writeFiles(files)
	if _, err := f.store.ReconcileMount(f.shelfUID); err != nil {
		t.Fatalf("重扫挂载失败: %v", err)
	}
	nodes, err := f.svc.ListTreeNodes(context.Background(), f.shelfUID)
	if err != nil {
		t.Fatalf("ListTreeNodes 失败: %v", err)
	}
	var findRoot *TreeNodeDTO
	for i := range nodes {
		if nodes[i].Name == "层1" {
			findRoot = &nodes[i]
		}
	}
	if findRoot == nil {
		t.Fatal("缺少层1根目录")
	}
	cur := *findRoot
	for depth := 1; depth <= 12; depth++ {
		if cur.Depth != depth || cur.TotalCount != 13-depth || cur.FileCount != 1 {
			t.Fatalf("深度 %d 节点应 depth=%d total=%d fileCount=1，实际 %+v", depth, depth, 13-depth, cur)
		}
		if depth < 12 {
			if len(cur.Children) != 1 {
				t.Fatalf("深度 %d 应有 1 个下级目录，实际 %d", depth, len(cur.Children))
			}
			cur = cur.Children[0]
		}
	}
	if cur.Path != "层1/层2/层3/层4/层5/层6/层7/层8/层9/层10/层11/层12" {
		t.Fatalf("第 12 层路径不正确: %s", cur.Path)
	}
	raw, err := json.Marshal(nodes)
	if err != nil {
		t.Fatalf("JSON 序列化失败: %v", err)
	}
	if strings.Contains(string(raw), `"children":null`) {
		t.Fatalf("TreeNodeDTO.children 严禁输出 null，前端递归组件依赖数组: %s", string(raw))
	}
}

func TestAddMountCapabilityRemoveAndRescan(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "外部资料夹")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "资料.txt"), []byte("资料正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	mount, err := f.svc.AddMount(context.Background(), AddMountRequest{Path: dir, DisplayName: "外部资料夹", Capability: "read_only", DefaultTier: "source"})
	if err != nil {
		t.Fatalf("登记挂载失败: %v", err)
	}
	if mount.Capability != "read_only" || mount.Name != "外部资料夹" || mount.ItemCount != 0 {
		t.Fatalf("挂载投影不正确: %+v", mount)
	}
	// 登记挂载即触发首次扫描（否则存量文件要等窗口聚焦/文件变更才进库）；DTO 计数为登记瞬间快照，异步扫描后刷新。
	if len(f.rescans) != 1 || f.rescans[0] != mount.UID {
		t.Fatalf("登记挂载应触发首次扫描并接线到注入的异步实现: %+v", f.rescans)
	}
	if err := f.svc.RescanMount(context.Background(), mount.UID); err != nil {
		t.Fatalf("触发扫描失败: %v", err)
	}
	if len(f.rescans) != 2 || f.rescans[1] != mount.UID {
		t.Fatalf("显式重扫应再次接线到注入的异步实现: %+v", f.rescans)
	}

	updated, err := f.svc.UpdateMountCapability(context.Background(), mount.UID, "read_write")
	if err != nil || updated.Capability != "read_write" {
		t.Fatalf("切换权限失败: %+v err=%v", updated, err)
	}
	for _, bad := range []string{"managed_trash", "幽灵权限"} {
		if _, err := f.svc.UpdateMountCapability(context.Background(), mount.UID, bad); err == nil {
			t.Fatalf("权限 %q 必须被拒绝", bad)
		}
	}

	if err := f.svc.RemoveMount(context.Background(), mount.UID); err != nil {
		t.Fatalf("移除挂载失败: %v", err)
	}
	if _, ok := f.store.MountByUID(mount.UID); ok {
		t.Fatal("移除后挂载不应再出现在挂载表")
	}
	if _, err := os.Stat(filepath.Join(dir, "资料.txt")); err != nil {
		t.Fatalf("移除挂载绝不能删除磁盘文件: %v", err)
	}
}

func TestIngestDroppedFilesWiring(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.IngestDroppedFiles(context.Background(), DropFilesRequest{Paths: []string{" /tmp/a.png ", "", "/tmp/b.md"}, TargetMountUID: f.shelfUID})
	if err != nil || res.Affected != 2 {
		t.Fatalf("拖入收容失败: %+v err=%v", res, err)
	}
	if len(f.dropped) != 1 || f.dropped[0].target != f.shelfUID || len(f.dropped[0].paths) != 2 {
		t.Fatalf("收容接线入参不正确: %+v", f.dropped)
	}
	if _, err := f.svc.IngestDroppedFiles(context.Background(), DropFilesRequest{Paths: []string{"  "}}); err == nil {
		t.Fatal("空路径请求应报错")
	}
	noIngest := NewService(Options{Store: f.store, RunOnMain: f.runner.runOnMain})
	if _, err := noIngest.IngestDroppedFiles(context.Background(), DropFilesRequest{Paths: []string{"/tmp/a.png"}}); !errors.Is(err, errDropIngestMissing) {
		t.Fatalf("未接线收容时应返回明确错误，实际 %v", err)
	}
}

// MARK: - 媒体协议

func TestMediaHandlerServesItemAndRejectsUntrusted(t *testing.T) {
	f := newFixture(t)
	cover := f.itemByRel(f.shelfUID, "cover.png")
	pdf := f.itemByRel(f.shelfUID, "paper.pdf")
	handler := NewMediaHandler(f.svc)

	serve := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. 正常读取图片（assetry-media://item/<uid> 会被解析成 host=item + path=/<uid>）
	rec := serve(http.MethodGet, "assetry-media://item/"+cover.UID)
	if rec.Code != http.StatusOK {
		t.Fatalf("读取图片应 200，实际 %d（%s）", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=60" {
		t.Fatalf("缓存头不正确: %q", got)
	}
	if rec.Body.Len() != len(samplePNG) {
		t.Fatalf("图片字节数不正确: got=%d want=%d", rec.Body.Len(), len(samplePNG))
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("图片 Content-Type 不正确: %q", got)
	}
	// 直接以 /item/<uid> 形式请求也支持
	if rec := serve(http.MethodGet, "/item/"+cover.UID); rec.Code != http.StatusOK {
		t.Fatalf("直接路径形式应 200，实际 %d", rec.Code)
	}
	// HEAD 允许
	if rec := serve(http.MethodHead, "assetry-media://item/"+cover.UID); rec.Code != http.StatusOK {
		t.Fatalf("HEAD 应 200，实际 %d", rec.Code)
	}

	// 2. 缩略图：图片无缩略图时回落原图；非图片无缩略图一律 404
	thumb := serve(http.MethodGet, "assetry-media://thumb/"+cover.UID)
	if thumb.Code != http.StatusOK || thumb.Body.Len() != len(samplePNG) {
		t.Fatalf("图片无缩略图时应回落原图: code=%d len=%d", thumb.Code, thumb.Body.Len())
	}
	if rec := serve(http.MethodGet, "assetry-media://thumb/"+pdf.UID); rec.Code != http.StatusNotFound {
		t.Fatalf("非图片无缩略图应 404，实际 %d", rec.Code)
	}

	// 3. 不存在 / 非法 / 越界 UID 一律 404（绝不返回任意路径文件）
	for _, target := range []string{
		"assetry-media://item/不存在的条目",
		"assetry-media://item/..%2F..%2Fetc%2Fpasswd",
		"assetry-media://item/" + cover.UID + "/extra",
		"assetry-media://other/" + cover.UID,
	} {
		if rec := serve(http.MethodGet, target); rec.Code != http.StatusNotFound {
			t.Fatalf("%s 应 404，实际 %d", target, rec.Code)
		}
	}

	// 4. 非 GET / HEAD 一律 405
	if rec := serve(http.MethodPost, "assetry-media://item/"+cover.UID); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405，实际 %d", rec.Code)
	}

	// 5. 符号链接逃逸与路径穿越必须被真实路径校验拦下
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("绝不能被页面读到"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(root, "escape.txt")
	if err := os.Symlink(outsideFile, symlink); err != nil {
		t.Skipf("当前系统不支持创建符号链接: %v", err)
	}
	if pathWithinRoot(root, symlink) {
		t.Fatal("符号链接逃逸必须被判为越界")
	}
	if regularFileWithin(root, symlink) {
		t.Fatal("符号链接即使指向普通文件也必须被拒绝")
	}
	if !pathWithinRoot(root, filepath.Join(root, "normal.txt")) {
		t.Fatal("root 内常规路径应判为合法（含尚未创建的文件）")
	}
	thumbsDir := filepath.Join(f.hubDir, libfs.MetaDirName, "thumbs")
	if err := os.MkdirAll(thumbsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if regularFileWithin(thumbsDir, outsideFile) {
		t.Fatal("thumbs 目录外的文件绝不能当缩略图返回")
	}
}

// MARK: - 小工具

// waitFor 轮询等待条件成立（有超时上限，避免测试卡死）。
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

// containsReason 判断状态变更通知里是否出现过某原因。
func containsReason(reasons []string, want string) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

// TestServiceBindableByMygoIPC 验证门面能被 mygo.BindAs 直接绑定给 Vue 前端：
// 任一导出方法的入参/返回值不可 JSON 编码时，BindAs 会 panic，必须在这里提前拦住。
func TestServiceBindableByMygoIPC(t *testing.T) {
	f := newFixture(t)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("mygo.BindAs 绑定能力门面失败（存在不可编码的方法签名）: %v", r)
		}
	}()
	mygo.BindAs("Assetry", f.svc)
}

func TestReviewFixes_ConsecutiveSaveReadOnlyJournalCollectionAndBanner(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 1. 连续两次 SaveTextFile 必须无缝复用返回的新基线；外部改动后仍能检出冲突并另存副本
	note := f.itemByRel(f.shelfUID, "note.md")
	snap0, err := f.svc.ReadTextFile(ctx, note.ID)
	if err != nil {
		t.Fatalf("首次读取文本基线失败: %v", err)
	}
	snap1, err := f.svc.SaveTextFile(ctx, SaveTextRequest{
		ItemID:   note.ID,
		Content:  "# 第一次保存\n内容 A",
		Expected: TextBaselineDTO{Size: snap0.Size, MtimeNs: snap0.MtimeNs, Sha256: snap0.Sha256},
	})
	if err != nil {
		t.Fatalf("第一次保存失败: %v", err)
	}
	snap2, err := f.svc.SaveTextFile(ctx, SaveTextRequest{
		ItemID:   note.ID,
		Content:  "# 第二次保存\n内容 B",
		Expected: TextBaselineDTO{Size: snap1.Size, MtimeNs: snap1.MtimeNs, Sha256: snap1.Sha256},
	})
	if err != nil {
		t.Fatalf("连续第二次保存不应报冲突: %v", err)
	}
	if snap2.Content != "# 第二次保存\n内容 B" {
		t.Fatalf("第二次保存正文不符: %q", snap2.Content)
	}
	if err := os.WriteFile(f.absPath(f.shelfDir, "note.md"), []byte("外部编辑器改写"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveTextFile(ctx, SaveTextRequest{
		ItemID:   note.ID,
		Content:  "# 第三次冲突保存",
		Expected: TextBaselineDTO{Size: snap2.Size, MtimeNs: snap2.MtimeNs, Sha256: snap2.Sha256},
	}); err == nil || !strings.Contains(err.Error(), "conflict:") {
		t.Fatalf("外部修改后必须检出 conflict 错误，实际: %v", err)
	}
	copyDTO, err := f.svc.SaveTextFileCopy(ctx, SaveTextRequest{ItemID: note.ID, Content: "# 冲突副本正文"})
	if err != nil || copyDTO.ItemID == "" || copyDTO.ItemID == note.ID {
		t.Fatalf("另存冲突副本失败: dto=%+v err=%v", copyDTO, err)
	}

	// 2. 只读挂载内的文本文件必须可读且不可保存
	roDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(roDir, "readme.md"), []byte("# 只读文档\n可阅读"), 0o644); err != nil {
		t.Fatal(err)
	}
	roMount, err := f.svc.AddMount(ctx, AddMountRequest{Path: roDir, DisplayName: "只读库", Capability: string(model.MountCapabilityReadOnly)})
	if err != nil {
		t.Fatalf("挂载只读目录失败: %v", err)
	}
	if _, err := f.store.ReconcileMount(roMount.UID); err != nil {
		t.Fatalf("扫描只读目录失败: %v", err)
	}
	roItem := f.itemByRel(roMount.UID, "readme.md")
	roDetail, err := f.svc.GetItem(ctx, roItem.ID)
	if err != nil || roDetail.CanEditText {
		t.Fatalf("只读目录条目 CanEditText 应为 false: detail=%+v err=%v", roDetail, err)
	}
	roSnap, err := f.svc.ReadTextFile(ctx, roItem.ID)
	if err != nil || !strings.Contains(roSnap.Content, "可阅读") {
		t.Fatalf("只读目录文本应允许阅读: snap=%+v err=%v", roSnap, err)
	}
	if _, err := f.svc.SaveTextFile(ctx, SaveTextRequest{
		ItemID:   roItem.ID,
		Content:  "尝试写入只读目录",
		Expected: TextBaselineDTO{Size: roSnap.Size, MtimeNs: roSnap.MtimeNs, Sha256: roSnap.Sha256},
	}); err == nil {
		t.Fatal("只读目录保存文本必须被拒绝")
	}

	// 3. JournalToday 追加正文成功，且当挂载切为只读后必须透传写入失败而非静默成功
	journal, err := f.svc.CreateNote(ctx, CreateNoteRequest{MountUID: f.shelfUID, Title: "晨间记录", Body: "第一段日记", JournalToday: true})
	if err != nil {
		t.Fatalf("创建带正文今日日记失败: %v", err)
	}
	jDisk, err := os.ReadFile(f.absPath(f.shelfDir, journal.RelativePath))
	if err != nil || !strings.Contains(string(jDisk), "第一段日记") {
		t.Fatalf("今日日记正文未落盘: content=%q err=%v", string(jDisk), err)
	}
	// 损坏/删除底层文件使 ReadEditableTextItem 报错，验证 CreateNote 不再静默吞错
	if err := os.Remove(f.absPath(f.shelfDir, journal.RelativePath)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.absPath(f.shelfDir, journal.RelativePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateNote(ctx, CreateNoteRequest{MountUID: f.shelfUID, Body: "追加失败验证", JournalToday: true}); err == nil {
		t.Fatal("今日日记无法读取/写入时必须返回明确错误，禁止静默吞错")
	}

	// 4. 收藏夹条目可正常删除并撤回
	colNote, err := f.svc.CreateNote(ctx, CreateNoteRequest{Title: "待删收藏", Body: "收藏正文"})
	if err != nil {
		t.Fatalf("新建收藏笔记失败: %v", err)
	}
	delRes, err := f.svc.DeleteItems(ctx, DeleteItemsRequest{ItemIDs: []string{colNote.ID}})
	if err != nil || delRes.Outcome != "performed" || !delRes.CanUndo {
		t.Fatalf("收藏夹条目应允许直接删除并可撤回: res=%+v err=%v", delRes, err)
	}
	undoRes, err := f.svc.UndoDelete(ctx)
	if err != nil || !undoRes.Restored {
		t.Fatalf("收藏夹删除撤回失败: res=%+v err=%v", undoRes, err)
	}

	// 5. GetBootstrap 在热缓存命中时也应透出最新 BannerToast
	banner := "本地桥接端口被占用"
	f.svc.sys.GetBannerToast = func() string { return banner }
	b1, err := f.svc.GetBootstrap(ctx)
	if err != nil || b1.BannerToast != banner {
		t.Fatalf("首次 GetBootstrap 未返回 BannerToast: got=%q err=%v", b1.BannerToast, err)
	}
	banner = "异步收容完成"
	b2, err := f.svc.GetBootstrap(ctx)
	if err != nil || b2.BannerToast != banner {
		t.Fatalf("缓存命中时 GetBootstrap 应返回最新 BannerToast: got=%q err=%v", b2.BannerToast, err)
	}
}

// TestSearchPaginationPagesAndRevisionInvalidation 验证真分页：首页/翻页/尾页/越界 offset、
// 默认每页 300 与 revision 变化失效（017 M1-A3）。
func TestSearchPaginationPagesAndRevisionInvalidation(t *testing.T) {
	ctx := context.Background()

	// 小夹具：页间不重叠、尾页 NextOffset=-1、越界返回空切片、负 offset 归零。
	f := newFixture(t)
	page1, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("首页搜索失败: %v", err)
	}
	if len(page1.Groups) != 2 || page1.Total < 4 || page1.NextOffset != 2 {
		t.Fatalf("首页分页不符: groups=%d total=%d next=%d", len(page1.Groups), page1.Total, page1.NextOffset)
	}
	rev1, err := strconv.ParseInt(page1.Revision, 10, 64)
	if err != nil || rev1 != f.store.ReadRevision() {
		t.Fatalf("Revision 应为库修订的十进制字符串：%q err=%v storeRev=%d", page1.Revision, err, f.store.ReadRevision())
	}
	page2, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 2, Offset: page1.NextOffset})
	if err != nil || len(page2.Groups) == 0 || page2.Revision != page1.Revision {
		t.Fatalf("翻页失败或修订漂移: %+v err=%v", page2, err)
	}
	for _, g1 := range page1.Groups {
		for _, g2 := range page2.Groups {
			if g1.Key == g2.Key {
				t.Fatalf("相邻页面出现重复组键：%q", g1.Key)
			}
		}
	}
	tail, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 2, Offset: page1.Total - 1})
	if err != nil || len(tail.Groups) != 1 || tail.NextOffset != -1 || tail.Total != page1.Total {
		t.Fatalf("尾页不符: %+v err=%v", tail, err)
	}
	beyond, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 2, Offset: page1.Total + 100})
	if err != nil || beyond.Groups == nil || len(beyond.Groups) != 0 || beyond.NextOffset != -1 || beyond.Total != page1.Total {
		t.Fatalf("越界 offset 应返回空非 nil 切片且 NextOffset=-1：%+v err=%v", beyond, err)
	}
	neg, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 2, Offset: -5})
	if err != nil || len(neg.Groups) != 2 || neg.Groups[0].Key != page1.Groups[0].Key {
		t.Fatalf("负 offset 应归零同首页：%+v err=%v", neg, err)
	}

	// 默认每页 300：合成 350 条时首页回 300 组且 NextOffset=300。
	_, st, svc, runner, _ := setupSyntheticHub(t, 350)
	defer func() {
		st.Close()
		close(runner.jobs)
	}()
	first, err := svc.Search(ctx, SearchRequest{Scope: "all"})
	if err != nil {
		t.Fatalf("合成库首页失败: %v", err)
	}
	if len(first.Groups) != defaultSearchLimit || first.Total < 350 || first.NextOffset != defaultSearchLimit {
		t.Fatalf("默认分页应为 %d 组：groups=%d total=%d next=%d", defaultSearchLimit, len(first.Groups), first.Total, first.NextOffset)
	}

	// 修订失效：写入后同键查询 revision 推进且翻页缓存不返回旧修订结果。
	beforeRev := first.Revision
	someItem := st.Items()[0]
	st.UpdateTitle(someItem.ID, "修订失效探针标题")
	after, err := svc.Search(ctx, SearchRequest{Scope: "all", Limit: 5, Offset: 0})
	if err != nil || after.Revision == beforeRev {
		t.Fatalf("写入后 Revision 应变化：before=%q after=%q err=%v", beforeRev, after.Revision, err)
	}
	revAfter, _ := strconv.ParseInt(after.Revision, 10, 64)
	if revAfter <= rev1 && beforeRev == page1.Revision {
		t.Fatalf("修订应单调推进：%q", after.Revision)
	}
	// 单页上限钳制：Limit 超上限按 1000 截断（合成库不足千条时以 total 为准且不报错）。
	capped, err := svc.Search(ctx, SearchRequest{Scope: "all", Limit: 99999})
	if err != nil || capped.NextOffset != -1 || len(capped.Groups) != capped.Total {
		t.Fatalf("超限 Limit 应钳制到上限并返回全量尾页：groups=%d total=%d next=%d err=%v", len(capped.Groups), capped.Total, capped.NextOffset, err)
	}
}

// TestSaveSmartViewsValidation 验证智能视图限额/去重校验与回调落盘（017 M1-B3）。
func TestSaveSmartViewsValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var received []SmartViewPresetDTO
	svc := NewService(Options{
		Store:     f.store,
		RunOnMain: f.runner.runOnMain,
		Preference: PreferenceHooks{
			SaveSmartViews: func(views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error) {
				received = views
				return views, nil
			},
		},
	})
	valid := []SmartViewPresetDTO{{ID: "sv-1", Name: "视图一", Scope: "all"}}
	saved, err := svc.SaveSmartViews(ctx, valid)
	if err != nil || len(saved) != 1 || len(received) != 1 {
		t.Fatalf("合法保存应成功并回调: saved=%+v received=%+v err=%v", saved, received, err)
	}
	if saved[0].Exts == nil || saved[0].Tags == nil {
		t.Fatalf("返回 DTO 的 exts/tags 应非 nil: %+v", saved[0])
	}

	cases := []struct {
		name  string
		views []SmartViewPresetDTO
	}{
		{"名称为空", []SmartViewPresetDTO{{ID: "a", Name: "  "}}},
		{"名称超 40 码点", []SmartViewPresetDTO{{ID: "a", Name: strings.Repeat("字", 41)}}},
		{"缺少 id", []SmartViewPresetDTO{{ID: "", Name: "无名"}}},
		{"id 重复", []SmartViewPresetDTO{{ID: "dup", Name: "甲"}, {ID: "dup", Name: "乙"}}},
	}
	for _, tc := range cases {
		if _, err := svc.SaveSmartViews(ctx, tc.views); err == nil {
			t.Fatalf("%s 应被拒绝", tc.name)
		}
	}
	tooMany := make([]SmartViewPresetDTO, 101)
	for i := range tooMany {
		tooMany[i] = SmartViewPresetDTO{ID: fmt.Sprintf("sv-%d", i), Name: fmt.Sprintf("视图%d", i)}
	}
	if _, err := svc.SaveSmartViews(ctx, tooMany); err == nil {
		t.Fatal("超过 100 条应被拒绝")
	}
	received = nil
	edge := []SmartViewPresetDTO{{ID: "edge", Name: strings.Repeat("字", 40)}}
	if _, err := svc.SaveSmartViews(ctx, edge); err != nil || len(received) != 1 {
		t.Fatalf("恰好 40 字应允许保存: err=%v received=%v", err, received)
	}
}

// TestWatchDocumentFacadeWiring 验证 WatchDocument 把条目解析为绝对路径后回调、空串停止（017 M1-B1）。
func TestWatchDocumentFacadeWiring(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	type watchCall struct{ itemID, absPath string }
	var calls []watchCall
	svc := NewService(Options{
		Store:     f.store,
		RunOnMain: f.runner.runOnMain,
		System: SystemHooks{
			WatchDocument: func(itemID, absPath string) {
				calls = append(calls, watchCall{itemID: itemID, absPath: absPath})
			},
		},
	})
	note := f.itemByRel(f.shelfUID, "note.md")
	if err := svc.WatchDocument(ctx, note.ID); err != nil {
		t.Fatalf("启停监听失败: %v", err)
	}
	// macOS 临时目录经真实路径解析（/private 前缀），期望值取库内解析结果。
	wantAbs := f.store.ItemAbsPath(note)
	if len(calls) != 1 || calls[0].itemID != note.ID || calls[0].absPath != wantAbs {
		t.Fatalf("回调参数不符: %+v want %s/%s", calls, note.ID, wantAbs)
	}
	if err := svc.WatchDocument(ctx, ""); err != nil {
		t.Fatalf("空串停止失败: %v", err)
	}
	if len(calls) != 2 || calls[1].itemID != "" || calls[1].absPath != "" {
		t.Fatalf("空串应回调停止: %+v", calls)
	}
	if err := svc.WatchDocument(ctx, "不存在的条目"); err == nil {
		t.Fatal("不存在条目应报错而不是静默成功")
	}
}
