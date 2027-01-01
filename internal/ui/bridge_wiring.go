package appui

import (
	"assetry/internal/core/bridge"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"log"
	"strings"
	"time"
)

const (
	bridgeMsgUnmounted        = "尚未挂载资产库：请先在 AsseTry 桌面端选择或打开库文件夹"
	bridgeMsgMainUnavailable  = "AsseTry 主线程尚未就绪，本次未写入，可重试"
	bridgeMsgMainTimeout      = "主线程处理超时，本次未写入，可重试"
	bridgeMsgStorageTimeout   = "写入磁盘超时，本次未入库，可重试"
	bridgeSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"
)

type bridgeIngestHooks struct {
	ingestClipContext  func(context.Context, model.ExternalClipInput) (model.AssetItem, error)
	beginMediaTicket   func(context.Context) (*ingest.IngestTicket, error)
	prepareMedia       func(context.Context, *ingest.IngestTicket, model.ExternalClipInput) (*ingest.PreparedIngest, error)
	commitImage        func(context.Context, *ingest.PreparedIngest) (model.AssetItem, error)
	discardPrepared    func(*ingest.PreparedIngest) error
	lookupExternal     func(context.Context, string, []string) (map[string]model.ExternalExistingState, error)
	beginImageTicket   func(context.Context) (*ingest.IngestTicket, error)
	prepareImage       func(context.Context, *ingest.IngestTicket, model.ExternalClipInput) (*ingest.PreparedIngest, error)
	prepareSyncImage   func(context.Context, *ingest.IngestTicket, model.ExternalSyncItem) (*ingest.PreparedIngest, error)
	syncOneBookmark    func(context.Context, model.ExternalSyncBatch, model.ExternalSyncItem, *ingest.PreparedIngest) (string, error)
	onAfterBridgeWrite func()
}
type bridgeState struct {
	server                                 *bridge.Server
	pairing                                *bridgePairingPrompt
	dispatch                               func(func())
	dispatchDelay                          time.Duration
	ingestHooks                            *bridgeIngestHooks
	pairingPath, runtimePortPath, startErr string
	port                                   int
}
type bridgePairingPrompt struct {
	clientName, extensionID string
	respond                 chan bool
}
type bridgeBackend struct{ ctrl *AppController }
type bridgePairApprover struct{ ctrl *AppController }

var bridgeCoreErrMap = map[model.ExternalErrorKind]struct {
	status int
	code   string
}{
	model.ExternalErrorUnmounted:          {409, "library_unmounted"},
	model.ExternalErrorReadOnly:           {423, "library_read_only"},
	model.ExternalErrorDisconnected:       {503, "library_disconnected"},
	model.ExternalErrorImageBytesRequired: {422, "image_bytes_required"},
	model.ExternalErrorInvalidInput:       {400, "invalid_parameter"},
}

func (a *AppController) setBridgeBanner(msg string) {
	when(a.bridge.server == nil, func() { a.bridge.startErr = msg })
	a.view.MainBannerToast = msg
	a.notifyVueNotice(msg)
	a.invalidateAll()
}
func (a *AppController) startBridgeServer() {
	if a.store == nil {
		return
	}
	port, explicit := a.bridge.port, a.bridge.port != 0
	if port == 0 {
		resolved, isExp, err := bridge.ResolvePortFromEnv()
		if err != nil {
			a.setBridgeBanner("本地桥接端口配置无效：" + err.Error())
			return
		}
		port, explicit = resolved, isExp
	}
	pPath := a.bridge.pairingPath
	if pPath == "" {
		resolved, err := bridge.DefaultPairingPath()
		if err != nil {
			a.setBridgeBanner("浏览器扩展桥接启动失败：" + err.Error())
			return
		}
		pPath = resolved
	}
	rtPath := a.bridge.runtimePortPath
	if rtPath == "" && a.bridge.pairingPath == "" {
		if resolved, err := bridge.DefaultRuntimePortPath(); err == nil {
			rtPath = resolved
		} else {
			log.Printf("assetry/bridge: 无法确定运行时端口文件路径，跳过写入: %v", err)
		}
	}
	server, err := bridge.New(bridge.Options{Port: port, RuntimePortPath: rtPath, PairingPath: pPath, Backend: &bridgeBackend{ctrl: a}, Approver: &bridgePairApprover{ctrl: a}})
	if err != nil {
		a.setBridgeBanner("浏览器扩展桥接启动失败：" + err.Error())
		return
	}
	if err := server.Start(); err != nil {
		log.Printf("assetry/bridge: 启动本地桥接失败: %v", err)
		a.setBridgeBanner(pick(explicit, fmt.Sprintf("本地桥接端口 %d 被占用，浏览器扩展暂不可用", port), "本地桥接启动失败，浏览器扩展暂不可用"))
		return
	}
	log.Printf("assetry/bridge: 本地桥接已监听 127.0.0.1:%d", server.Port())
	a.bridge.startErr, a.bridge.server = "", server
}
func (a *AppController) stopBridgeServer() {
	when(a.bridge.pairing != nil, func() { a.resolveBridgePairing(false) })
	when(a.bridge.server != nil, func() { a.bridge.server.Stop(); a.bridge.server = nil })
}
func (a *AppController) disconnectBrowserExtensions() {
	if a.bridge.server == nil {
		when(a.store != nil, func() {
			a.view.MainBannerToast = "浏览器扩展桥接未运行，没有可断开的连接"
			a.notifyVueNotice(a.view.MainBannerToast)
		})
		a.invalidateAll()
		return
	}
	switch removed, err := a.bridge.server.RevokeAll(); {
	case err != nil:
		a.setBridgeBanner("断开浏览器扩展连接失败：" + err.Error())
	case removed == 0:
		a.setBridgeBanner("当前没有已连接的浏览器扩展")
	default:
		a.setBridgeBanner(fmt.Sprintf("已断开 %d 个浏览器扩展连接", removed))
	}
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
		call.Guard(func() { when(delay > 0, func() { time.Sleep(delay) }); fn() })
	})
}
func (a *AppController) runBridgeOnMainReadOnly(ctx context.Context, call *bridge.Call, fn func() error) error {
	if fn == nil {
		return nil
	}
	checkCanceled := func() error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if call != nil && call.Canceled() {
			return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
		}
		return nil
	}
	if err := checkCanceled(); err != nil {
		return err
	}
	if a.bridge.dispatch == nil && a.quittingAtomic.Load() {
		return bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable)
	}
	delay, ch := a.bridge.dispatchDelay, make(chan error, 1)
	go func() {
		var runErr error
		if !a.runBridgeOnMain(func() {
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
		}) {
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
	call = pick(call == nil, bridge.NewCall(), call)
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
		when(a.store != nil, func() { a.view.MainBannerToast = "浏览器扩展请求连接 AsseTry，请确认是否允许" })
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
			when(a.bridge.pairing != nil && a.bridge.pairing.respond == reply, func() {
				a.bridge.pairing = nil
				when(a.store != nil, func() {
					a.view.MainBannerToast = "浏览器扩展配对请求已超时（60 秒内未确认）"
					a.notifyVueNotice(a.view.MainBannerToast)
				})
				a.notifyVueStateChanged("bridge:pairing_timeout")
				a.invalidateAll()
			})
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
	when(a.store != nil, func() {
		a.view.MainBannerToast = pick(approved, fmt.Sprintf("已允许浏览器扩展「%s」连接", prompt.clientName), "已拒绝浏览器扩展的配对请求")
		a.notifyVueNotice(a.view.MainBannerToast)
	})
	a.notifyVueStateChanged("bridge:pairing_resolved")
	a.invalidateAll()
}
func (a *AppController) refreshAfterBridgeWrite() {
	when(a.bridge.ingestHooks != nil, func() { callIf(a.bridge.ingestHooks.onAfterBridgeWrite) })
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
func (b *bridgeBackend) hooks() (h bridgeIngestHooks) {
	when(b.ctrl.bridge.ingestHooks != nil, func() { h = *b.ctrl.bridge.ingestHooks })
	return h
}
func (b *bridgeBackend) LibraryStatus(call *bridge.Call) (bridge.StatusPayload, error) {
	var payload bridge.StatusPayload
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		specs := model.AllPlatforms()
		platforms := make([]bridge.PlatformEntry, 0, len(specs))
		for _, s := range specs {
			platforms = append(platforms, bridge.PlatformEntry{
				ID:          s.ID,
				Label:       s.DisplayName,
				Hosts:       append([]string(nil), s.Hosts...),
				BookmarkURL: s.BookmarkURL,
			})
		}
		if b.ctrl.store == nil {
			payload = bridge.StatusPayload{LibraryStatus: string(model.BridgeLibraryUnmounted), Platforms: platforms}
			return nil
		}
		status, name := b.ctrl.store.BridgeStatus()
		payload = bridge.StatusPayload{LibraryStatus: string(status), LibraryName: name, Platforms: platforms}
		return nil
	})
	return payload, err
}
func (b *bridgeBackend) cleanupPrep(prep *ingest.PreparedIngest) error {
	if prep == nil {
		return nil
	}
	h := b.hooks()
	err := pick(h.discardPrepared != nil, h.discardPrepared, ingest.DiscardPreparedIngest)(prep)
	b.ctrl.reportBridgeCleanupError(err)
	return err
}
func (b *bridgeBackend) Clip(call *bridge.Call, req bridge.ClipRequest) (string, error) {
	reqCtx, h := pick(req.Ctx == nil, context.Background(), req.Ctx), b.hooks()
	in := model.ExternalClipInput{Destination: req.Destination, Tags: req.Tags, Kind: req.Kind, URL: req.URL, SourceURL: req.SourceURL, Title: req.Title, Note: req.Note, Body: req.Body, FileName: req.FileName, ImageBytes: req.ImageBytes, ExternalID: req.ExternalID, PosterURL: req.PosterURL, MediaType: req.MediaType}
	if err := in.ValidateDestination(); err != nil {
		return "", bridgeErrorFromCore(err)
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "image" && !(kind == "video" && in.Destination != "collection") {
		var itemID string
		err := b.ctrl.runBridgeOnMainErr(call, func() error {
			if b.ctrl.store == nil {
				return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
			}
			item, err := pick(h.ingestClipContext != nil, h.ingestClipContext, b.ctrl.store.IngestExternalClipContext)(reqCtx, in)
			if err != nil {
				return bridgeErrorFromCore(err)
			}
			itemID = item.ID
			b.ctrl.refreshAfterBridgeWrite()
			return nil
		})
		return itemID, err
	}
	in.ExternalID = ingest.ClipMediaID(in)
	if in.ExternalID != "" {
		// 查重不应提前标记写入已开始。重复收藏的标签合并另走可取消的主线程提交。
		lookup := in
		lookup.Tags = nil
		var duplicateID string
		if err := b.ctrl.runBridgeOnMainReadOnly(reqCtx, call, func() error {
			if b.ctrl.store == nil {
				return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
			}
			var err error
			duplicateID, err = b.ctrl.store.ReuseBrowserClip(reqCtx, lookup)
			return bridgeErrorFromCore(err)
		}); err != nil {
			return "", bridgeErrorFromContext(err, call, false)
		}
		if duplicateID != "" {
			if in.Destination != "collection" || len(in.Tags) == 0 {
				return duplicateID, nil
			}
			var saved string
			err := b.ctrl.runBridgeOnMainErr(call, func() error {
				if b.ctrl.store == nil {
					return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
				}
				var err error
				saved, err = b.ctrl.store.ReuseBrowserClip(reqCtx, in)
				if err != nil {
					return bridgeErrorFromCore(err)
				}
				if saved == "" {
					return bridge.Errorf(409, "invalid_request", "收藏已变更，请重新收集")
				}
				b.ctrl.refreshAfterBridgeWrite()
				return nil
			})
			if err == nil && saved == "" {
				return "", bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
			}
			return saved, err
		}
	}
	prepareMedia := h.prepareMedia
	if prepareMedia == nil {
		prepareMedia = h.prepareImage
	}
	if prepareMedia == nil {
		prepareMedia = ingest.PrepareExternalMedia
	}
	var ticket *ingest.IngestTicket
	if err := b.ctrl.runBridgeOnMainReadOnly(reqCtx, call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		var err error
		beginTicket := h.beginMediaTicket
		if in.Destination == "collection" || beginTicket == nil {
			beginTicket = h.beginImageTicket
		}
		if beginTicket == nil {
			beginTicket = b.ctrl.store.BeginExternalMediaTicket
			if in.Destination == "collection" {
				beginTicket = b.ctrl.store.BeginExternalImageTicket
			}
		}
		ticket, err = beginTicket(reqCtx)
		return bridgeErrorFromCore(err)
	}); err != nil {
		return "", bridgeErrorFromContext(err, call, false)
	}
	if ticket == nil {
		return "", bridge.Errorf(500, "internal_error", "获取图片收容票据失败，本次未写入，可重试")
	}
	call.SetPhase(bridge.PhaseStorage)
	prep, err := prepareMedia(reqCtx, ticket, in)
	if err != nil {
		return "", appendCleanupErrToBridgeError(bridgeErrorFromContext(err, call, true), b.cleanupPrep(prep))
	}
	if call.Canceled() || reqCtx.Err() != nil {
		return "", appendCleanupErrToBridgeError(bridgeErrorFromContext(reqCtx.Err(), call, true), b.cleanupPrep(prep))
	}
	call.SetPhase(bridge.PhaseMainThread)
	var (
		itemID    string
		commitErr error
		committed bool
	)
	if !b.ctrl.runBridgeOnMainCall(call, func() {
		if b.ctrl.store == nil {
			commitErr = bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
			return
		}
		item, err := pick(h.commitImage != nil, h.commitImage, b.ctrl.store.CommitExternalImage)(reqCtx, prep)
		if err != nil {
			commitErr = bridgeErrorFromCore(err)
			return
		}
		itemID, committed = item.ID, true
		b.ctrl.refreshAfterBridgeWrite()
	}) {
		return "", appendCleanupErrToBridgeError(bridge.Errorf(500, "main_thread_unavailable", "%s", bridgeMsgMainUnavailable), b.cleanupPrep(prep))
	}
	if !committed {
		when(commitErr == nil, func() { commitErr = bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout) })
		return "", appendCleanupErrToBridgeError(commitErr, b.cleanupPrep(prep))
	}
	return itemID, nil
}
func (b *bridgeBackend) queryExistingIDs(call *bridge.Call, fn func() ([]string, error)) ([]string, error) {
	var existing []string
	if err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		ids, err := fn()
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		existing = ids
		return nil
	}); err != nil {
		return nil, err
	}
	return pick(existing == nil, []string{}, existing), nil
}
func (b *bridgeBackend) ExistingTweetIDs(call *bridge.Call, ids []string) ([]string, error) {
	return b.queryExistingIDs(call, func() ([]string, error) { return b.ctrl.store.ExistingXBookmarkTweetIDs(ids) })
}
func (b *bridgeBackend) ExistingExternalIDs(call *bridge.Call, src string, ids []string) ([]string, error) {
	return b.queryExistingIDs(call, func() ([]string, error) { return b.ctrl.store.ExistingExternalIDs(src, ids) })
}
func (b *bridgeBackend) SyncBookmarks(call *bridge.Call, batch bridge.SyncBatch) (bridge.SyncResult, error) {
	result := bridge.SyncResult{Errors: []bridge.ItemError{}}
	if !call.MarkStarted() {
		return result, bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
	}
	h, coreBatch := b.hooks(), toCoreSyncBatch(batch)
	source := firstNonEmpty(coreBatch.Source, model.ExternalSourceXBookmark)
	if source != model.ExternalSourceXBookmark {
		return result, bridge.Errorf(400, "invalid_parameter", "不支持的同步来源: %q（只支持 x_bookmark）", batch.Source)
	}
	coreBatch.Source = source
	batchCtx := pick(batch.Ctx == nil, context.Background(), batch.Ctx)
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
	var (
		ticket      *ingest.IngestTicket
		existingMap map[string]model.ExternalExistingState
	)
	if err := b.ctrl.runBridgeOnMainReadOnly(batchCtx, nil, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
		}
		var err error
		if ticket, err = pick(h.beginImageTicket != nil, h.beginImageTicket, b.ctrl.store.BeginExternalImageTicket)(batchCtx); err != nil {
			return bridgeErrorFromCore(err)
		}
		existingMap, err = pick(h.lookupExternal != nil, h.lookupExternal, b.ctrl.store.LookupExternalRecords)(batchCtx, source, extIDs)
		return bridgeErrorFromCore(err)
	}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items)
			return result, nil
		}
		return result, err
	}
	when(existingMap == nil, func() { existingMap = make(map[string]model.ExternalExistingState) })
	if ticket == nil {
		return result, bridge.Errorf(500, "internal_error", "获取书签同步票据失败，本次未写入，可重试")
	}
	recordFail := func(extID, msg string, discardErr error) {
		when(discardErr != nil, func() { msg = fmt.Sprintf("%s；%v", msg, discardErr) })
		result.Failed++
		result.Errors = append(result.Errors, bridge.ItemError{ExternalID: extID, Message: msg})
	}
	for idx, item := range coreBatch.Items {
		if batchCtx.Err() != nil {
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[idx:])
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
			var prepErr error
			if prep, prepErr = pick(h.prepareSyncImage != nil, h.prepareSyncImage, ingest.PrepareExternalSyncImage)(batchCtx, ticket, item); prepErr != nil {
				msg := pick(batchCtx.Err() != nil || errors.Is(prepErr, context.DeadlineExceeded) || errors.Is(prepErr, context.Canceled), bridgeSyncDeadlineMessage, prepErr.Error())
				recordFail(item.ExternalID, msg, b.cleanupPrep(prep))
				continue
			}
		}
		if batchCtx.Err() != nil {
			discardErr := b.cleanupPrep(prep)
			appendBridgeSyncDeadlineErrors(&result, coreBatch.Items[idx:])
			if i := len(result.Errors) - len(coreBatch.Items[idx:]); discardErr != nil && i >= 0 && i < len(result.Errors) {
				result.Errors[i].Message = fmt.Sprintf("%s；%v", result.Errors[i].Message, discardErr)
			}
			break
		}
		var (
			outcome   string
			commitErr error
			ran       bool
		)
		dispatchErr := b.ctrl.runOnMainWithin(bridge.NewCall(), remainingBridgeSyncTimeout(batchCtx, bridge.DefaultCallTimeout), func() {
			ran = true
			if b.ctrl.store == nil {
				commitErr = bridge.Errorf(409, "library_unmounted", "%s", bridgeMsgUnmounted)
				return
			}
			outcome, commitErr = pick(h.syncOneBookmark != nil, h.syncOneBookmark, b.ctrl.store.SyncOneExternalXBookmark)(batchCtx, coreBatch, item, prep)
		})
		if dispatchErr != nil || !ran {
			recordFail(item.ExternalID, bridgeSyncDeadlineMessage, b.cleanupPrep(prep))
			continue
		}
		if commitErr != nil {
			discardErr := b.cleanupPrep(prep)
			when(errors.Is(commitErr, libfs.ErrIngestCleanup), func() { b.ctrl.reportBridgeCleanupError(commitErr) })
			if isFatalBridgeSyncError(commitErr) {
				when(result.Inserted > 0 || result.Updated > 0, b.ctrl.refreshAfterBridgeWriteAsync)
				return result, appendCleanupErrToBridgeError(bridgeErrorFromCore(commitErr), discardErr)
			}
			recordFail(item.ExternalID, commitErr.Error(), discardErr)
			continue
		}
		switch outcome {
		case "inserted", "updated", "skipped":
			if outcome == "inserted" {
				result.Inserted++
			} else if outcome == "updated" {
				result.Updated++
			} else if discardErr := b.cleanupPrep(prep); discardErr != nil {
				recordFail(item.ExternalID, fmt.Sprintf("书签已跳过，但清理多余图片失败：%v", discardErr), nil)
			} else {
				result.Skipped++
			}
			existingMap[extID] = model.ExternalExistingState{Exists: true}
		default:
			recordFail(item.ExternalID, "同步返回未知状态，本次未写入", b.cleanupPrep(prep))
		}
	}
	when(result.Inserted > 0 || result.Updated > 0, b.ctrl.refreshAfterBridgeWriteAsync)
	return result, nil
}
func appendCleanupErrToBridgeError(base, discardErr error) error {
	if discardErr == nil {
		return base
	}
	if base == nil {
		return bridge.Errorf(500, "internal_error", "%v", discardErr)
	}
	var be *bridge.Error
	if errors.As(base, &be) {
		return bridge.Errorf(be.Status, be.Code, "%s；%v", be.Message, discardErr)
	}
	return fmt.Errorf("%w；%v", base, discardErr)
}
func (a *AppController) reportBridgeCleanupError(discardErr error) {
	when(a != nil && discardErr != nil, func() {
		msg := discardErr.Error()
		a.dispatchIngestToMain(func() {
			when(a.view != nil, func() {
				a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: model.NoticeError, Text: msg})
			})
			a.notifyVueNotice(msg)
			a.invalidateAll()
		})
	})
}
func appendBridgeSyncDeadlineErrors(result *bridge.SyncResult, items []model.ExternalSyncItem) {
	for _, it := range items {
		result.Failed++
		result.Errors = append(result.Errors, bridge.ItemError{ExternalID: it.ExternalID, Message: pick(it.PrepareError != "", it.PrepareError, bridgeSyncDeadlineMessage)})
	}
}
func remainingBridgeSyncTimeout(ctx context.Context, fallback time.Duration) time.Duration {
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			return min(fallback, time.Until(dl))
		}
	}
	return fallback
}
func isFatalBridgeSyncError(err error) bool {
	if err == nil || errors.Is(err, ingest.ErrIngestCanceled) || errors.Is(err, libfs.ErrIngestCleanup) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	var be *bridge.Error
	if errors.As(err, &be) {
		return be.Code == "library_unmounted" || be.Code == "library_read_only" || be.Code == "library_disconnected"
	}
	var ee *model.ExternalError
	if errors.As(err, &ee) {
		return ee.Kind == model.ExternalErrorUnmounted || ee.Kind == model.ExternalErrorReadOnly || ee.Kind == model.ExternalErrorDisconnected || ee.Kind == model.ExternalErrorDatabase
	}
	return false
}
func bridgeErrorFromContext(err error, call *bridge.Call, storagePhase bool) error {
	if err == nil {
		if storagePhase {
			return bridge.Errorf(500, "storage_write_timeout", "%s", bridgeMsgStorageTimeout)
		}
		return nil
	}
	var be *bridge.Error
	if errors.As(err, &be) {
		return be
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || (call != nil && call.Canceled()) {
		if storagePhase || (call != nil && call.Phase() == bridge.PhaseStorage) {
			return bridge.Errorf(500, "storage_write_timeout", "%s", bridgeMsgStorageTimeout)
		}
		return bridge.Errorf(500, "main_thread_timeout", "%s", bridgeMsgMainTimeout)
	}
	return bridgeErrorFromCore(err)
}
func (p *bridgePairApprover) ApprovePairing(req bridge.PairingRequest, timeout time.Duration) bool {
	return p.ctrl.requestBridgePairing(req, timeout)
}
func toCoreSyncBatch(batch bridge.SyncBatch) model.ExternalSyncBatch {
	out := model.ExternalSyncBatch{Source: batch.Source, FolderName: batch.FolderName, Tags: batch.Tags, Items: make([]model.ExternalSyncItem, 0, len(batch.Items)), Ctx: batch.Ctx}
	for _, it := range batch.Items {
		one := model.ExternalSyncItem{ExternalID: it.ExternalID, TweetID: it.TweetID, Kind: it.Kind, Name: it.Name, Text: it.Text, Note: it.Note, URL: it.URL, AuthorHandle: it.AuthorHandle, AuthorName: it.AuthorName, CreatedAt: it.CreatedAt, CreatedAtMs: it.CreatedAtMs, FolderName: it.FolderName, Tags: it.Tags, MediaTotal: it.MediaTotal, MediaType: it.MediaType, PosterURL: it.PosterURL, VideoURL: it.VideoURL, PrepareError: it.PrepareError}
		if it.MediaIndex != nil {
			idx := *it.MediaIndex
			one.MediaIndex = &idx
		}
		when(it.QuotedTweet != nil, func() {
			one.QuotedTweet = &model.ExternalQuotedTweet{URL: it.QuotedTweet.URL, AuthorHandle: it.QuotedTweet.AuthorHandle, AuthorName: it.QuotedTweet.AuthorName, Text: it.QuotedTweet.Text}
		})
		for _, m := range it.MediaItems {
			one.MediaItems = append(one.MediaItems, model.ExternalMediaItem{Type: m.Type, PosterURL: m.PosterURL, VideoURL: m.VideoURL, DurationMs: m.DurationMs, Width: m.Width, Height: m.Height})
		}
		when(it.Image != nil, func() {
			one.Image = &model.ExternalImageInput{URL: it.Image.URL, FallbackURL: it.Image.FallbackURL, MIMEType: it.Image.MIMEType, FileName: it.Image.Filename, AltText: it.Image.AltText, Size: it.Image.Size, Width: it.Image.Width, Height: it.Image.Height, Bytes: it.ImageBytes}
		})
		out.Items = append(out.Items, one)
	}
	return out
}
func bridgeErrorFromCore(err error) error {
	if err == nil {
		return nil
	}
	var ee *model.ExternalError
	if errors.As(err, &ee) {
		msg := strings.TrimSpace(ee.Message)
		if spec, ok := bridgeCoreErrMap[ee.Kind]; ok {
			return bridge.Errorf(spec.status, spec.code, "%s", msg)
		}
		return bridge.Errorf(500, "internal_error", "%s", msg)
	}
	return bridge.Errorf(500, "internal_error", "本地库写入失败：%v", err)
}
