package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	syncDownloadBudgetMessage = "原图较大，桌面端下载超时，下次同步会重试"
	syncDeadlineMessage       = "桌面端处理超时，本次未写入，下次同步会重试"
)

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request, origin, extensionID string, originPresent bool) {
	if !originPresent {
		writeError(w, http.StatusForbidden, "forbidden_origin", "配对请求必须来自浏览器扩展页面（缺少 Origin）")
		return
	}
	var body struct {
		ClientName  string `json:"client_name"`
		ExtensionID string `json:"extension_id"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if !validExtensionID(body.ExtensionID) {
		writeError(w, http.StatusBadRequest, "invalid_extension_id", "extension_id 必须是 32 位 a–p 小写字母")
		return
	}
	if extensionID != body.ExtensionID {
		writeError(w, http.StatusForbidden, "forbidden_origin", "请求来源与 extension_id 不一致")
		return
	}
	if !s.pairs.HasExtension(body.ExtensionID) && s.pairs.Count() >= MaxPairings {
		writeError(w, http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 assetry 菜单里断开扩展连接")
		return
	}
	now, key := s.now(), rateKey(origin, originPresent)
	if !s.allowAttempt(w, key, now) {
		return
	}
	s.limiter.record(key, now)

	clientName := sanitizeClientName(body.ClientName)
	if !s.pendingPair.CompareAndSwap(0, 1) {
		writeError(w, http.StatusTooManyRequests, "pair_pending", "已有配对请求正在等待确认，请先在 assetry 主窗口处理")
		return
	}
	defer s.pendingPair.Store(0)

	approved := make(chan bool, 1)
	go func() {
		approved <- s.approver.ApprovePairing(PairingRequest{ClientName: clientName, ExtensionID: body.ExtensionID}, s.opts.PairTimeout)
	}()
	timer := time.NewTimer(s.opts.PairTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case ok := <-approved:
		if !ok {
			writeError(w, http.StatusForbidden, "pair_rejected", "配对已被拒绝，或未在规定时间内完成确认")
			return
		}
	case <-timer.C:
		writeError(w, http.StatusForbidden, "pair_timeout", "配对等待超时（未在 60 秒内完成确认）")
		return
	case <-s.stopCh:
		writeError(w, http.StatusForbidden, "pair_rejected", "本地桥接服务正在退出，配对已取消")
		return
	}

	token, err := s.pairs.Add(body.ExtensionID, clientName)
	if err != nil {
		if errors.Is(err, ErrPairingLimit) {
			writeError(w, http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 assetry 菜单里断开扩展连接")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "保存配对凭证失败："+err.Error())
		return
	}
	s.echoCORS(w, origin)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	payload, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
	payload.LibraryStatus = normalizeLibraryStatus(payload.LibraryStatus)
	payload.LibraryName = displayOnlyName(payload.LibraryName)
	writeJSON(w, http.StatusOK, payload)
}

func normalizeLibraryStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "unmounted", "read_only", "disconnected":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "ready"
	}
}

func displayOnlyName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return strings.TrimSpace(stripControlChars(trimmed))
}

func (s *Server) handleClip(w http.ResponseWriter, r *http.Request) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && strings.HasPrefix(mediaType, "multipart/") {
		s.handleClipMultipart(w, r)
		return
	}
	s.handleClipJSON(w, r)
}

func (s *Server) submitClip(w http.ResponseWriter, ctx context.Context, req ClipRequest) {
	itemID, err := callBackendContext(s, ctx, s.opts.CallTimeout, func(call *Call) (string, error) { return s.backend.Clip(call, req) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item_id": itemID})
}

func (s *Server) handleClipJSON(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind      string `json:"kind"`
		URL       string `json:"url"`
		SourceURL string `json:"source_url"`
		Title     string `json:"title"`
		Note      string `json:"note"`
		Body      string `json:"body"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	switch kind {
	case "image":
		s.handleClipJSONImage(w, r, body.URL, body.SourceURL, body.Title, body.Note)
		return
	case "link":
		if err := requireHTTPURL("url", body.URL, true); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
			return
		}
	case "note":
		if strings.TrimSpace(body.Body) == "" {
			writeError(w, http.StatusBadRequest, "invalid_parameter", "笔记片段缺少正文")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid_parameter", fmt.Sprintf("不支持的收容类型: %q（只支持 link / note / image）", body.Kind))
		return
	}
	if err := requireHTTPURL("source_url", body.SourceURL, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	s.submitClip(w, r.Context(), ClipRequest{
		Kind: kind, URL: strings.TrimSpace(body.URL), SourceURL: strings.TrimSpace(body.SourceURL),
		Title: body.Title, Note: body.Note, Body: body.Body, Ctx: r.Context(),
	})
}

func (s *Server) handleClipJSONImage(w http.ResponseWriter, r *http.Request, rawURL, sourceURL, title, note string) {
	if strings.TrimSpace(rawURL) == "" {
		writeBackendError(w, imageURLRejected("图片条目缺少图片地址"))
		return
	}
	if err := requireHTTPURL("source_url", sourceURL, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	if !s.ensureLibraryWritable(w) {
		return
	}
	downloadCtx, cancelDownload := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	image, err := s.fetcher.Fetch(downloadCtx, rawURL, title, sourceURL)
	cancelDownload()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	reqCtx, cancelReq := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancelReq()
	s.submitClip(w, reqCtx, ClipRequest{
		Kind: "image", URL: strings.TrimSpace(rawURL), SourceURL: strings.TrimSpace(sourceURL),
		Title: title, Note: note, FileName: image.FileName, ImageBytes: image.Bytes, Ctx: reqCtx,
	})
}

func (s *Server) ensureLibraryWritable(w http.ResponseWriter) bool {
	status, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	if err != nil {
		writeBackendError(w, err)
		return false
	}
	switch normalizeLibraryStatus(status.LibraryStatus) {
	case "unmounted":
		writeError(w, http.StatusConflict, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹")
		return false
	case "read_only":
		writeError(w, http.StatusLocked, "library_read_only", "资产库处于只读保护状态，无法写入新条目")
		return false
	case "disconnected":
		writeError(w, http.StatusServiceUnavailable, "library_disconnected", "资产库当前离线或不可用：请检查外接磁盘或库目录状态")
		return false
	}
	return true
}

func (s *Server) handleClipMultipart(w http.ResponseWriter, r *http.Request) {
	storageCtx, cancelStorage := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancelStorage()
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxMultipartBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("请求体超过 %d 字节上限", s.opts.MaxMultipartBytes))
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_body", "请求体不是合法的 multipart/form-data")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	if strings.ToLower(strings.TrimSpace(r.FormValue("kind"))) != "image" {
		writeError(w, http.StatusBadRequest, "invalid_parameter", "multipart 收容只接受 kind=image")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "image_bytes_required", "图片条目缺少 file 字段里的图片字节")
		return
	}
	defer file.Close()
	if header != nil && header.Size > s.opts.MaxImageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("图片超过 %d 字节上限", s.opts.MaxImageBytes))
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, s.opts.MaxImageBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "读取上传图片失败")
		return
	}
	if int64(len(data)) > s.opts.MaxImageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("图片超过 %d 字节上限", s.opts.MaxImageBytes))
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "image_bytes_required", "上传的图片内容为空")
		return
	}
	fileName := ""
	if header != nil {
		fileName = header.Filename
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = r.FormValue("name")
	}
	for _, field := range []string{"url", "source_url"} {
		if err := requireHTTPURL(field, r.FormValue(field), false); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
			return
		}
	}
	s.submitClip(w, storageCtx, ClipRequest{
		Kind: "image", URL: strings.TrimSpace(r.FormValue("url")), SourceURL: strings.TrimSpace(r.FormValue("source_url")),
		Title: r.FormValue("title"), Note: r.FormValue("note"), FileName: fileName, ImageBytes: data, Ctx: storageCtx,
	})
}

func (s *Server) handleXBookmarksCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TweetIDs []string `json:"tweet_ids"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if len(body.TweetIDs) > MaxCheckTweetIDs {
		writeError(w, http.StatusBadRequest, "too_many_tweet_ids", fmt.Sprintf("单次最多查询 %d 个推文 ID", MaxCheckTweetIDs))
		return
	}
	ids := make([]string, 0, len(body.TweetIDs))
	for _, raw := range body.TweetIDs {
		id := strings.TrimSpace(raw)
		if id == "" || len(id) > 32 || !isDigits(id) {
			writeError(w, http.StatusBadRequest, "invalid_tweet_id", fmt.Sprintf("推文 ID 必须是纯数字字符串: %q", raw))
			return
		}
		ids = append(ids, id)
	}
	existing, err := callBackend(s, func(call *Call) ([]string, error) { return s.backend.ExistingTweetIDs(call, ids) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if existing == nil {
		existing = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"existing_ids": existing})
}

func (s *Server) handleXBookmarksSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source     string     `json:"source"`
		FolderName string     `json:"folder_name"`
		Tags       []string   `json:"tags"`
		Items      []SyncItem `json:"items"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Source) != "x_bookmark" {
		writeError(w, http.StatusBadRequest, "invalid_source", "source 只能是 x_bookmark")
		return
	}
	if len(body.Items) > MaxSyncItems {
		writeError(w, http.StatusRequestEntityTooLarge, "too_many_items", fmt.Sprintf("单批最多同步 %d 条", MaxSyncItems))
		return
	}
	for i := range body.Items {
		body.Items[i].PrepareError = prepareSyncItem(&body.Items[i], s.opts.MaxImageBytes)
	}
	deadline := s.now().Add(s.opts.SyncDeadline)
	deadlineCtx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()

	if err := s.fillSyncImages(deadlineCtx, deadline, body.Items); err != nil {
		writeBackendError(w, err)
		return
	}
	wait := min(time.Until(deadline), s.opts.CallTimeout)
	if !s.now().Before(deadline) || wait <= 0 {
		writeJSON(w, http.StatusOK, buildSyncResult(body.Items))
		return
	}
	batch := SyncBatch{Source: "x_bookmark", FolderName: body.FolderName, Tags: body.Tags, Items: body.Items, Ctx: deadlineCtx}
	result, err := callBackendContext(s, deadlineCtx, wait, func(call *Call) (SyncResult, error) { return s.backend.SyncBookmarks(call, batch) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if result.Errors == nil {
		result.Errors = []ItemError{}
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) fillSyncImages(ctx context.Context, deadline time.Time, items []SyncItem) error {
	type target struct {
		index int
		urls  []string
	}
	var todo []target
	var ids []string
	for i := range items {
		item := &items[i]
		if item.PrepareError != "" || !strings.EqualFold(strings.TrimSpace(item.Kind), "image") ||
			(item.Image != nil && item.Image.DataBase64 != "") || len(item.ImageBytes) > 0 {
			continue
		}
		if candidates := twimgImageCandidates(item.Image); len(candidates) > 0 {
			todo = append(todo, target{index: i, urls: candidates})
			ids = append(ids, item.ExternalID)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	markAllTimeout := func() {
		for _, one := range todo {
			markSyncImageBudgetTimeout(&items[one.index])
		}
	}
	if time.Until(deadline) <= 0 {
		markAllTimeout()
		return nil
	}
	existing, err := callBackendContext(s, ctx, time.Until(deadline), func(call *Call) ([]string, error) {
		return s.backend.ExistingExternalIDs(call, "x_bookmark", ids)
	})
	if err != nil {
		var bridgeErr *Error
		if errors.As(err, &bridgeErr) && bridgeErr.Code == "main_thread_timeout" {
			markAllTimeout()
			return nil
		}
		return err
	}
	if len(existing) > 0 {
		skip := make(map[string]bool, len(existing))
		for _, id := range existing {
			skip[id] = true
		}
		kept := todo[:0]
		for _, one := range todo {
			if !skip[items[one.index].ExternalID] {
				kept = append(kept, one)
			}
		}
		todo = kept
	}
	if len(todo) == 0 {
		return nil
	}
	reserve := min(SyncDownloadReserve, s.opts.SyncDeadline/5)
	downloadDeadline := deadline.Add(-reserve)
	if budget := s.now().Add(s.opts.SyncDownloadBudget); budget.Before(downloadDeadline) {
		downloadDeadline = budget
	}
	budgetCtx, cancel := context.WithDeadline(ctx, downloadDeadline)
	defer cancel()
	slots := make(chan struct{}, imageFetchConcurrency)
	var wg sync.WaitGroup
	for _, one := range todo {
		wg.Add(1)
		go func(one target) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-budgetCtx.Done():
				markSyncImageBudgetTimeout(&items[one.index])
				return
			}
			image, err := s.fetcher.FetchFirst(budgetCtx, one.urls, items[one.index].Name, items[one.index].URL)
			if err != nil {
				if budgetCtx.Err() != nil {
					markSyncImageBudgetTimeout(&items[one.index])
				} else {
					items[one.index].PrepareError = err.Error()
				}
				return
			}
			items[one.index].ImageBytes = image.Bytes
			if items[one.index].Image == nil {
				items[one.index].Image = &SyncImage{URL: one.urls[0]}
			}
			items[one.index].Image.Filename = image.FileName
		}(one)
	}
	wg.Wait()
	for _, one := range todo {
		if item := &items[one.index]; len(item.ImageBytes) == 0 && item.PrepareError == "" {
			markSyncImageBudgetTimeout(item)
		}
	}
	return nil
}

func buildSyncResult(items []SyncItem) SyncResult {
	result := SyncResult{Errors: []ItemError{}}
	for _, item := range items {
		msg := item.PrepareError
		if msg == "" {
			msg = syncDeadlineMessage
		}
		result.Failed++
		result.Errors = append(result.Errors, ItemError{ExternalID: item.ExternalID, Message: msg})
	}
	return result
}

func markSyncImageBudgetTimeout(item *SyncItem) {
	item.ImageBytes, item.PrepareError = nil, syncDownloadBudgetMessage
}

func prepareSyncItem(item *SyncItem, maxImageBytes int64) string {
	externalID := strings.TrimSpace(item.ExternalID)
	if externalID == "" {
		return "条目缺少 external_id，已跳过"
	}
	if len([]rune(externalID)) > MaxExternalIDRunes {
		return fmt.Sprintf("external_id 超过 %d 字上限，已跳过", MaxExternalIDRunes)
	}
	for _, r := range externalID {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return "external_id 含空白或控制字符，已跳过"
		}
	}
	item.ExternalID = externalID
	switch strings.ToLower(strings.TrimSpace(item.Kind)) {
	case "image", "link", "note":
	default:
		return fmt.Sprintf("不支持的条目类型: %q，已跳过", item.Kind)
	}
	if item.Image == nil || item.Image.DataBase64 == "" {
		return ""
	}
	data, err := decodeBase64Image(item.Image.DataBase64)
	if err != nil {
		return "图片字节不是合法的 base64，已跳过该条"
	}
	if int64(len(data)) > maxImageBytes {
		return fmt.Sprintf("图片超过 %d 字节上限，已跳过该条", maxImageBytes)
	}
	item.ImageBytes, item.Image.DataBase64 = data, ""
	return ""
}

func decodeBase64Image(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if data, err := enc.DecodeString(trimmed); err == nil {
			return data, nil
		}
	}
	return nil, errors.New("不是合法的 base64")
}

func requireHTTPURL(field, raw string, required bool) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if required {
			return fmt.Errorf("缺少 %s", field)
		}
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s 必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）", field)
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
