package appui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"assetry/internal/core/bridge"
	"assetry/internal/core/ingest"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

// bridgeIngestHooks 仅供单测注入两段式桥接替身，生产环境恒为 nil 并直连 core 契约函数。
type bridgeIngestHooks struct {
	ingestClipContext  func(ctx context.Context, in model.ExternalClipInput) (model.AssetItem, error)
	beginImageTicket   func(ctx context.Context) (*ingest.IngestTicket, error)
	prepareImage       func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error)
	commitImage        func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error)
	discardPrepared    func(prep *ingest.PreparedIngest) error
	lookupExternal     func(ctx context.Context, source string, externalIDs []string) (map[string]model.ExternalExistingState, error)
	prepareSyncImage   func(ctx context.Context, ticket *ingest.IngestTicket, item model.ExternalSyncItem) (*ingest.PreparedIngest, error)
	syncOneBookmark    func(ctx context.Context, batch model.ExternalSyncBatch, item model.ExternalSyncItem, prep *ingest.PreparedIngest) (string, error)
	onAfterBridgeWrite func()
}

// bridgeState 汇总浏览器扩展本地桥接的运行期状态（只在主线程读写）。
type bridgeState struct {
	// server 为 nil 表示桥接未启动（端口被占用、凭证文件损坏或测试环境）。
	server *bridge.Server
	// pairing 是当前等待用户在主机窗口拍板的配对请求。
	pairing *bridgePairingPrompt
	// dispatch 供测试注入「主线程执行器」，生产为 nil（走 mygo.RunOnMain）。
	dispatch func(func())
	// dispatchDelay 仅单测使用：闭包已开始执行后额外等待一段时间，
	// 用来验证「闭包已开始执行时 handler 等它跑完，不中途报 500」。
	dispatchDelay time.Duration
	// ingestHooks 仅供单测注入 B7/B8 两段式钩子，生产为 nil。
	ingestHooks *bridgeIngestHooks
	// pairingPath / port 供测试注入；生产由 DefaultPairingPath 与环境变量解析。
	pairingPath string
	port        int
	// runtimePortPath 供测试注入 bridge-runtime.json 路径；生产由 DefaultRuntimePortPath 解析，
	// 测试若只注入 pairingPath 而不注入本字段，则保持空串，避免写本机配置目录。
	runtimePortPath string
}

// bridgePairingPrompt 是一条等待用户确认的扩展配对请求。
type bridgePairingPrompt struct {
	clientName  string
	extensionID string
	respond     chan bool
}

// startBridgeServer 在应用就绪后启动本地桥接服务；失败只提示，不影响应用其他功能。
func (a *AppController) startBridgeServer() {
	if a.store == nil {
		return
	}
	port := a.bridge.port
	explicit := port != 0
	if port == 0 {
		resolved, isExplicit, err := bridge.ResolvePortFromEnv()
		if err != nil {
			a.view.MainBannerToast = "本地桥接端口配置无效：" + err.Error()
			a.invalidateAll()
			return
		}
		port = resolved
		explicit = isExplicit
	}
	path := a.bridge.pairingPath
	if path == "" {
		resolved, err := bridge.DefaultPairingPath()
		if err != nil {
			a.view.MainBannerToast = "浏览器扩展桥接启动失败：" + err.Error()
			a.invalidateAll()
			return
		}
		path = resolved
	}
	runtimePortPath := a.bridge.runtimePortPath
	if runtimePortPath == "" && a.bridge.pairingPath == "" {
		if resolved, err := bridge.DefaultRuntimePortPath(); err == nil {
			runtimePortPath = resolved
		} else {
			log.Printf("assetry/bridge: 无法确定运行时端口文件路径，跳过写入: %v", err)
		}
	}

	server, err := bridge.New(bridge.Options{
		Port:            port,
		RuntimePortPath: runtimePortPath,
		PairingPath:     path,
		Backend:         &bridgeBackend{ctrl: a},
		Approver:        &bridgePairApprover{ctrl: a},
	})
	if err != nil {
		a.view.MainBannerToast = "浏览器扩展桥接启动失败：" + err.Error()
		a.invalidateAll()
		return
	}
	if err := server.Start(); err != nil {
		// 端口被占用（显式锁定）或动态区间探测失败时绝不崩溃：应用照常运行，主窗明确提示扩展暂不可用
		log.Printf("assetry/bridge: 启动本地桥接失败: %v", err)
		if explicit {
			a.view.MainBannerToast = fmt.Sprintf("本地桥接端口 %d 被占用，浏览器扩展暂不可用", port)
		} else {
			a.view.MainBannerToast = "本地桥接启动失败，浏览器扩展暂不可用"
		}
		a.invalidateAll()
		return
	}
	// 动态顺延到其他端口时不弹占用警告横幅，仅记录实际监听端口。
	log.Printf("assetry/bridge: 本地桥接已监听 127.0.0.1:%d", server.Port())
	a.bridge.server = server
}

// stopBridgeServer 在退出前关闭桥接服务：待确认的配对按拒绝处理。
func (a *AppController) stopBridgeServer() {
	if a.bridge.pairing != nil {
		a.resolveBridgePairing(false)
	}
	if server := a.bridge.server; server != nil {
		server.Stop()
		a.bridge.server = nil
	}
}

// disconnectBrowserExtensions 撤销全部已配对的浏览器扩展（应用菜单入口）。
func (a *AppController) disconnectBrowserExtensions() {
	server := a.bridge.server
	if server == nil {
		if a.store != nil {
			a.view.MainBannerToast = "浏览器扩展桥接未运行，没有可断开的连接"
		}
		a.invalidateAll()
		return
	}
	removed, err := server.RevokeAll()
	switch {
	case err != nil:
		a.view.MainBannerToast = "断开浏览器扩展连接失败：" + err.Error()
	case removed == 0:
		a.view.MainBannerToast = "当前没有已连接的浏览器扩展"
	default:
		a.view.MainBannerToast = fmt.Sprintf("已断开 %d 个浏览器扩展连接", removed)
	}
	a.invalidateAll()
}

// runBridgeOnMain 把闭包投递到主线程执行并等待完成；返回 false 表示主线程不可用。
func (a *AppController) runBridgeOnMain(fn func()) bool {
	if fn == nil {
		return false
	}
	if a.bridge.dispatch != nil {
		a.bridge.dispatch(fn)
		return true
	}
	if a.quittingAtomic.Load() {
		return false
	}
	ran := false
	mygo.RunOnMain(func() {
		ran = true
		fn()
	})
	return ran
}

// runBridgeOnMainCall 把闭包投递到主线程执行并等待完成；闭包用 call.Guard 包裹，
// 因此在真正开始执行前被取消时什么都不做。返回 false 表示主线程不可用。
func (a *AppController) runBridgeOnMainCall(call *bridge.Call, fn func()) bool {
	if fn == nil {
		return false
	}
	delay := a.bridge.dispatchDelay
	guarded := func() {
		call.Guard(func() {
			if delay > 0 {
				time.Sleep(delay)
			}
			fn()
		})
	}
	if a.bridge.dispatch != nil {
		a.bridge.dispatch(guarded)
		return true
	}
	if a.quittingAtomic.Load() {
		return false
	}
	ran := false
	mygo.RunOnMain(func() {
		ran = true
		guarded()
	})
	return ran
}

// runBridgeOnMainReadOnly 在主线程执行阶段 0 只读查询/取票，不调用 call.Guard（绝不提前置 started=true），
// 避免外层在后续 PhaseStorage 阶段因 started=true 无法在超时时取消。
// 开始前检查 call.Canceled() 与 ctx.Err()，若在排队等待期间 ctx 结束则立即返回。
func (a *AppController) runBridgeOnMainReadOnly(ctx context.Context, call *bridge.Call, fn func() error) error {
	if fn == nil {
		return nil
	}
	if call != nil && call.Canceled() {
		return bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试")
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if a.bridge.dispatch == nil && a.quittingAtomic.Load() {
		return bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试")
	}

	delay := a.bridge.dispatchDelay
	ch := make(chan error, 1)
	go func() {
		var runErr error
		ok := a.runBridgeOnMain(func() {
			if call != nil && call.Canceled() {
				runErr = bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试")
				return
			}
			if ctx != nil && ctx.Err() != nil {
				runErr = ctx.Err()
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			if (call != nil && call.Canceled()) || (ctx != nil && ctx.Err() != nil) {
				if ctx != nil && ctx.Err() != nil {
					runErr = ctx.Err()
				} else {
					runErr = bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试")
				}
				return
			}
			runErr = fn()
		})
		if !ok {
			ch <- bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试")
			return
		}
		ch <- runErr
	}()

	if ctx == nil {
		return <-ch
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runOnMainWithin 在给定 timeout 内把 fn 经 call.Guard 投递到主线程执行：
//   - 到点尚未开始执行：call.Cancel() 成功撤销，立即返回超时错误（保证零写入）；
//   - 已经开始执行：等待其跑完返回真实结果，避免「已写入却报超时」。
func (a *AppController) runOnMainWithin(call *bridge.Call, timeout time.Duration, fn func()) error {
	if fn == nil {
		return nil
	}
	if call == nil {
		call = bridge.NewCall()
	}
	if timeout <= 0 {
		call.Cancel()
		return bridge.Errorf(500, "main_thread_timeout", "桌面端处理超时，本次未写入，下次同步会重试")
	}

	done := make(chan bool, 1)
	go func() {
		done <- a.runBridgeOnMainCall(call, fn)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ok := <-done:
		if !ok {
			return bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试")
		}
		if call.Canceled() && !call.Started() {
			return bridge.Errorf(500, "main_thread_timeout", "桌面端处理超时，本次未写入，下次同步会重试")
		}
		return nil
	case <-timer.C:
		if call.Cancel() {
			return bridge.Errorf(500, "main_thread_timeout", "桌面端处理超时，本次未写入，下次同步会重试")
		}
		ok := <-done
		if !ok {
			return bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试")
		}
		return nil
	}
}

// runBridgeOnMainErr 是 runBridgeOnMainCall 的带错误版本：主线程不可用时返回 500。
// call 用于让调用方在等待超时时取消尚未开始执行的闭包，保证「报失败」时库里一定没写入。
func (a *AppController) runBridgeOnMainErr(call *bridge.Call, fn func() error) error {
	var callErr error
	if !a.runBridgeOnMainCall(call, func() { callErr = fn() }) {
		return bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试")
	}
	return callErr
}

// requestBridgePairing 弹出主窗确认卡并阻塞等待用户拍板（由 HTTP handler 调用，非主线程）。
func (a *AppController) requestBridgePairing(req bridge.PairingRequest, timeout time.Duration) bool {
	reply := make(chan bool, 1)
	if !a.runBridgeOnMain(func() {
		a.bridge.pairing = &bridgePairingPrompt{
			clientName:  req.ClientName,
			extensionID: req.ExtensionID,
			respond:     reply,
		}
		if a.store != nil {
			a.view.MainBannerToast = "浏览器扩展请求连接 assetry，请确认是否允许"
		}
		// 主窗可能被隐藏：配对必须让用户真正看到确认卡
		a.showVueMainWindow()
		a.notifyVueStateChanged("bridge:pairing")
		a.invalidateAll()
	}) {
		return false
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case approved := <-reply:
		return approved
	case <-timer.C:
		a.runBridgeOnMain(func() {
			if a.bridge.pairing != nil && a.bridge.pairing.respond == reply {
				a.bridge.pairing = nil
				if a.store != nil {
					a.view.MainBannerToast = "浏览器扩展配对请求已超时（60 秒内未确认）"
				}
				a.notifyVueStateChanged("bridge:pairing_timeout")
				a.invalidateAll()
			}
		})
		return false
	}
}

// resolveBridgePairing 记录用户的允许/拒绝决定并收起确认卡（主线程）。
func (a *AppController) resolveBridgePairing(approved bool) {
	prompt := a.bridge.pairing
	if prompt == nil {
		return
	}
	a.bridge.pairing = nil
	select {
	case prompt.respond <- approved:
	default:
	}
	if a.store != nil {
		if approved {
			a.view.MainBannerToast = fmt.Sprintf("已允许浏览器扩展「%s」连接", prompt.clientName)
		} else {
			a.view.MainBannerToast = "已拒绝浏览器扩展的配对请求"
		}
	}
	a.notifyVueStateChanged("bridge:pairing_resolved")
	a.invalidateAll()
}

// refreshAfterBridgeWrite 让桥接写入的条目立刻出现在界面并进入 OCR / 缩略图 / AI 标题队列（主线程）。
func (a *AppController) refreshAfterBridgeWrite() {
	if a.bridge.ingestHooks != nil && a.bridge.ingestHooks.onAfterBridgeWrite != nil {
		a.bridge.ingestHooks.onAfterBridgeWrite()
	}
	a.notifyVueStateChanged("bridge:write")
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
}

// refreshAfterBridgeWriteAsync 在批处理结束后异步切回主线程合并刷新界面一次（修复 P1 #12）。
func (a *AppController) refreshAfterBridgeWriteAsync() {
	if a.ingestDispatch != nil {
		a.ingestDispatch(func() {
			a.refreshAfterBridgeWrite()
		})
		return
	}
	if a.bridge.dispatch != nil {
		a.bridge.dispatch(func() {
			a.refreshAfterBridgeWrite()
		})
		return
	}
	if a.quittingAtomic.Load() {
		return
	}
	mygo.RunOnMain(func() {
		a.refreshAfterBridgeWrite()
	})
}

// bridgeBackend 把桥接调用包装成「主线程闭包」，HTTP handler 不直接碰 SQLite。
type bridgeBackend struct {
	ctrl *AppController
}

// LibraryStatus 返回库状态与展示名。
func (b *bridgeBackend) LibraryStatus(call *bridge.Call) (bridge.StatusPayload, error) {
	var payload bridge.StatusPayload
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			payload = bridge.StatusPayload{LibraryStatus: string(model.BridgeLibraryUnmounted)}
			return nil
		}
		status, name := b.ctrl.store.BridgeStatus()
		payload = bridge.StatusPayload{LibraryStatus: string(status), LibraryName: name}
		return nil
	})
	return payload, err
}

func (b *bridgeBackend) ingestExternalClipContext(ctx context.Context, in model.ExternalClipInput) (model.AssetItem, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.ingestClipContext != nil {
		return h.ingestClipContext(ctx, in)
	}
	return b.ctrl.store.IngestExternalClipContext(ctx, in)
}

func (b *bridgeBackend) beginExternalImageTicket(ctx context.Context) (*ingest.IngestTicket, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.beginImageTicket != nil {
		return h.beginImageTicket(ctx)
	}
	return b.ctrl.store.BeginExternalImageTicket(ctx)
}

func (b *bridgeBackend) prepareExternalImage(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.prepareImage != nil {
		return h.prepareImage(ctx, ticket, in)
	}
	return ingest.PrepareExternalImage(ctx, ticket, in)
}

func (b *bridgeBackend) commitExternalImage(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.commitImage != nil {
		return h.commitImage(ctx, prep)
	}
	return b.ctrl.store.CommitExternalImage(ctx, prep)
}

func (b *bridgeBackend) discardPreparedIngest(prep *ingest.PreparedIngest) error {
	if prep == nil {
		return nil
	}
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.discardPrepared != nil {
		return h.discardPrepared(prep)
	}
	return ingest.DiscardPreparedIngest(prep)
}

func (b *bridgeBackend) lookupExternalRecords(ctx context.Context, source string, externalIDs []string) (map[string]model.ExternalExistingState, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.lookupExternal != nil {
		return h.lookupExternal(ctx, source, externalIDs)
	}
	return b.ctrl.store.LookupExternalRecords(ctx, source, externalIDs)
}

func (b *bridgeBackend) prepareExternalSyncImage(ctx context.Context, ticket *ingest.IngestTicket, item model.ExternalSyncItem) (*ingest.PreparedIngest, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.prepareSyncImage != nil {
		return h.prepareSyncImage(ctx, ticket, item)
	}
	return ingest.PrepareExternalSyncImage(ctx, ticket, item)
}

func (b *bridgeBackend) syncOneExternalXBookmark(ctx context.Context, batch model.ExternalSyncBatch, item model.ExternalSyncItem, prep *ingest.PreparedIngest) (string, error) {
	if h := b.ctrl.bridge.ingestHooks; h != nil && h.syncOneBookmark != nil {
		return h.syncOneBookmark(ctx, batch, item, prep)
	}
	return b.ctrl.store.SyncOneExternalXBookmark(ctx, batch, item, prep)
}

// Clip 收容一条浏览器剪藏：
//   - link / note 只写 SQLite，直接经主线程 IngestExternalClipContext 限期写入；
//   - image 走 B8 三段式：主线程只读取票 → handler 协程 PhaseStorage 写盘准备 → 主线程极短提交，
//     超时或提交失败由 handler 协程调用 DiscardPreparedIngest 清理磁盘残留。
func (b *bridgeBackend) Clip(call *bridge.Call, req bridge.ClipRequest) (string, error) {
	reqCtx := req.Ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	in := model.ExternalClipInput{
		Kind:       req.Kind,
		URL:        req.URL,
		SourceURL:  req.SourceURL,
		Title:      req.Title,
		Note:       req.Note,
		Body:       req.Body,
		FileName:   req.FileName,
		ImageBytes: req.ImageBytes,
	}

	if !strings.EqualFold(strings.TrimSpace(req.Kind), "image") {
		var itemID string
		err := b.ctrl.runBridgeOnMainErr(call, func() error {
			if b.ctrl.store == nil {
				return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
			}
			item, err := b.ingestExternalClipContext(reqCtx, in)
			if err != nil {
				return bridgeErrorFromCore(err)
			}
			itemID = item.ID
			b.ctrl.refreshAfterBridgeWrite()
			return nil
		})
		return itemID, err
	}

	// 阶段 0：主线程只读取票（不调用 call.Guard，不占 started，避免后续写盘阶段超时不可撤销）。
	var ticket *ingest.IngestTicket
	if err := b.ctrl.runBridgeOnMainReadOnly(reqCtx, call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		t, tErr := b.beginExternalImageTicket(reqCtx)
		if tErr != nil {
			return bridgeErrorFromCore(tErr)
		}
		ticket = t
		return nil
	}); err != nil {
		return "", bridgeErrorFromContext(err, call)
	}

	if ticket == nil {
		return "", bridge.Errorf(500, "internal_error", "获取图片收容票据失败，本次未写入，可重试")
	}

	// 阶段 1：当前 HTTP handler 协程执行写盘准备（切到 PhaseStorage，超时返回 storage_write_timeout）。
	call.SetPhase(bridge.PhaseStorage)
	prep, err := b.prepareExternalImage(reqCtx, ticket, in)
	if err != nil {
		var discardErr error
		if prep != nil {
			discardErr = b.discardPreparedIngest(prep)
			b.ctrl.reportBridgeCleanupError(discardErr)
		}
		return "", appendCleanupErrToBridgeError(bridgeErrorFromStorage(err, call), discardErr)
	}
	if call.Canceled() || reqCtx.Err() != nil {
		discardErr := b.discardPreparedIngest(prep)
		b.ctrl.reportBridgeCleanupError(discardErr)
		return "", appendCleanupErrToBridgeError(bridgeErrorFromStorage(reqCtx.Err(), call), discardErr)
	}

	// 阶段 2：切回主线程提交 SQLite 元数据；若超时取消或提交失败，由当前协程清理落位副本。
	call.SetPhase(bridge.PhaseMainThread)
	var (
		itemID    string
		commitErr error
		committed bool
	)
	ok := b.ctrl.runBridgeOnMainCall(call, func() {
		if b.ctrl.store == nil {
			commitErr = bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
			return
		}
		item, err := b.commitExternalImage(reqCtx, prep)
		if err != nil {
			commitErr = bridgeErrorFromCore(err)
			return
		}
		itemID = item.ID
		committed = true
		b.ctrl.refreshAfterBridgeWrite()
	})
	if !ok {
		discardErr := b.discardPreparedIngest(prep)
		b.ctrl.reportBridgeCleanupError(discardErr)
		return "", appendCleanupErrToBridgeError(bridge.Errorf(500, "main_thread_unavailable", "assetry 主线程尚未就绪，本次未写入，可重试"), discardErr)
	}
	if !committed {
		discardErr := b.discardPreparedIngest(prep)
		b.ctrl.reportBridgeCleanupError(discardErr)
		if commitErr != nil {
			return "", appendCleanupErrToBridgeError(commitErr, discardErr)
		}
		return "", appendCleanupErrToBridgeError(bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试"), discardErr)
	}
	return itemID, nil
}

// ExistingTweetIDs 返回已完整归档的推文 ID。
func (b *bridgeBackend) ExistingTweetIDs(call *bridge.Call, tweetIDs []string) ([]string, error) {
	var existing []string
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		ids, err := b.ctrl.store.ExistingXBookmarkTweetIDs(tweetIDs)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		existing = ids
		return nil
	})
	if err != nil {
		return nil, err
	}
	if existing == nil {
		existing = []string{}
	}
	return existing, nil
}

// ExistingExternalIDs 返回给定 external_id 中已存在的部分（代下载大图前去重）。
func (b *bridgeBackend) ExistingExternalIDs(call *bridge.Call, source string, externalIDs []string) ([]string, error) {
	var existing []string
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		ids, err := b.ctrl.store.ExistingExternalIDs(source, externalIDs)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		existing = ids
		return nil
	})
	if err != nil {
		return nil, err
	}
	if existing == nil {
		existing = []string{}
	}
	return existing, nil
}

const bridgeSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"

// SyncBookmarks 按 B7 两段式幂等写入一批 X 书签：
//   - 入口先 MarkStarted，确保外层等待批次按自身截止时间（batch.Ctx）收尾；
//   - 阶段 0 主线程只读拿取写盘票据与批量去重表；
//   - 逐条在 handler 协程准备新图，再为每条单独建 itemCall 经 runOnMainWithin 提交；
//   - 整批结束后若有新增或更新，异步合并刷新主界面一次。
func (b *bridgeBackend) SyncBookmarks(call *bridge.Call, batch bridge.SyncBatch) (bridge.SyncResult, error) {
	result := bridge.SyncResult{Errors: []bridge.ItemError{}}
	if !call.MarkStarted() {
		return result, bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试")
	}

	coreBatch := toCoreSyncBatch(batch)
	source := strings.TrimSpace(coreBatch.Source)
	if source == "" {
		source = model.ExternalSourceXBookmark
	}
	if source != model.ExternalSourceXBookmark {
		return result, bridge.Errorf(400, "invalid_parameter", "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source)
	}
	coreBatch.Source = source

	batchCtx := batch.Ctx
	if batchCtx == nil {
		batchCtx = context.Background()
	}
	if batchCtx.Err() != nil {
		appendBridgeSyncDeadlineErrors(&result, coreBatch.Items)
		return result, nil
	}

	extIDs := make([]string, 0, len(coreBatch.Items))
	for _, item := range coreBatch.Items {
		if id := strings.TrimSpace(item.ExternalID); id != "" {
			extIDs = append(extIDs, id)
		}
	}

	// 阶段 0：主线程只读拿票与批量去重查询（不调用外层 call.Guard）。
	var (
		ticket      *ingest.IngestTicket
		existingMap map[string]model.ExternalExistingState
	)
	stage0Err := b.ctrl.runBridgeOnMainReadOnly(batchCtx, nil, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		t, err := b.beginExternalImageTicket(batchCtx)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		existing, err := b.lookupExternalRecords(batchCtx, source, extIDs)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		ticket = t
		existingMap = existing
		return nil
	})
	if stage0Err != nil {
		if errors.Is(stage0Err, context.DeadlineExceeded) || errors.Is(stage0Err, context.Canceled) || batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items)
			return result, nil
		}
		return result, stage0Err
	}
	if existingMap == nil {
		existingMap = make(map[string]model.ExternalExistingState)
	}

	if ticket == nil {
		return result, bridge.Errorf(500, "internal_error", "获取书签同步票据失败，本次未写入，可重试")
	}

	// 逐条处理：新图片在当前 handler 协程写盘准备，再每条独立 itemCall 提交主线程。
	for index, item := range coreBatch.Items {
		if batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[index:])
			break
		}
		if item.PrepareError != "" {
			result.Failed++
			result.Errors = append(result.Errors, bridge.ItemError{
				ExternalID: item.ExternalID,
				Message:    item.PrepareError,
			})
			continue
		}
		extID := strings.TrimSpace(item.ExternalID)
		if extID == "" {
			result.Failed++
			result.Errors = append(result.Errors, bridge.ItemError{
				ExternalID: item.ExternalID,
				Message:    "条目缺少 external_id",
			})
			continue
		}

		var prep *ingest.PreparedIngest
		state := existingMap[extID]
		if !state.Exists && strings.EqualFold(strings.TrimSpace(item.Kind), "image") {
			p, prepErr := b.prepareExternalSyncImage(batchCtx, ticket, item)
			if prepErr != nil {
				var discardErr error
				if p != nil {
					discardErr = b.discardPreparedIngest(p)
					b.ctrl.reportBridgeCleanupError(discardErr)
				}
				msg := prepErr.Error()
				if batchCtx.Err() != nil || errors.Is(prepErr, context.DeadlineExceeded) || errors.Is(prepErr, context.Canceled) {
					msg = bridgeSyncDeadlineMessage
				}
				if discardErr != nil {
					msg = fmt.Sprintf("%s；%v", msg, discardErr)
				}
				result.Failed++
				result.Errors = append(result.Errors, bridge.ItemError{
					ExternalID: item.ExternalID,
					Message:    msg,
				})
				continue
			}
			prep = p
		}

		if batchCtx.Err() != nil {
			var discardErr error
			if prep != nil {
				discardErr = b.discardPreparedIngest(prep)
				b.ctrl.reportBridgeCleanupError(discardErr)
			}
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[index:])
			if discardErr != nil && len(result.Errors) > 0 {
				idx := len(result.Errors) - len(coreBatch.Items[index:])
				if idx >= 0 && idx < len(result.Errors) {
					result.Errors[idx].Message = fmt.Sprintf("%s；%v", result.Errors[idx].Message, discardErr)
				}
			}
			break
		}

		itemTimeout := remainingBridgeSyncTimeout(batchCtx, bridge.DefaultCallTimeout)
		itemCall := bridge.NewCall()
		var (
			outcome   string
			commitErr error
			ran       bool
		)
		dispatchErr := b.ctrl.runOnMainWithin(itemCall, itemTimeout, func() {
			ran = true
			if b.ctrl.store == nil {
				commitErr = bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
				return
			}
			outcome, commitErr = b.syncOneExternalXBookmark(batchCtx, coreBatch, item, prep)
		})
		if dispatchErr != nil || !ran {
			var discardErr error
			if prep != nil {
				discardErr = b.discardPreparedIngest(prep)
				b.ctrl.reportBridgeCleanupError(discardErr)
			}
			msg := bridgeSyncDeadlineMessage
			if discardErr != nil {
				msg = fmt.Sprintf("%s；%v", msg, discardErr)
			}
			result.Failed++
			result.Errors = append(result.Errors, bridge.ItemError{
				ExternalID: item.ExternalID,
				Message:    msg,
			})
			continue
		}
		if commitErr != nil {
			var discardErr error
			if prep != nil {
				discardErr = b.discardPreparedIngest(prep)
				b.ctrl.reportBridgeCleanupError(discardErr)
			}
			if errors.Is(commitErr, libfs.ErrIngestCleanup) {
				b.ctrl.reportBridgeCleanupError(commitErr)
			}
			if isFatalBridgeSyncError(commitErr) {
				if result.Inserted > 0 || result.Updated > 0 {
					b.ctrl.refreshAfterBridgeWriteAsync()
				}
				return result, appendCleanupErrToBridgeError(bridgeErrorFromCore(commitErr), discardErr)
			}
			msg := commitErr.Error()
			if discardErr != nil {
				msg = fmt.Sprintf("%s；%v", msg, discardErr)
			}
			result.Failed++
			result.Errors = append(result.Errors, bridge.ItemError{
				ExternalID: item.ExternalID,
				Message:    msg,
			})
			continue
		}

		switch outcome {
		case "inserted":
			result.Inserted++
			existingMap[extID] = model.ExternalExistingState{Exists: true}
		case "updated":
			result.Updated++
			existingMap[extID] = model.ExternalExistingState{Exists: true}
		case "skipped":
			if prep != nil {
				if discardErr := b.discardPreparedIngest(prep); discardErr != nil {
					b.ctrl.reportBridgeCleanupError(discardErr)
					result.Failed++
					result.Errors = append(result.Errors, bridge.ItemError{
						ExternalID: item.ExternalID,
						Message:    fmt.Sprintf("书签已跳过，但清理多余图片失败：%v", discardErr),
					})
					existingMap[extID] = model.ExternalExistingState{Exists: true}
					continue
				}
			}
			result.Skipped++
			existingMap[extID] = model.ExternalExistingState{Exists: true}
		default:
			var discardErr error
			if prep != nil {
				discardErr = b.discardPreparedIngest(prep)
				b.ctrl.reportBridgeCleanupError(discardErr)
			}
			msg := "同步返回未知状态，本次未写入"
			if discardErr != nil {
				msg = fmt.Sprintf("%s；%v", msg, discardErr)
			}
			result.Failed++
			result.Errors = append(result.Errors, bridge.ItemError{
				ExternalID: item.ExternalID,
				Message:    msg,
			})
		}
	}

	if result.Inserted > 0 || result.Updated > 0 {
		b.ctrl.refreshAfterBridgeWriteAsync()
	}
	return result, nil
}

func appendCleanupErrToBridgeError(base error, discardErr error) error {
	if discardErr == nil {
		return base
	}
	if base == nil {
		return bridge.Errorf(500, "internal_error", "%v", discardErr)
	}
	var bridgeErr *bridge.Error
	if errors.As(base, &bridgeErr) {
		return bridge.Errorf(bridgeErr.Status, bridgeErr.Code, "%s；%v", bridgeErr.Message, discardErr)
	}
	return fmt.Errorf("%w；%v", base, discardErr)
}

func (a *AppController) reportBridgeCleanupError(discardErr error) {
	if a == nil || discardErr == nil {
		return
	}
	msg := discardErr.Error()
	a.dispatchIngestToMain(func() {
		if a.view != nil {
			a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: model.NoticeError, Text: msg})
		}
		a.invalidateAll()
	})
}

func appendBridgeSyncDeadlineErrors(result *bridge.SyncResult, items []model.ExternalSyncItem) {
	for _, item := range items {
		msg := item.PrepareError
		if msg == "" {
			msg = bridgeSyncDeadlineMessage
		}
		result.Failed++
		result.Errors = append(result.Errors, bridge.ItemError{
			ExternalID: item.ExternalID,
			Message:    msg,
		})
	}
}

func remainingBridgeSyncTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining < fallback {
				return remaining
			}
		}
	}
	return fallback
}

func isFatalBridgeSyncError(err error) bool {
	if err == nil {
		return false
	}
	// 超时、取消与单条清理残留失败均属于单条结果，绝不能升级成整批致命错误吞掉其余条目计数。
	if errors.Is(err, ingest.ErrIngestCanceled) || errors.Is(err, libfs.ErrIngestCleanup) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	var bridgeErr *bridge.Error
	if errors.As(err, &bridgeErr) {
		return bridgeErr.Code == "library_unmounted" || bridgeErr.Code == "library_read_only" || bridgeErr.Code == "library_disconnected"
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		switch externalErr.Kind {
		case model.ExternalErrorUnmounted, model.ExternalErrorReadOnly, model.ExternalErrorDisconnected, model.ExternalErrorDatabase:
			return true
		}
	}
	return false
}

func bridgeErrorFromContext(err error, call *bridge.Call) error {
	if err == nil {
		return nil
	}
	var bridgeErr *bridge.Error
	if errors.As(err, &bridgeErr) {
		return bridgeErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (call != nil && call.Canceled()) {
		if call != nil && call.Phase() == bridge.PhaseStorage {
			return bridge.Errorf(500, "storage_write_timeout", "写入磁盘超时，本次未入库，可重试")
		}
		return bridge.Errorf(500, "main_thread_timeout", "主线程处理超时，本次未写入，可重试")
	}
	return bridgeErrorFromCore(err)
}

func bridgeErrorFromStorage(err error, call *bridge.Call) error {
	if err == nil {
		return bridge.Errorf(500, "storage_write_timeout", "写入磁盘超时，本次未入库，可重试")
	}
	var bridgeErr *bridge.Error
	if errors.As(err, &bridgeErr) {
		return bridgeErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (call != nil && call.Canceled()) {
		return bridge.Errorf(500, "storage_write_timeout", "写入磁盘超时，本次未入库，可重试")
	}
	return bridgeErrorFromCore(err)
}

// bridgePairApprover 把配对确认投递到主窗。
type bridgePairApprover struct {
	ctrl *AppController
}

// ApprovePairing 弹出确认卡并等待用户拍板。
func (p *bridgePairApprover) ApprovePairing(req bridge.PairingRequest, timeout time.Duration) bool {
	return p.ctrl.requestBridgePairing(req, timeout)
}

// toCoreSyncBatch 把桥接层载荷转换成 core 的同步输入。
func toCoreSyncBatch(batch bridge.SyncBatch) model.ExternalSyncBatch {
	converted := model.ExternalSyncBatch{
		Source:     batch.Source,
		FolderName: batch.FolderName,
		Tags:       batch.Tags,
		Items:      make([]model.ExternalSyncItem, 0, len(batch.Items)),
		Ctx:        batch.Ctx,
	}
	for _, item := range batch.Items {
		one := model.ExternalSyncItem{
			ExternalID:   item.ExternalID,
			TweetID:      item.TweetID,
			Kind:         item.Kind,
			Name:         item.Name,
			Text:         item.Text,
			Note:         item.Note,
			URL:          item.URL,
			AuthorHandle: item.AuthorHandle,
			AuthorName:   item.AuthorName,
			CreatedAt:    item.CreatedAt,
			CreatedAtMs:  item.CreatedAtMs,
			FolderName:   item.FolderName,
			Tags:         item.Tags,
			MediaTotal:   item.MediaTotal,
			MediaType:    item.MediaType,
			PosterURL:    item.PosterURL,
			VideoURL:     item.VideoURL,
			PrepareError: item.PrepareError,
		}
		if item.MediaIndex != nil {
			index := *item.MediaIndex
			one.MediaIndex = &index
		}
		if item.QuotedTweet != nil {
			one.QuotedTweet = &model.ExternalQuotedTweet{
				URL:          item.QuotedTweet.URL,
				AuthorHandle: item.QuotedTweet.AuthorHandle,
				AuthorName:   item.QuotedTweet.AuthorName,
				Text:         item.QuotedTweet.Text,
			}
		}
		if len(item.MediaItems) > 0 {
			one.MediaItems = make([]model.ExternalMediaItem, 0, len(item.MediaItems))
			for _, media := range item.MediaItems {
				one.MediaItems = append(one.MediaItems, model.ExternalMediaItem{
					Type:       media.Type,
					PosterURL:  media.PosterURL,
					VideoURL:   media.VideoURL,
					DurationMs: media.DurationMs,
					Width:      media.Width,
					Height:     media.Height,
				})
			}
		}
		if item.Image != nil {
			one.Image = &model.ExternalImageInput{
				URL:         item.Image.URL,
				FallbackURL: item.Image.FallbackURL,
				MIMEType:    item.Image.MIMEType,
				FileName:    item.Image.Filename,
				AltText:     item.Image.AltText,
				Size:        item.Image.Size,
				Width:       item.Image.Width,
				Height:      item.Image.Height,
				Bytes:       item.ImageBytes,
			}
		}
		converted.Items = append(converted.Items, one)
	}
	return converted
}

// bridgeErrorFromCore 把 core 的业务错误映射成契约里的状态码与错误码。
func bridgeErrorFromCore(err error) error {
	if err == nil {
		return nil
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		message := strings.TrimSpace(externalErr.Message)
		switch externalErr.Kind {
		case model.ExternalErrorUnmounted:
			return bridge.Errorf(409, "library_unmounted", "%s", message)
		case model.ExternalErrorReadOnly:
			return bridge.Errorf(423, "library_read_only", "%s", message)
		case model.ExternalErrorDisconnected:
			return bridge.Errorf(503, "library_disconnected", "%s", message)
		case model.ExternalErrorImageBytesRequired:
			return bridge.Errorf(422, "image_bytes_required", "%s", message)
		case model.ExternalErrorInvalidInput:
			return bridge.Errorf(400, "invalid_parameter", "%s", message)
		default:
			return bridge.Errorf(500, "internal_error", "%s", message)
		}
	}
	return bridge.Errorf(500, "internal_error", "本地库写入失败：%v", err)
}
