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

const (
	bridgeMsgUnmounted        = "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹"
	bridgeMsgMainUnavailable  = "assetry 主线程尚未就绪，本次未写入，可重试"
	bridgeMsgMainTimeout      = "主线程处理超时，本次未写入，可重试"
	bridgeMsgStorageTimeout   = "写入磁盘超时，本次未入库，可重试"
	bridgeSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"
)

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

type bridgeState struct {
	server          *bridge.Server
	pairing         *bridgePairingPrompt
	dispatch        func(func())
	dispatchDelay   time.Duration
	ingestHooks     *bridgeIngestHooks
	pairingPath     string
	port            int
	runtimePortPath string
}

type bridgePairingPrompt struct {
	clientName  string
	extensionID string
	respond     chan bool
}

func (a *AppController) startBridgeServer() {
	if a.store == nil {
		return
	}
	port, explicit := a.bridge.port, a.bridge.port != 0
	if port == 0 {
		resolved, isExplicit, err := bridge.ResolvePortFromEnv()
		if err != nil {
			a.view.MainBannerToast = "本地桥接端口配置无效：" + err.Error()
			a.invalidateAll()
			return
		}
		port, explicit = resolved, isExplicit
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
		Port: port, RuntimePortPath: runtimePortPath, PairingPath: path,
		Backend: &bridgeBackend{ctrl: a}, Approver: &bridgePairApprover{ctrl: a},
	})
	if err != nil {
		a.view.MainBannerToast = "浏览器扩展桥接启动失败：" + err.Error()
		a.invalidateAll()
		return
	}
	if err := server.Start(); err != nil {
		log.Printf("assetry/bridge: 启动本地桥接失败: %v", err)
		if explicit {
			a.view.MainBannerToast = fmt.Sprintf("本地桥接端口 %d 被占用，浏览器扩展暂不可用", port)
		} else {
			a.view.MainBannerToast = "本地桥接启动失败，浏览器扩展暂不可用"
		}
		a.invalidateAll()
		return
	}
	log.Printf("assetry/bridge: 本地桥接已监听 127.0.0.1:%d", server.Port())
	a.bridge.server = server
}

func (a *AppController) stopBridgeServer() {
	if a.bridge.pairing != nil {
		a.resolveBridgePairing(false)
	}
	if server := a.bridge.server; server != nil {
		server.Stop()
		a.bridge.server = nil
	}
}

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
	mygo.RunOnMain(func() { ran = true; fn() })
	return ran
}

func (a *AppController) runBridgeOnMainCall(call *bridge.Call, fn func()) bool {
	if fn == nil {
		return false
	}
	delay := a.bridge.dispatchDelay
	return a.runBridgeOnMain(func() {
		call.Guard(func() {
			if delay > 0 {
				time.Sleep(delay)
			}
			fn()
		})
	})
}

func (a *AppController) runBridgeOnMainReadOnly(ctx context.Context, call *bridge.Call, fn func() error) error {
	if fn == nil {
		return nil
	}
	if call != nil && call.Canceled() {
		return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if a.bridge.dispatch == nil && a.quittingAtomic.Load() {
		return bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
	}
	delay := a.bridge.dispatchDelay
	ch := make(chan error, 1)
	go func() {
		var runErr error
		ok := a.runBridgeOnMain(func() {
			checkCanceled := func() error {
				if ctx != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				if call != nil && call.Canceled() {
					return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
				}
				return nil
			}
			if runErr = checkCanceled(); runErr != nil {
				return
			}
			if delay > 0 {
				time.Sleep(delay)
				if runErr = checkCanceled(); runErr != nil {
					return
				}
			}
			runErr = fn()
		})
		if !ok {
			ch <- bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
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

func (a *AppController) runOnMainWithin(call *bridge.Call, timeout time.Duration, fn func()) error {
	if fn == nil {
		return nil
	}
	if call == nil {
		call = bridge.NewCall()
	}
	if timeout <= 0 {
		call.Cancel()
		return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeSyncDeadlineMessage)
	}
	done := make(chan bool, 1)
	go func() { done <- a.runBridgeOnMainCall(call, fn) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ok := <-done:
		if !ok {
			return bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
		}
		if call.Canceled() && !call.Started() {
			return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeSyncDeadlineMessage)
		}
		return nil
	case <-timer.C:
		if call.Cancel() {
			return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeSyncDeadlineMessage)
		}
		if !<-done {
			return bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
		}
		return nil
	}
}

func (a *AppController) runBridgeOnMainErr(call *bridge.Call, fn func() error) error {
	var callErr error
	if !a.runBridgeOnMainCall(call, func() { callErr = fn() }) {
		return bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
	}
	return callErr
}

func (a *AppController) requestBridgePairing(req bridge.PairingRequest, timeout time.Duration) bool {
	reply := make(chan bool, 1)
	if !a.runBridgeOnMain(func() {
		a.bridge.pairing = &bridgePairingPrompt{clientName: req.ClientName, extensionID: req.ExtensionID, respond: reply}
		if a.store != nil {
			a.view.MainBannerToast = "浏览器扩展请求连接 assetry，请确认是否允许"
		}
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

func (a *AppController) refreshAfterBridgeWriteAsync() {
	switch {
	case a.ingestDispatch != nil:
		a.ingestDispatch(a.refreshAfterBridgeWrite)
	case a.bridge.dispatch != nil:
		a.bridge.dispatch(a.refreshAfterBridgeWrite)
	case !a.quittingAtomic.Load():
		mygo.RunOnMain(a.refreshAfterBridgeWrite)
	}
}

type bridgeBackend struct{ ctrl *AppController }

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

func (b *bridgeBackend) cleanupPrep(prep *ingest.PreparedIngest) error {
	if prep == nil {
		return nil
	}
	err := b.discardPreparedIngest(prep)
	b.ctrl.reportBridgeCleanupError(err)
	return err
}

func (b *bridgeBackend) Clip(call *bridge.Call, req bridge.ClipRequest) (string, error) {
	reqCtx := req.Ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	in := model.ExternalClipInput{
		Kind: req.Kind, URL: req.URL, SourceURL: req.SourceURL, Title: req.Title,
		Note: req.Note, Body: req.Body, FileName: req.FileName, ImageBytes: req.ImageBytes,
	}
	if !strings.EqualFold(strings.TrimSpace(req.Kind), "image") {
		var itemID string
		err := b.ctrl.runBridgeOnMainErr(call, func() error {
			if b.ctrl.store == nil {
				return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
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

	var ticket *ingest.IngestTicket
	if err := b.ctrl.runBridgeOnMainReadOnly(reqCtx, call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		t, err := b.beginExternalImageTicket(reqCtx)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		ticket = t
		return nil
	}); err != nil {
		return "", bridgeErrorFromContext(err, call)
	}
	if ticket == nil {
		return "", bridge.Errorf(500, "internal_error", "获取图片收容票据失败，本次未写入，可重试")
	}

	call.SetPhase(bridge.PhaseStorage)
	prep, err := b.prepareExternalImage(reqCtx, ticket, in)
	if err != nil {
		return "", appendCleanupErrToBridgeError(bridgeErrorFromStorage(err, call), b.cleanupPrep(prep))
	}
	if call.Canceled() || reqCtx.Err() != nil {
		return "", appendCleanupErrToBridgeError(bridgeErrorFromStorage(reqCtx.Err(), call), b.cleanupPrep(prep))
	}

	call.SetPhase(bridge.PhaseMainThread)
	var itemID string
	var commitErr error
	var committed bool
	ok := b.ctrl.runBridgeOnMainCall(call, func() {
		if b.ctrl.store == nil {
			commitErr = bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
			return
		}
		item, err := b.commitExternalImage(reqCtx, prep)
		if err != nil {
			commitErr = bridgeErrorFromCore(err)
			return
		}
		itemID, committed = item.ID, true
		b.ctrl.refreshAfterBridgeWrite()
	})
	if !ok {
		return "", appendCleanupErrToBridgeError(bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable), b.cleanupPrep(prep))
	}
	if !committed {
		if commitErr == nil {
			commitErr = bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
		}
		return "", appendCleanupErrToBridgeError(commitErr, b.cleanupPrep(prep))
	}
	return itemID, nil
}

func (b *bridgeBackend) queryExistingIDs(call *bridge.Call, fn func() ([]string, error)) ([]string, error) {
	var existing []string
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		ids, err := fn()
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
		return []string{}, nil
	}
	return existing, nil
}

func (b *bridgeBackend) ExistingTweetIDs(call *bridge.Call, tweetIDs []string) ([]string, error) {
	return b.queryExistingIDs(call, func() ([]string, error) { return b.ctrl.store.ExistingXBookmarkTweetIDs(tweetIDs) })
}

func (b *bridgeBackend) ExistingExternalIDs(call *bridge.Call, source string, externalIDs []string) ([]string, error) {
	return b.queryExistingIDs(call, func() ([]string, error) { return b.ctrl.store.ExistingExternalIDs(source, externalIDs) })
}

func (b *bridgeBackend) SyncBookmarks(call *bridge.Call, batch bridge.SyncBatch) (bridge.SyncResult, error) {
	result := bridge.SyncResult{Errors: []bridge.ItemError{}}
	if !call.MarkStarted() {
		return result, bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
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
	for _, it := range coreBatch.Items {
		if id := strings.TrimSpace(it.ExternalID); id != "" {
			extIDs = append(extIDs, id)
		}
	}

	var ticket *ingest.IngestTicket
	var existingMap map[string]model.ExternalExistingState
	if err := b.ctrl.runBridgeOnMainReadOnly(batchCtx, nil, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		t, err := b.beginExternalImageTicket(batchCtx)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		existing, err := b.lookupExternalRecords(batchCtx, source, extIDs)
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		ticket, existingMap = t, existing
		return nil
	}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items)
			return result, nil
		}
		return result, err
	}
	if existingMap == nil {
		existingMap = make(map[string]model.ExternalExistingState)
	}
	if ticket == nil {
		return result, bridge.Errorf(500, "internal_error", "获取书签同步票据失败，本次未写入，可重试")
	}

	recordFail := func(extID, msg string, discardErr error) {
		if discardErr != nil {
			msg = fmt.Sprintf("%s；%v", msg, discardErr)
		}
		result.Failed++
		result.Errors = append(result.Errors, bridge.ItemError{ExternalID: extID, Message: msg})
	}

	for index, item := range coreBatch.Items {
		if batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[index:])
			break
		}
		if item.PrepareError != "" {
			recordFail(item.ExternalID, item.PrepareError, nil)
			continue
		}
		extID := strings.TrimSpace(item.ExternalID)
		if extID == "" {
			recordFail(item.ExternalID, "条目缺少 external_id", nil)
			continue
		}
		var prep *ingest.PreparedIngest
		if !existingMap[extID].Exists && strings.EqualFold(strings.TrimSpace(item.Kind), "image") {
			p, prepErr := b.prepareExternalSyncImage(batchCtx, ticket, item)
			if prepErr != nil {
				msg := prepErr.Error()
				if batchCtx.Err() != nil || errors.Is(prepErr, context.DeadlineExceeded) || errors.Is(prepErr, context.Canceled) {
					msg = bridgeSyncDeadlineMessage
				}
				recordFail(item.ExternalID, msg, b.cleanupPrep(p))
				continue
			}
			prep = p
		}
		if batchCtx.Err() != nil {
			discardErr := b.cleanupPrep(prep)
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[index:])
			if discardErr != nil {
				if idx := len(result.Errors) - len(coreBatch.Items[index:]); idx >= 0 && idx < len(result.Errors) {
					result.Errors[idx].Message = fmt.Sprintf("%s；%v", result.Errors[idx].Message, discardErr)
				}
			}
			break
		}

		var outcome string
		var commitErr error
		var ran bool
		dispatchErr := b.ctrl.runOnMainWithin(bridge.NewCall(), remainingBridgeSyncTimeout(batchCtx, bridge.DefaultCallTimeout), func() {
			ran = true
			if b.ctrl.store == nil {
				commitErr = bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
				return
			}
			outcome, commitErr = b.syncOneExternalXBookmark(batchCtx, coreBatch, item, prep)
		})
		if dispatchErr != nil || !ran {
			recordFail(item.ExternalID, bridgeSyncDeadlineMessage, b.cleanupPrep(prep))
			continue
		}
		if commitErr != nil {
			discardErr := b.cleanupPrep(prep)
			if errors.Is(commitErr, libfs.ErrIngestCleanup) {
				b.ctrl.reportBridgeCleanupError(commitErr)
			}
			if isFatalBridgeSyncError(commitErr) {
				if result.Inserted > 0 || result.Updated > 0 {
					b.ctrl.refreshAfterBridgeWriteAsync()
				}
				return result, appendCleanupErrToBridgeError(bridgeErrorFromCore(commitErr), discardErr)
			}
			recordFail(item.ExternalID, commitErr.Error(), discardErr)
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
			if discardErr := b.cleanupPrep(prep); discardErr != nil {
				recordFail(item.ExternalID, fmt.Sprintf("书签已跳过，但清理多余图片失败：%v", discardErr), nil)
			} else {
				result.Skipped++
			}
			existingMap[extID] = model.ExternalExistingState{Exists: true}
		default:
			recordFail(item.ExternalID, "同步返回未知状态，本次未写入", b.cleanupPrep(prep))
		}
	}
	if result.Inserted > 0 || result.Updated > 0 {
		b.ctrl.refreshAfterBridgeWriteAsync()
	}
	return result, nil
}

func appendCleanupErrToBridgeError(base, discardErr error) error {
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
		result.Errors = append(result.Errors, bridge.ItemError{ExternalID: item.ExternalID, Message: msg})
	}
}

func remainingBridgeSyncTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if rem := time.Until(deadline); rem < fallback {
				return rem
			}
		}
	}
	return fallback
}

func isFatalBridgeSyncError(err error) bool {
	if err == nil || errors.Is(err, ingest.ErrIngestCanceled) || errors.Is(err, libfs.ErrIngestCleanup) ||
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
			return bridge.Errorf(500, "storage_write_timeout", "%s", bridgeMsgStorageTimeout)
		}
		return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
	}
	return bridgeErrorFromCore(err)
}

func bridgeErrorFromStorage(err error, call *bridge.Call) error {
	if err == nil {
		return bridge.Errorf(500, "storage_write_timeout", "%s", bridgeMsgStorageTimeout)
	}
	var bridgeErr *bridge.Error
	if errors.As(err, &bridgeErr) {
		return bridgeErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (call != nil && call.Canceled()) {
		return bridge.Errorf(500, "storage_write_timeout", "%s", bridgeMsgStorageTimeout)
	}
	return bridgeErrorFromCore(err)
}

type bridgePairApprover struct{ ctrl *AppController }

func (p *bridgePairApprover) ApprovePairing(req bridge.PairingRequest, timeout time.Duration) bool {
	return p.ctrl.requestBridgePairing(req, timeout)
}

func toCoreSyncBatch(batch bridge.SyncBatch) model.ExternalSyncBatch {
	converted := model.ExternalSyncBatch{
		Source: batch.Source, FolderName: batch.FolderName, Tags: batch.Tags,
		Items: make([]model.ExternalSyncItem, 0, len(batch.Items)), Ctx: batch.Ctx,
	}
	for _, item := range batch.Items {
		one := model.ExternalSyncItem{
			ExternalID: item.ExternalID, TweetID: item.TweetID, Kind: item.Kind, Name: item.Name,
			Text: item.Text, Note: item.Note, URL: item.URL, AuthorHandle: item.AuthorHandle,
			AuthorName: item.AuthorName, CreatedAt: item.CreatedAt, CreatedAtMs: item.CreatedAtMs,
			FolderName: item.FolderName, Tags: item.Tags, MediaTotal: item.MediaTotal,
			MediaType: item.MediaType, PosterURL: item.PosterURL, VideoURL: item.VideoURL, PrepareError: item.PrepareError,
		}
		if item.MediaIndex != nil {
			idx := *item.MediaIndex
			one.MediaIndex = &idx
		}
		if item.QuotedTweet != nil {
			one.QuotedTweet = &model.ExternalQuotedTweet{
				URL: item.QuotedTweet.URL, AuthorHandle: item.QuotedTweet.AuthorHandle,
				AuthorName: item.QuotedTweet.AuthorName, Text: item.QuotedTweet.Text,
			}
		}
		for _, m := range item.MediaItems {
			one.MediaItems = append(one.MediaItems, model.ExternalMediaItem{
				Type: m.Type, PosterURL: m.PosterURL, VideoURL: m.VideoURL, DurationMs: m.DurationMs, Width: m.Width, Height: m.Height,
			})
		}
		if item.Image != nil {
			one.Image = &model.ExternalImageInput{
				URL: item.Image.URL, FallbackURL: item.Image.FallbackURL, MIMEType: item.Image.MIMEType,
				FileName: item.Image.Filename, AltText: item.Image.AltText, Size: item.Image.Size,
				Width: item.Image.Width, Height: item.Image.Height, Bytes: item.ImageBytes,
			}
		}
		converted.Items = append(converted.Items, one)
	}
	return converted
}

func bridgeErrorFromCore(err error) error {
	if err == nil {
		return nil
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		msg := strings.TrimSpace(externalErr.Message)
		switch externalErr.Kind {
		case model.ExternalErrorUnmounted:
			return bridge.Errorf(409, "library_unmounted", "%s", msg)
		case model.ExternalErrorReadOnly:
			return bridge.Errorf(423, "library_read_only", "%s", msg)
		case model.ExternalErrorDisconnected:
			return bridge.Errorf(503, "library_disconnected", "%s", msg)
		case model.ExternalErrorImageBytesRequired:
			return bridge.Errorf(422, "image_bytes_required", "%s", msg)
		case model.ExternalErrorInvalidInput:
			return bridge.Errorf(400, "invalid_parameter", "%s", msg)
		default:
			return bridge.Errorf(500, "internal_error", "%s", msg)
		}
	}
	return bridge.Errorf(500, "internal_error", "本地库写入失败：%v", err)
}
