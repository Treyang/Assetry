package appui

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/bridge"

	"github.com/egoist/mygo"
)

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
	if a.quitting {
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
	if a.quitting {
		return false
	}
	ran := false
	mygo.RunOnMain(func() {
		ran = true
		guarded()
	})
	return ran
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
		a.showMainWindow()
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
	a.invalidateAll()
}

// refreshAfterBridgeWrite 让桥接写入的条目立刻出现在界面并进入 OCR / 缩略图 / AI 标题队列（主线程）。
func (a *AppController) refreshAfterBridgeWrite() {
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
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
			payload = bridge.StatusPayload{LibraryStatus: string(core.BridgeLibraryUnmounted)}
			return nil
		}
		status, name := b.ctrl.store.BridgeStatus()
		payload = bridge.StatusPayload{LibraryStatus: string(status), LibraryName: name}
		return nil
	})
	return payload, err
}

// Clip 收容一条浏览器剪藏。
func (b *bridgeBackend) Clip(call *bridge.Call, req bridge.ClipRequest) (string, error) {
	var itemID string
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		item, err := b.ctrl.store.IngestExternalClip(core.ExternalClipInput{
			Kind:       req.Kind,
			URL:        req.URL,
			SourceURL:  req.SourceURL,
			Title:      req.Title,
			Note:       req.Note,
			Body:       req.Body,
			FileName:   req.FileName,
			ImageBytes: req.ImageBytes,
		})
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		itemID = item.ID
		b.ctrl.refreshAfterBridgeWrite()
		return nil
	})
	return itemID, err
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

// SyncBookmarks 幂等写入一批 X 书签。
func (b *bridgeBackend) SyncBookmarks(call *bridge.Call, batch bridge.SyncBatch) (bridge.SyncResult, error) {
	result := bridge.SyncResult{Errors: []bridge.ItemError{}}
	err := b.ctrl.runBridgeOnMainErr(call, func() error {
		if b.ctrl.store == nil {
			return bridge.Errorf(409, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		}
		report, err := b.ctrl.store.SyncExternalXBookmarks(toCoreSyncBatch(batch))
		if err != nil {
			return bridgeErrorFromCore(err)
		}
		result.Inserted = report.Inserted
		result.Updated = report.Updated
		result.Skipped = report.Skipped
		result.Failed = report.Failed
		for _, itemErr := range report.Errors {
			result.Errors = append(result.Errors, bridge.ItemError{ExternalID: itemErr.ExternalID, Message: itemErr.Message})
		}
		b.ctrl.refreshAfterBridgeWrite()
		return nil
	})
	return result, err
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
func toCoreSyncBatch(batch bridge.SyncBatch) core.ExternalSyncBatch {
	converted := core.ExternalSyncBatch{
		Source:     batch.Source,
		FolderName: batch.FolderName,
		Tags:       batch.Tags,
		Items:      make([]core.ExternalSyncItem, 0, len(batch.Items)),
		Ctx:        batch.Ctx,
	}
	for _, item := range batch.Items {
		one := core.ExternalSyncItem{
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
			one.QuotedTweet = &core.ExternalQuotedTweet{
				URL:          item.QuotedTweet.URL,
				AuthorHandle: item.QuotedTweet.AuthorHandle,
				AuthorName:   item.QuotedTweet.AuthorName,
				Text:         item.QuotedTweet.Text,
			}
		}
		if len(item.MediaItems) > 0 {
			one.MediaItems = make([]core.ExternalMediaItem, 0, len(item.MediaItems))
			for _, media := range item.MediaItems {
				one.MediaItems = append(one.MediaItems, core.ExternalMediaItem{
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
			one.Image = &core.ExternalImageInput{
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
	var externalErr *core.ExternalError
	if errors.As(err, &externalErr) {
		message := strings.TrimSpace(externalErr.Message)
		switch externalErr.Kind {
		case core.ExternalErrorUnmounted:
			return bridge.Errorf(409, "library_unmounted", "%s", message)
		case core.ExternalErrorReadOnly:
			return bridge.Errorf(423, "library_read_only", "%s", message)
		case core.ExternalErrorDisconnected:
			return bridge.Errorf(503, "library_disconnected", "%s", message)
		case core.ExternalErrorImageBytesRequired:
			return bridge.Errorf(422, "image_bytes_required", "%s", message)
		case core.ExternalErrorInvalidInput:
			return bridge.Errorf(400, "invalid_parameter", "%s", message)
		default:
			return bridge.Errorf(500, "internal_error", "%s", message)
		}
	}
	return bridge.Errorf(500, "internal_error", "本地库写入失败：%v", err)
}
