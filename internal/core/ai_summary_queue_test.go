package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/ai"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

// syncNoteTweetForTest 真实同步一条纯文字 X 推文，返回刚落库的条目。
func syncNoteTweetForTest(t *testing.T, store *LibraryStore, tweetID, text string) model.AssetItem {
	t.Helper()
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   tweetID,
			TweetID:      tweetID,
			Kind:         "note",
			Name:         "X-foo-" + tweetID,
			Text:         text,
			Note:         "Foo (@foo)\n\n" + text,
			URL:          "https://x.com/foo/status/" + tweetID,
			AuthorHandle: "foo",
			AuthorName:   "Foo",
		}},
	})
	if err != nil {
		t.Fatalf("同步纯文字推文失败: %v", err)
	}
	if report.Inserted != 1 || report.Failed != 0 {
		t.Fatalf("同步纯文字推文结果不符: %+v", report)
	}
	return findItemByExternalID(t, store, tweetID)
}

// syncImageTweetForTest 真实同步一条单图 X 推文，返回刚落库的图片条目。
func syncImageTweetForTest(t *testing.T, store *LibraryStore, tweetID, fileName string) model.AssetItem {
	t.Helper()
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   tweetID + "#0",
			TweetID:      tweetID,
			Kind:         "image",
			Name:         "X-bar-" + tweetID + ".png",
			Text:         "图片帖正文：" + tweetID,
			URL:          "https://x.com/bar/status/" + tweetID,
			AuthorHandle: "bar",
			MediaIndex:   intPtr(0),
			MediaTotal:   1,
			Image: &model.ExternalImageInput{
				URL:      "https://pbs.twimg.com/media/" + tweetID + ".png",
				FileName: fileName,
				Bytes:    s4PNGBytes(),
			},
		}},
	})
	if err != nil {
		t.Fatalf("同步图片推文失败: %v", err)
	}
	if report.Inserted != 1 || report.Failed != 0 {
		t.Fatalf("同步图片推文结果不符: %+v", report)
	}
	return findItemByExternalID(t, store, tweetID+"#0")
}

// findItemByExternalID 按 external_id 在内存条目里定位条目。
func findItemByExternalID(t *testing.T, store *LibraryStore, externalID string) model.AssetItem {
	t.Helper()
	for _, item := range store.Items() {
		if item.ExternalID == externalID {
			return item
		}
	}
	t.Fatalf("找不到 external_id=%s 的条目", externalID)
	return model.AssetItem{}
}

// newAISummaryTestStore 建真实临时库并把 AI 配置指向假服务端（真实写 ai-config.json）。
func newAISummaryTestStore(t *testing.T, harness *aiChatTestServer) *LibraryStore {
	t.Helper()
	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	if err := store.UpdateAIConfig(harness.config()); err != nil {
		t.Fatalf("保存 AI 测试配置失败: %v", err)
	}
	return store
}

// readItemMetaMap 读回条目 external_meta 并解析成 map。
func readItemMetaMap(t *testing.T, store *LibraryStore, itemID string) map[string]any {
	t.Helper()
	_, _, metaJSON, ok := externalRowValues(t, store, itemID)
	if !ok {
		t.Fatalf("找不到条目 %s 的外部元信息", itemID)
	}
	meta := map[string]any{}
	if strings.TrimSpace(metaJSON) == "" {
		return meta
	}
	if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
		t.Fatalf("解析条目 %s 的 external_meta 失败: %v（%s）", itemID, err, metaJSON)
	}
	return meta
}

// runOneAISummaryRound 模拟一个 worker 回合：领取任务 → 真实 HTTP 生成 → 回主线程落库。
func runOneAISummaryRound(t *testing.T, store *LibraryStore) (AISummaryJob, string, error) {
	t.Helper()
	job, ok, err := store.NextAISummaryJob()
	if err != nil {
		t.Fatalf("领取 AI 摘要任务失败: %v", err)
	}
	if !ok {
		t.Fatalf("仍有待生成摘要的组卡，却领不到任务")
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if err := store.CompleteAISummary(job, title, runErr); err != nil {
		t.Fatalf("回写 AI 摘要结果失败: %v", err)
	}
	return job, title, runErr
}

// TestAISummaryQueueDisabledMakesNoRequests 覆盖未配置 / 未开启时的零任务、零网络。
func TestAISummaryQueueDisabledMakesNoRequests(t *testing.T) {
	harness := newAIChatTestServer(t, "不该被调用")
	store := newTestLibraryStore(t)
	note := syncNoteTweetForTest(t, store, "111", "本地检索的召回率优化经验")

	// 未注入配置路径：视作未开启，队列为空且不报错
	if job, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("未配置 AI 时不应领取任务: ok=%v err=%v job=%+v", ok, err, job)
	}
	if _, err := store.StartAISummaryBackfill(); err == nil || !strings.Contains(err.Error(), "尚未设置 AI 配置文件路径") {
		t.Fatalf("未配置 AI 时补生成应给出明确提示: %v", err)
	}
	if _, exists := readItemMetaMap(t, store, note.ID)["ai_title_status"]; exists {
		t.Fatalf("未开启 AI 时不应写入排队状态")
	}

	// 配置路径已注入但开关关闭：仍然零请求
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	disabled := harness.config()
	disabled.Enabled = false
	if err := store.UpdateAIConfig(disabled); err != nil {
		t.Fatalf("保存关闭态配置失败: %v", err)
	}
	if job, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("AI 关闭时不应领取任务: ok=%v err=%v job=%+v", ok, err, job)
	}
	if _, err := store.StartAISummaryBackfill(); err == nil || !strings.Contains(err.Error(), "未开启") {
		t.Fatalf("AI 关闭时补生成应提示未开启: %v", err)
	}
	if err := store.UpdateAIConfig(harness.config()); err != nil {
		t.Fatalf("重新开启 AI 配置失败: %v", err)
	}
	if got := len(harness.requests); got != 0 {
		t.Fatalf("未开启 / 未配置时绝不能发网络请求: got %d", got)
	}
}

// TestAISummaryBackfillGeneratesTitlesAndIndexesFTS 覆盖批量补生成：
// 规则标题 → AI 标题同步全组成员 → FTS 索引重建 → 进度准确推进到结束态。
func TestAISummaryBackfillGeneratesTitlesAndIndexesFTS(t *testing.T) {
	harness := newAIChatTestServer(t, "本地向量检索调优的七个关键参数")
	store := newAISummaryTestStore(t, harness)

	note := syncNoteTweetForTest(t, store, "111", "把本地向量检索的召回率从 78% 提到 92% 的七个参数调整经验")
	image := syncImageTweetForTest(t, store, "222", "X-bar-222.png")
	material := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if material == nil {
		t.Fatalf("本机素材入库失败: %s", banner(t, store))
	}

	progress, err := store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	if !progress.Running || progress.Total != 2 || progress.Done != 0 || progress.Failed != 0 {
		t.Fatalf("补生成初始进度不符: %+v", progress)
	}

	firstJob, firstTitle, firstErr := runOneAISummaryRound(t, store)
	if firstErr != nil {
		t.Fatalf("第一次生成失败: %v", firstErr)
	}
	if firstTitle != "本地向量检索调优的七个关键参数" {
		t.Fatalf("生成的标题不符: %q", firstTitle)
	}
	if firstJob.Model != "test-model" || len(firstJob.MemberIDs) != 1 {
		t.Fatalf("任务快照不符: %+v", firstJob)
	}
	if after := store.AISummaryProgress(); after.Done != 1 || !after.Running {
		t.Fatalf("第一轮后进度不符: %+v", after)
	}

	secondJob, secondTitle, secondErr := runOneAISummaryRound(t, store)
	if secondErr != nil || secondTitle != firstTitle {
		t.Fatalf("第二次生成失败: title=%q err=%v", secondTitle, secondErr)
	}
	if secondJob.ItemID == firstJob.ItemID {
		t.Fatalf("两轮应领取不同的组卡: %s", secondJob.ItemID)
	}
	if done := store.AISummaryProgress(); done.Running || done.Done != 2 || done.Failed != 0 || done.Total != 2 {
		t.Fatalf("批量补生成结束态不符: %+v", done)
	}
	if _, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("补生成完成后不应再有任务: ok=%v err=%v", ok, err)
	}
	if got := len(harness.requests); got != 2 {
		t.Fatalf("应恰好发起 2 次真实请求: got %d", got)
	}

	// 同组全部成员改名 + 状态就绪 + FTS 命中新标题
	for _, item := range []model.AssetItem{note, image} {
		updated := s4FindItem(t, store, item.ID)
		if updated.Title != "本地向量检索调优的七个关键参数" {
			t.Fatalf("条目 %s 标题未同步: %q", item.ID, updated.Title)
		}
		if updated.AITitleStatus != aiTitleStatusReady || updated.AITitleModel != "test-model" || updated.AITitleError != "" {
			t.Fatalf("条目 %s 的 AI 状态不符: status=%q model=%q err=%q", item.ID, updated.AITitleStatus, updated.AITitleModel, updated.AITitleError)
		}
		meta := readItemMetaMap(t, store, item.ID)
		if meta["ai_title_status"] != aiTitleStatusReady || meta["ai_title_model"] != "test-model" {
			t.Fatalf("条目 %s 的 external_meta 未记录 AI 状态: %+v", item.ID, meta)
		}
		if _, exists := meta["ai_title_error"]; exists {
			t.Fatalf("成功入库不应保留 ai_title_error: %+v", meta)
		}
	}

	hits := store.FilterItems(model.ItemQuery{Text: "向量检索", Filter: model.SidebarFilter{Kind: model.FilterAll}})
	if got := idsOf(hits); len(got) != 2 {
		t.Fatalf("新标题应重建 FTS 并可检索: got %v", got)
	}
	if materialAfter := s4FindItem(t, store, material.ID); materialAfter.Title == "本地向量检索调优的七个关键参数" {
		t.Fatalf("素材库条目不应被 AI 标题改写")
	}
}

// TestAISummaryManualTitleLockIsNeverOverwritten 覆盖手改标题加锁：加锁组卡永不入队，AI 也绝不覆盖。
func TestAISummaryManualTitleLockIsNeverOverwritten(t *testing.T) {
	harness := newAIChatTestServer(t, "AI 想覆盖的手改标题")
	store := newAISummaryTestStore(t, harness)

	locked := syncNoteTweetForTest(t, store, "333", "手改标题测试帖正文")
	other := syncImageTweetForTest(t, store, "444", "X-bar-444.png")

	store.UpdateGroupTitle(locked.ID, "我的手工标题")
	lockedItem := s4FindItem(t, store, locked.ID)
	if !lockedItem.TitleLocked || lockedItem.Title != "我的手工标题" {
		t.Fatalf("手改标题应加锁: %+v", lockedItem)
	}
	meta := readItemMetaMap(t, store, locked.ID)
	if locked := meta["title_locked"]; locked != true {
		t.Fatalf("手改标题应把 title_locked 写进 external_meta: %+v", meta)
	}
	if got := model.DisplayTitleForGroup(mustGroupForItem(t, store, locked.ID)); got != "我的手工标题" {
		t.Fatalf("加锁组卡展示标题应直接用手改标题: %q", got)
	}

	progress, err := store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	if progress.Total != 1 {
		t.Fatalf("加锁组卡不应计入补生成: %+v", progress)
	}
	job, title, runErr := runOneAISummaryRound(t, store)
	if runErr != nil || title != "AI 想覆盖的手改标题" {
		t.Fatalf("生成结果不符: title=%q err=%v", title, runErr)
	}
	if job.ItemID == locked.ID {
		t.Fatalf("加锁组卡不应被领取")
	}
	if updated := s4FindItem(t, store, locked.ID); updated.Title != "我的手工标题" || !updated.TitleLocked {
		t.Fatalf("加锁标题绝不能被 AI 覆盖: %+v", updated)
	}
	if updated := s4FindItem(t, store, other.ID); updated.Title != "AI 想覆盖的手改标题" {
		t.Fatalf("未加锁组卡应正常生成: %q", updated.Title)
	}
	if done := store.AISummaryProgress(); done.Running || done.Done != 1 || done.Total != 1 {
		t.Fatalf("结束态进度不符: %+v", done)
	}
}

// TestAISummaryMidFlightLockDiscardsResult 覆盖「生成期间用户手改标题」：结果直接丢弃，状态回到未排队。
func TestAISummaryMidFlightLockDiscardsResult(t *testing.T) {
	harness := newAIChatTestServer(t, "AI 生成的标题不该覆盖")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "555", "生成期间被手改的帖子正文")

	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	store.UpdateTitle(item.ID, "生成期间我手改的标题")
	if err := store.CompleteAISummary(job, title, nil); err != nil {
		t.Fatalf("回写结果不应报错: %v", err)
	}
	updated := s4FindItem(t, store, item.ID)
	if updated.Title != "生成期间我手改的标题" {
		t.Fatalf("在飞结果必须丢弃，不能覆盖手改标题: %q", updated.Title)
	}
	if updated.AITitleStatus == aiTitleStatusReady {
		t.Fatalf("被丢弃的结果不能标记 ready: %q", updated.AITitleStatus)
	}
	if done := store.AISummaryProgress(); done.Running || done.Done != 1 {
		t.Fatalf("丢弃的结果也应推进进度: %+v", done)
	}
}

// TestAISummaryFailureKeepsOriginalTitle 覆盖服务端 500：只记 failed + 中文原因，原名与 FTS 原样保留。
func TestAISummaryFailureKeepsOriginalTitle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"upstream exploded key=`+testAIAPIKey+`"}}`)
	}))
	defer server.Close()

	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	if err := store.UpdateAIConfig(ai.AIConfig{
		Enabled: true, BaseURL: server.URL + "/v1", Model: "test-model", APIKey: testAIAPIKey, TimeoutSec: 5,
	}); err != nil {
		t.Fatalf("保存 AI 测试配置失败: %v", err)
	}
	item := syncNoteTweetForTest(t, store, "666", "失败也不能丢的规则标题正文")
	originalTitle := s4FindItem(t, store, item.ID).Title
	if strings.TrimSpace(originalTitle) == "" {
		t.Fatalf("测试前提不成立：规则标题不应为空")
	}
	ruleHits := idsOf(store.FilterItems(model.ItemQuery{Text: "失败也不能丢", Filter: model.SidebarFilter{Kind: model.FilterAll}}))
	if len(ruleHits) != 1 {
		t.Fatalf("测试前提不成立：原名应可检索: %v", ruleHits)
	}

	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	_, runErr := store.RunAISummaryJob(ctx, job)
	if runErr == nil {
		t.Fatalf("服务端 500 应返回错误")
	}
	if err := store.CompleteAISummary(job, "", runErr); err != nil {
		t.Fatalf("失败回写不应返回错误: %v", err)
	}

	updated := s4FindItem(t, store, item.ID)
	if updated.Title != originalTitle {
		t.Fatalf("失败绝不能覆写原标题: got %q want %q", updated.Title, originalTitle)
	}
	if updated.AITitleStatus != aiTitleStatusFailed {
		t.Fatalf("失败应记录 failed: %q", updated.AITitleStatus)
	}
	if !strings.Contains(updated.AITitleError, "HTTP 500") {
		t.Fatalf("失败原因应含状态码: %q", updated.AITitleError)
	}
	if strings.Contains(updated.AITitleError, testAIAPIKey) {
		t.Fatalf("失败原因绝不能包含明文密钥: %q", updated.AITitleError)
	}
	meta := readItemMetaMap(t, store, item.ID)
	if meta["ai_title_status"] != aiTitleStatusFailed {
		t.Fatalf("external_meta 应记录 failed: %+v", meta)
	}
	if _, exists := meta["ai_title_model"]; exists {
		t.Fatalf("失败时不应写模型名: %+v", meta)
	}
	if got := idsOf(store.FilterItems(model.ItemQuery{Text: "失败也不能丢", Filter: model.SidebarFilter{Kind: model.FilterAll}})); len(got) != 1 {
		t.Fatalf("失败后原规则标题仍应可检索: %v", got)
	}
	if progress := store.AISummaryProgress(); progress.Running || progress.Failed != 1 || progress.Done != 0 || progress.LastError == "" {
		t.Fatalf("失败进度不符: %+v", progress)
	}
}

// TestAISummaryCompleteRejectsReadOnlyAndDisconnected 覆盖只读 / 离线时拒绝回写，标题保持原样。
func TestAISummaryCompleteRejectsReadOnlyAndDisconnected(t *testing.T) {
	harness := newAIChatTestServer(t, "只读时不该写入的标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "777", "只读保护下的帖子正文")
	originalTitle := s4FindItem(t, store, item.ID).Title

	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	store.IsLibraryReadOnly = true
	if err := store.CompleteAISummary(job, title, nil); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读保护下应拒绝回写: %v", err)
	}
	if got := s4FindItem(t, store, item.ID).Title; got != originalTitle {
		t.Fatalf("只读保护下标题不得变化: %q", got)
	}
	store.IsLibraryReadOnly = false

	store.IsLibraryDisconnected = true
	if err := store.CompleteAISummary(job, title, nil); err == nil || !strings.Contains(err.Error(), "失联") {
		t.Fatalf("库失联时应拒绝回写: %v", err)
	}
	store.IsLibraryDisconnected = false

	// 状态仍是 processing：调用方据错误提示重试或停止
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(item.ID)); !strings.Contains(got, aiTitleStatusProcessing) {
		t.Fatalf("拒绝回写时不应改状态: %q", got)
	}
}

// TestAISummaryStopAndInterruptedReset 覆盖「一键停止」与「重开库复位 processing」两条队列边界。
func TestAISummaryStopAndInterruptedReset(t *testing.T) {
	harness := newAIChatTestServer(t, "停止前的中间标题")
	store := newAISummaryTestStore(t, harness)
	first := syncNoteTweetForTest(t, store, "888", "第一条待生成帖子")
	second := syncImageTweetForTest(t, store, "999", "X-bar-999.png")

	progress, err := store.StartAISummaryBackfill()
	if err != nil || progress.Total != 2 || !progress.Running {
		t.Fatalf("启动补生成失败: progress=%+v err=%v", progress, err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	store.StopAISummaryBackfill()
	if stopped := store.AISummaryProgress(); stopped.Running {
		t.Fatalf("停止后进度应结束: %+v", stopped)
	}
	if _, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("停止后不应再领取任务: ok=%v err=%v", ok, err)
	}
	if err := store.CompleteAISummary(job, title, nil); err != nil {
		t.Fatalf("停止后在飞结果应被静默丢弃: %v", err)
	}
	if got := s4FindItem(t, store, job.ItemID).Title; got == title {
		t.Fatalf("停止后过期代号结果不得写库: %q", got)
	}
	for _, item := range []model.AssetItem{first, second} {
		if status, exists := readItemMetaMap(t, store, item.ID)["ai_title_status"]; exists {
			t.Fatalf("停止后应清空排队状态: %s => %v", item.ID, status)
		}
	}

	// 重新入队并领取一条（留下 processing），然后模拟进程重启
	progress, err = store.StartAISummaryBackfill()
	if err != nil || progress.Total != 2 {
		t.Fatalf("再次启动补生成失败: progress=%+v err=%v", progress, err)
	}
	claimed, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("重启前应领取到任务: ok=%v err=%v", ok, err)
	}
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(claimed.ItemID)); !strings.Contains(got, aiTitleStatusProcessing) {
		t.Fatalf("领取后应落库 processing: %q", got)
	}

	root := store.CurrentLocation.RootPath
	configPath := store.aiConfigPath
	store.Close()
	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	reopened.SetAIConfigPath(configPath)
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })

	if status := readItemMetaMap(t, reopened, claimed.ItemID)["ai_title_status"]; status != aiTitleStatusPending {
		t.Fatalf("重开库应把 processing 复位为 pending: %v", status)
	}
	if again, ok, err := reopened.NextAISummaryJob(); err != nil || !ok {
		t.Fatalf("重开库后应能重新领取: ok=%v err=%v", ok, err)
	} else if again.ItemID != claimed.ItemID {
		t.Fatalf("重开库后应优先领取被中断的组卡: got %s want %s", again.ItemID, claimed.ItemID)
	}
}

// TestAISummaryEnqueueRules 覆盖入库即排队的三条规则：仅在开启时、收藏夹组卡、未加锁。
func TestAISummaryEnqueueRules(t *testing.T) {
	harness := newAIChatTestServer(t, "排队规则测试标题")
	store := newTestLibraryStore(t)
	material := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if material == nil {
		t.Fatalf("本机素材入库失败: %s", banner(t, store))
	}
	if _, exists := readItemMetaMap(t, store, material.ID)["ai_title_status"]; exists {
		t.Fatalf("未开启 AI 时本机素材不应有排队状态")
	}

	store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	if err := store.UpdateAIConfig(harness.config()); err != nil {
		t.Fatalf("保存 AI 测试配置失败: %v", err)
	}
	item := syncNoteTweetForTest(t, store, "1010", "开启 AI 后新收藏的帖子正文")
	if status := readItemMetaMap(t, store, item.ID)["ai_title_status"]; status != aiTitleStatusPending {
		t.Fatalf("开启 AI 后新收藏夹组卡应自动排队: %v", status)
	}

	// 手改标题加锁后再次入队请求必须被忽略
	store.UpdateTitle(item.ID, "我手动改过的标题")
	store.StopAISummaryBackfill()
	if status, exists := readItemMetaMap(t, store, item.ID)["ai_title_status"]; exists {
		t.Fatalf("停止后应清空排队状态: %v", status)
	}
	store.EnqueueNewCollectionAISummary([]string{item.ID})
	if status, exists := readItemMetaMap(t, store, item.ID)["ai_title_status"]; exists {
		t.Fatalf("已加锁组卡绝不能再入队: %v", status)
	}

	// 素材库条目入队请求同样是空操作
	newMaterial := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	store.EnqueueNewCollectionAISummary([]string{newMaterial.ID})
	if _, exists := readItemMetaMap(t, store, newMaterial.ID)["ai_title_status"]; exists {
		t.Fatalf("素材库条目不应进入 AI 摘要队列")
	}
}

// TestAISummaryProgressZeroValue 覆盖空库补生成：总计 0、结束态，不产生任何任务。
func TestAISummaryProgressZeroValue(t *testing.T) {
	harness := newAIChatTestServer(t, "空库不该有任务")
	store := newAISummaryTestStore(t, harness)
	store.IngestImageBytes(s4PNGBytes(), ".png", false)

	progress, err := store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("空库补生成不应报错: %v", err)
	}
	if progress.Running || progress.Total != 0 || progress.Done != 0 || progress.Failed != 0 {
		t.Fatalf("空库补生成进度不符: %+v", progress)
	}
	if job, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("空库不应有任务: ok=%v err=%v job=%+v", ok, err, job)
	}
	if got := len(harness.requests); got != 0 {
		t.Fatalf("空库补生成不应发请求: %d", got)
	}
}

func TestAISummaryProviderSwitchUsesBoundProvider(t *testing.T) {
	first := newAIChatTestServer(t, "第一个提供方标题")
	second := newAIChatTestServer(t, "第二个提供方标题")
	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{
		{ID: "p_first", Name: "第一", BaseURL: first.config().BaseURL, APIKey: "first-key", TimeoutSec: 5},
		{ID: "p_second", Name: "第二", BaseURL: second.config().BaseURL, APIKey: "second-key", TimeoutSec: 5},
	}
	settings.Features[ai.AIFeatureTitleSummary] = ai.AIFeatureBinding{Enabled: true, ProviderID: "p_first", Model: "first-model"}
	if err := store.UpdateAISettings(settings); err != nil {
		t.Fatal(err)
	}
	item := syncNoteTweetForTest(t, store, "3030", "多提供方切换测试正文")
	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatal(err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok || job.ProviderID != "p_first" || job.Model != "first-model" {
		t.Fatalf("任务绑定不符: %+v ok=%v err=%v", job, ok, err)
	}
	if _, err := store.RunAISummaryJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(first.requests) != 1 || len(second.requests) != 0 || first.requests[0].Model != "first-model" {
		t.Fatalf("第一提供方请求不符: first=%d second=%d", len(first.requests), len(second.requests))
	}
	if err := store.CompleteAISummary(job, "第一个提供方标题", nil); err != nil {
		t.Fatal(err)
	}
	store.UpdateTitle(item.ID, "切提供方前手改锁定")
	settings.Features[ai.AIFeatureTitleSummary] = ai.AIFeatureBinding{Enabled: true, ProviderID: "p_second", Model: "second-model"}
	if err := store.UpdateAISettings(settings); err != nil {
		t.Fatal(err)
	}
	other := syncNoteTweetForTest(t, store, "3031", "切换后应走第二提供方的正文")
	_ = other
	job, ok, err = store.NextAISummaryJob()
	if err != nil || !ok || job.ProviderID != "p_second" {
		t.Fatalf("切换后任务绑定不符: %+v ok=%v err=%v", job, ok, err)
	}
	if _, err := store.RunAISummaryJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(first.requests) != 1 || len(second.requests) != 1 || second.requests[0].Model != "second-model" || second.auth[0] != "Bearer second-key" {
		t.Fatalf("第二提供方请求不符: first=%d second=%d auth=%v", len(first.requests), len(second.requests), second.auth)
	}
	job.ProviderID = "missing"
	if _, err := store.RunAISummaryJob(context.Background(), job); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("已删除提供方应明确报错: %v", err)
	}
}

// TestAISummaryProgressAdvancesOnlyWithinBatch 覆盖进度钳制：补生成期间新入库条目不会把 Done 顶过 Total。
func TestAISummaryProgressAdvancesOnlyWithinBatch(t *testing.T) {
	harness := newAIChatTestServer(t, "批次进度钳制标题")
	store := newAISummaryTestStore(t, harness)
	syncNoteTweetForTest(t, store, "1212", "批次内第一条帖子")
	progress, err := store.StartAISummaryBackfill()
	if err != nil || progress.Total != 1 {
		t.Fatalf("启动补生成失败: progress=%+v err=%v", progress, err)
	}
	// 批次启动后新收藏一条：会入队，但不占批次名额
	syncNoteTweetForTest(t, store, "1313", "批次外新收藏的帖子")
	runOneAISummaryRound(t, store)
	if done := store.AISummaryProgress(); done.Running || done.Done != 1 || done.Total != 1 {
		t.Fatalf("批次进度不应被新条目顶过总数: %+v", done)
	}
	// 批次结束后新条目仍在队列里，可正常领取
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("批次外条目仍应可领取: ok=%v err=%v", ok, err)
	}
	if !strings.HasPrefix(job.ItemID, "a-") {
		t.Fatalf("任务条目 ID 不合法: %q", job.ItemID)
	}
}

// mustGroupForItem 取条目所在组卡（找不到直接失败）。
func mustGroupForItem(t *testing.T, store *LibraryStore, itemID string) model.ItemGroup {
	t.Helper()
	group, ok := store.GroupForItem(itemID)
	if !ok {
		t.Fatalf("找不到条目 %s 所在组卡", itemID)
	}
	return group
}

// TestAISummaryClosedLibraryDiscardsInFlightResult 覆盖退出 / 切库：关闭连接后回传的旧结果一律丢弃，
// 重开库时被中断的 processing 自动复位为 pending，绝不给别的库或别的进程写脏标题。
func TestAISummaryClosedLibraryDiscardsInFlightResult(t *testing.T) {
	harness := newAIChatTestServer(t, "关闭后才回来的人工标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "1414", "关闭库前正在生成的帖子正文")
	originalTitle := s4FindItem(t, store, item.ID).Title

	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	root := store.CurrentLocation.RootPath
	configPath := store.aiConfigPath
	store.Close()
	if err := store.CompleteAISummary(job, title, nil); err != nil {
		t.Fatalf("关闭后回传旧结果应被静默丢弃: %v", err)
	}

	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	reopened.SetAIConfigPath(configPath)
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })

	if got := s4FindItem(t, reopened, item.ID).Title; got != originalTitle {
		t.Fatalf("关闭后旧结果不得写进新库: got %q want %q", got, originalTitle)
	}
	if status := readItemMetaMap(t, reopened, item.ID)["ai_title_status"]; status != aiTitleStatusPending {
		t.Fatalf("重开库应把 processing 复位为 pending: %v", status)
	}
}

// TestAISummarySwitchLibraryDiscardsInFlightResult 覆盖切库：上一个库的在飞结果绝不能写进新库，
// 即使新库里的数字主键刚好与旧任务相同（IDs 都从 a-1 起）。
func TestAISummarySwitchLibraryDiscardsInFlightResult(t *testing.T) {
	harness := newAIChatTestServer(t, "旧库的在飞标题")
	store := newAISummaryTestStore(t, harness)
	oldItem := syncNoteTweetForTest(t, store, "1515", "旧库里的帖子正文")

	// 不启动补生成：走「新收藏自动入队」的普通路径，领取时的代号必须非零才不会被当成有效领取
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	// 切到一个全新库，并在里面收一条「主键同为 a-1」的收藏夹帖子
	otherRoot := t.TempDir()
	if !store.SelectDirectory(otherRoot, false) {
		t.Fatalf("切换到新库失败: %s", store.OnboardingErrorMessage)
	}
	newItem := syncNoteTweetForTest(t, store, "1616", "新库里的帖子正文")
	if newItem.ID != oldItem.ID {
		t.Fatalf("测试前提不成立：两个库的首条条目主键应相同（old=%s new=%s）", oldItem.ID, newItem.ID)
	}
	newTitle := s4FindItem(t, store, newItem.ID).Title

	if err := store.CompleteAISummary(job, title, nil); err != nil {
		t.Fatalf("切库后旧结果应被静默丢弃: %v", err)
	}
	if got := s4FindItem(t, store, newItem.ID).Title; got != newTitle || got == title {
		t.Fatalf("旧库的在飞结果绝不能写进新库: got %q want %q（AI 标题 %q）", got, newTitle, title)
	}
}

// TestTitleLockPersistsAcrossReopen 覆盖手改标题锁的落库与重开读回：title_locked 只靠已有 external_meta 承载。
func TestTitleLockPersistsAcrossReopen(t *testing.T) {
	store := newTestLibraryStore(t)
	item := syncNoteTweetForTest(t, store, "1717", "加锁持久化测试的帖子正文")
	store.UpdateTitle(item.ID, "手改并加锁的标题")
	if meta := readItemMetaMap(t, store, item.ID); meta["title_locked"] != true {
		t.Fatalf("手改标题应把 title_locked 写进 external_meta: %+v", meta)
	}

	root := store.CurrentLocation.RootPath
	store.Close()
	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })

	reloaded := s4FindItem(t, reopened, item.ID)
	if !reloaded.TitleLocked || reloaded.Title != "手改并加锁的标题" {
		t.Fatalf("重开库后应保留手改标题锁: %+v", reloaded)
	}
}

// TestGroupAITitleStatusAggregatesAllMembers 覆盖 B4：多成员组的状态必须按全组聚合，
// 不能拿首个非空值代表全组（否则「老成员 ready + 新并入成员 pending」会提前终止队列）。
func TestGroupAITitleStatusAggregatesAllMembers(t *testing.T) {
	cases := []struct {
		name     string
		statuses []string
		want     string
	}{
		{name: "单成员 ready", statuses: []string{aiTitleStatusReady}, want: aiTitleStatusReady},
		{name: "单成员 pending", statuses: []string{aiTitleStatusPending}, want: aiTitleStatusPending},
		{name: "单成员空", statuses: []string{""}, want: ""},
		{name: "ready+pending 不得算就绪", statuses: []string{aiTitleStatusReady, aiTitleStatusPending}, want: aiTitleStatusPending},
		{name: "ready+空 不得算就绪", statuses: []string{aiTitleStatusReady, ""}, want: ""},
		{name: "pending 优先于 failed", statuses: []string{aiTitleStatusFailed, aiTitleStatusPending}, want: aiTitleStatusPending},
		{name: "processing 优先级最高", statuses: []string{aiTitleStatusReady, aiTitleStatusPending, aiTitleStatusProcessing}, want: aiTitleStatusProcessing},
		{name: "failed 优先于全就绪判定", statuses: []string{aiTitleStatusReady, aiTitleStatusFailed}, want: aiTitleStatusFailed},
		{name: "全部 ready 才算就绪", statuses: []string{aiTitleStatusReady, aiTitleStatusReady}, want: aiTitleStatusReady},
		{name: "大写状态同样识别", statuses: []string{"READY", "Ready"}, want: aiTitleStatusReady},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := model.ItemGroup{Key: "x:1"}
			for i, status := range tc.statuses {
				group.Members = append(group.Members, model.AssetItem{ID: "a-" + strconv.Itoa(i+1), AITitleStatus: status})
			}
			if got := groupAITitleStatus(group); got != tc.want {
				t.Fatalf("groupAITitleStatus(%v) = %q, want %q", tc.statuses, got, tc.want)
			}
		})
	}
	if got := groupAITitleStatus(model.ItemGroup{}); got != "" {
		t.Fatalf("空组应返回空串: %q", got)
	}
}

// TestAISummaryMultiMemberPartialReadyIsEnqueued 覆盖 B4 的队列影响：
// 组内已有 ready 成员 + 新并入成员（pending/空）时，队列不得跳过该组。
func TestAISummaryMultiMemberPartialReadyIsEnqueued(t *testing.T) {
	harness := newAIChatTestServer(t, "多成员组补全后的统一标题")
	store := newAISummaryTestStore(t, harness)

	// 同一推文的两张图 → 同一个组卡（成员 0 为封面）
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
			{
				ExternalID: "2020#0", TweetID: "2020", Kind: "image", Name: "X-bar-2020.png",
				Text: "多图帖正文", URL: "https://x.com/bar/status/2020", AuthorHandle: "bar",
				MediaIndex: intPtr(0), MediaTotal: 2,
				Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/2020-0.png", FileName: "X-bar-2020.png", Bytes: s4PNGBytes()},
			},
			{
				ExternalID: "2020#1", TweetID: "2020", Kind: "image", Name: "X-bar-2020-b.png",
				Text: "多图帖正文", URL: "https://x.com/bar/status/2020", AuthorHandle: "bar",
				MediaIndex: intPtr(1), MediaTotal: 2,
				Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/2020-1.png", FileName: "X-bar-2020-b.png", Bytes: s4PNGBytes()},
			},
		},
	})
	if err != nil {
		t.Fatalf("同步多图推文失败: %v", err)
	}
	if report.Inserted != 2 || report.Failed != 0 {
		t.Fatalf("同步多图推文结果不符: %+v", report)
	}
	first := findItemByExternalID(t, store, "2020#0")
	second := findItemByExternalID(t, store, "2020#1")
	if first.ID == second.ID {
		t.Fatalf("测试前提不成立：应落库两张图条目")
	}
	group := mustGroupForItem(t, store, first.ID)
	if len(group.Members) != 2 {
		t.Fatalf("测试前提不成立：应聚合出 2 成员组卡，实际 %d", len(group.Members))
	}

	// 模拟「老成员已就绪、新并入成员还没状态」：库与内存同时改写
	readyID := group.Members[0].ID
	staleID := group.Members[1].ID
	for _, id := range []string{readyID, staleID} {
		status := aiTitleStatusReady
		if id == staleID {
			status = ""
		}
		s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`,
			`{"ai_title_status":`+strconv.Quote(status)+`}`, parseDBID(id))
	}
	if !store.SelectDirectory(store.CurrentLocation.RootPath, false) {
		t.Fatalf("重新加载测试库失败: %s", store.OnboardingErrorMessage)
	}
	reloaded := mustGroupForItem(t, store, readyID)
	if got := groupAITitleStatus(reloaded); got == aiTitleStatusReady {
		t.Fatalf("组内仍有未就绪成员时不得判定整组就绪")
	}

	progress, err := store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	if progress.Total != 1 {
		t.Fatalf("未全组就绪的组卡必须计入补生成: %+v", progress)
	}
	job, title, runErr := runOneAISummaryRound(t, store)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}
	if title != "多成员组补全后的统一标题" {
		t.Fatalf("生成的标题不符: %q", title)
	}
	if job.ItemID != readyID && job.ItemID != staleID {
		t.Fatalf("任务条目应在该组内: %q", job.ItemID)
	}
	for _, id := range []string{readyID, staleID} {
		updated := s4FindItem(t, store, id)
		if updated.Title != "多成员组补全后的统一标题" || updated.AITitleStatus != aiTitleStatusReady {
			t.Fatalf("成员 %s 应同步新标题与 ready 状态: title=%q status=%q", id, updated.Title, updated.AITitleStatus)
		}
	}
	if got := groupAITitleStatus(mustGroupForItem(t, store, readyID)); got != aiTitleStatusReady {
		t.Fatalf("补全后整组应就绪: %q", got)
	}
}

// TestAISummaryCorruptGroupMetaAbortsWrite 覆盖 B3：组内 external_meta 损坏时明确报错，
// 不得静默当成空对象把已有 title_locked 清掉。
func TestAISummaryCorruptGroupMetaAbortsWrite(t *testing.T) {
	harness := newAIChatTestServer(t, "损坏元信息下的标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "2121", "external_meta 损坏的帖子正文")
	dbID := parseDBID(item.ID)

	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, `{"title_locked":true, bad`, dbID)

	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}
	if err := store.CompleteAISummary(job, title, nil); err == nil {
		t.Fatalf("external_meta 损坏时必须明确报错")
	}
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, dbID); got != `{"title_locked":true, bad` {
		t.Fatalf("损坏的 external_meta 必须原样保留: %q", got)
	}
	if got := s4FindItem(t, store, item.ID).Title; got == title {
		t.Fatalf("写库失败时绝不能覆盖标题: %q", got)
	}
	if progress := store.AISummaryProgress(); progress.Running {
		t.Fatalf("写库失败后进度不得永久卡在运行中: %+v", progress)
	}
}

// TestAISummaryMidFlightSQLLockIsNeverOverwritten 覆盖 B3：在途 AI 期间通过 SQLite 直接加锁 +
// 两个 worker 连续返回，必须既不覆盖标题也不抹掉 title_locked。
func TestAISummaryMidFlightSQLLockIsNeverOverwritten(t *testing.T) {
	harness := newAIChatTestServer(t, "AI 想写进去的标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "2222", "在途期间被数据库直接加锁的帖子正文")
	dbID := parseDBID(item.ID)

	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	firstJob, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到第一个任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	title, runErr := store.RunAISummaryJob(ctx, firstJob)
	cancel()
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	// 在途期间：另一条路径直接改库并加锁（模拟另一个进程/窗口手改标题）
	s5ExecSQL(t, store, `UPDATE items SET name = ?, external_meta = ? WHERE id = ?`,
		"数据库里手改的标题", `{"title_locked":true}`, dbID)

	// 第一个 worker 回传：内存里还没加锁，写库前必须从数据库最新事实发现锁并中止
	if err := store.CompleteAISummary(firstJob, title, nil); err != nil {
		t.Fatalf("发现加锁后应静默丢弃结果而非报错: %v", err)
	}
	if got := queryText(t, store, `SELECT name FROM items WHERE id = ?`, dbID); got != "数据库里手改的标题" {
		t.Fatalf("AI 绝不能覆盖数据库里手改的标题: %q", got)
	}
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, dbID); !strings.Contains(got, `"title_locked":true`) {
		t.Fatalf("AI 绝不能抹掉 title_locked: %q", got)
	}
	if !s4FindItem(t, store, item.ID).TitleLocked {
		t.Fatalf("内存条目应同步为已加锁")
	}

	// 第二个 worker 连续返回：组卡已加锁，连任务都不该再被领取
	if job, ok, err := store.NextAISummaryJob(); err != nil || ok {
		t.Fatalf("已加锁组卡不应再被领取: ok=%v err=%v job=%+v", ok, err, job)
	}
	if err := store.CompleteAISummary(firstJob, "第二个 worker 的标题", nil); err != nil {
		t.Fatalf("重复回传应被静默丢弃: %v", err)
	}
	if got := queryText(t, store, `SELECT name FROM items WHERE id = ?`, dbID); got != "数据库里手改的标题" {
		t.Fatalf("重复回传也不得覆盖手改标题: %q", got)
	}
	if got := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, dbID); !strings.Contains(got, `"title_locked":true`) {
		t.Fatalf("重复回传也不得抹掉 title_locked: %q", got)
	}
}

// TestAISummaryWriteFailureKeepsProgressHonest 覆盖 B3/B5：写库被注入失败时必须回写 failed、
// 推进进度并结束 Running，不能把 processing 与「运行中」永久留在内存里。
func TestAISummaryWriteFailureKeepsProgressHonest(t *testing.T) {
	harness := newAIChatTestServer(t, "写库失败时不该落盘的标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "2323", "写库失败测试的帖子正文")
	originalTitle := s4FindItem(t, store, item.ID).Title

	progress, err := store.StartAISummaryBackfill()
	if err != nil || !progress.Running || progress.Total != 1 {
		t.Fatalf("启动补生成失败: progress=%+v err=%v", progress, err)
	}
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.AISummaryContext()
	defer cancel()
	title, runErr := store.RunAISummaryJob(ctx, job)
	if runErr != nil {
		t.Fatalf("生成标题失败: %v", runErr)
	}

	// 注入故障：任何把 name 改成 AI 标题的写库都失败（真实 SQLite 触发器，不打桩 core 逻辑）
	s5ExecSQL(t, store, `CREATE TRIGGER ai_block_name BEFORE UPDATE OF name ON items
WHEN NEW.name = '写库失败时不该落盘的标题'
BEGIN SELECT RAISE(ABORT, '测试注入：写标题失败'); END`)

	if err := store.CompleteAISummary(job, title, nil); err == nil {
		t.Fatalf("写库失败时必须如实返回错误")
	}
	if got := s4FindItem(t, store, item.ID).Title; got != originalTitle {
		t.Fatalf("写库失败不得改动标题: got %q want %q", got, originalTitle)
	}
	if got := s4FindItem(t, store, item.ID).AITitleStatus; got == aiTitleStatusProcessing {
		t.Fatalf("写库失败后不得把成员永久留在 processing: %q", got)
	}
	after := store.AISummaryProgress()
	if after.Running {
		t.Fatalf("写库失败后进度必须收尾，不能永久 Running: %+v", after)
	}
	if after.Failed != 1 || after.LastError == "" {
		t.Fatalf("写库失败应计入失败并记录原因: %+v", after)
	}

	// 失败状态已如实落库（failed 需手动/再次补生成才重试，不会自动重刷）
	if got := s4FindItem(t, store, item.ID).AITitleStatus; got != aiTitleStatusFailed {
		t.Fatalf("写库失败应记录 failed: %q", got)
	}

	// 数据库恢复后重新补生成即可再次领取并落盘
	s5ExecSQL(t, store, `DROP TRIGGER ai_block_name`)
	if _, err := store.StartAISummaryBackfill(); err != nil {
		t.Fatalf("数据库恢复后重新补生成失败: %v", err)
	}
	if _, title, runErr := runOneAISummaryRound(t, store); runErr != nil || title != "写库失败时不该落盘的标题" {
		t.Fatalf("数据库恢复后应能正常落盘: title=%q err=%v", title, runErr)
	}
	if got := s4FindItem(t, store, item.ID).Title; got != "写库失败时不该落盘的标题" {
		t.Fatalf("数据库恢复后标题应更新: %q", got)
	}
}

// TestAISummaryReadOnlyAndDisconnectedResetInFlight 覆盖 B5：只读 / 失联导致无法写库时，
// 内存里的 processing 必须复位、进度必须结束，不能永久卡死。
func TestAISummaryReadOnlyAndDisconnectedResetInFlight(t *testing.T) {
	cases := []struct {
		name  string
		state func(*LibraryStore)
		reset func(*LibraryStore)
	}{
		{name: "只读保护", state: func(s *LibraryStore) { s.IsLibraryReadOnly = true }, reset: func(s *LibraryStore) { s.IsLibraryReadOnly = false }},
		{name: "库失联", state: func(s *LibraryStore) { s.IsLibraryDisconnected = true }, reset: func(s *LibraryStore) { s.IsLibraryDisconnected = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newAIChatTestServer(t, tc.name+"时的标题")
			store := newAISummaryTestStore(t, harness)
			item := syncNoteTweetForTest(t, store, "2424", tc.name+"场景下的帖子正文")
			originalTitle := s4FindItem(t, store, item.ID).Title

			if _, err := store.StartAISummaryBackfill(); err != nil {
				t.Fatalf("启动补生成失败: %v", err)
			}
			job, ok, err := store.NextAISummaryJob()
			if err != nil || !ok {
				t.Fatalf("应领取到任务: ok=%v err=%v", ok, err)
			}
			ctx, cancel := store.AISummaryContext()
			defer cancel()
			title, runErr := store.RunAISummaryJob(ctx, job)
			if runErr != nil {
				t.Fatalf("生成标题失败: %v", runErr)
			}
			if got := s4FindItem(t, store, item.ID).AITitleStatus; got != aiTitleStatusProcessing {
				t.Fatalf("领取后内存状态应为 processing: %q", got)
			}

			tc.state(store)
			if err := store.CompleteAISummary(job, title, nil); err == nil {
				t.Fatalf("%s 时应拒绝回写并如实报错", tc.name)
			}
			if got := s4FindItem(t, store, item.ID).AITitleStatus; got == aiTitleStatusProcessing {
				t.Fatalf("%s 后内存不得永久停在 processing: %q", tc.name, got)
			}
			if progress := store.AISummaryProgress(); progress.Running {
				t.Fatalf("%s 后进度必须收尾: %+v", tc.name, progress)
			}
			if got := s4FindItem(t, store, item.ID).Title; got != originalTitle {
				t.Fatalf("%s 时标题不得变化: %q", tc.name, got)
			}
			tc.reset(store)
		})
	}
}

// TestAISummaryGenerationAdvancesOnReadOnlyOpenAndClose 覆盖 B5：
// 只读打开 / 失联 / 关闭都必须推进 AI 队列代号，让旧结果彻底失去写库机会。
func TestAISummaryGenerationAdvancesOnReadOnlyOpenAndClose(t *testing.T) {
	harness := newAIChatTestServer(t, "代号推进测试标题")
	store := newAISummaryTestStore(t, harness)
	syncNoteTweetForTest(t, store, "2525", "代号推进测试的帖子正文")

	before := store.aiSummaryGeneration()
	store.Close()
	if after := store.aiSummaryGeneration(); after <= before {
		t.Fatalf("Close 必须推进 AI 队列代号: before=%d after=%d", before, after)
	}
	if progress := store.AISummaryProgress(); progress.Running {
		t.Fatalf("Close 后进度必须结束: %+v", progress)
	}

	// 只读打开：另建一个 store 指向同一库，走 OpenInReadOnlyProtection
	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	t.Cleanup(func() { reopened.Close() })
	if !reopened.SelectDirectory(store.CurrentLocation.RootPath, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	readOnlyBefore := reopened.aiSummaryGeneration()
	reopened.closeDatabaseQuietly()
	if !reopened.OpenInReadOnlyProtection() {
		t.Fatalf("只读打开应成功")
	}
	if after := reopened.aiSummaryGeneration(); after <= readOnlyBefore {
		t.Fatalf("只读打开必须推进 AI 队列代号: before=%d after=%d", readOnlyBefore, after)
	}
	if progress := reopened.AISummaryProgress(); progress.Running {
		t.Fatalf("只读打开后进度必须结束: %+v", progress)
	}

	// 失联：同样要推进代号并结束进度
	disconnected := NewLibraryStore()
	disconnected.SetClock(func() time.Time { return time.Now() })
	disconnected.SetTrashService(newTempTrashService(t))
	disconnected.SetNotifier(newRecordNotifier())
	t.Cleanup(func() { disconnected.Close() })
	disconnected.enterDisconnectedState(libfs.NewLibraryLocation(t.TempDir()))
	if progress := disconnected.AISummaryProgress(); progress.Running {
		t.Fatalf("失联后进度必须结束: %+v", progress)
	}
}

// TestAIGroupMetaCASRollsBackOnConcurrentChange 覆盖 B3 的「检查—写入窗口」封死：
// 模拟读完全部元信息之后、真正写库之前被并发改过 external_meta，事务必须整体回滚、一条都不许落盘。
func TestAIGroupMetaCASRollsBackOnConcurrentChange(t *testing.T) {
	harness := newAIChatTestServer(t, "并发窗口测试标题")
	store := newAISummaryTestStore(t, harness)
	item := syncNoteTweetForTest(t, store, "2626", "并发窗口测试的帖子正文")
	dbID := parseDBID(item.ID)
	group := mustGroupForItem(t, store, item.ID)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	metas, raws, err := store.readAIGroupMetas(ctx, []int64{dbID})
	if err != nil {
		t.Fatalf("读取组元信息失败: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("应读到 1 条元信息: %+v", metas)
	}
	// 模拟并发写入：读完之后另一条路径改了 external_meta
	concurrent := `{"title_locked":true,"note":"并发写入的内容"}`
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, concurrent, dbID)

	// 用读到的旧原串构造 CAS 事务：守卫必须发现不一致并让事务整体回滚
	meta := metas[dbID]
	meta["ai_title_status"] = aiTitleStatusReady
	encoded, encErr := model.EncodeExternalMeta(meta)
	if encErr != nil {
		t.Fatalf("序列化元信息失败: %v", encErr)
	}
	stmts := make([]sqlite.Statement, 0, 2)
	guards := make(map[int]int64, 1)
	stmts = appendMetaCAS(stmts, guards, dbID, casMetaStatement(dbID, encoded, raws[dbID]), raws[dbID])
	_, txErr := store.db.Transaction(ctx, stmts)
	if txErr == nil {
		t.Fatalf("原值已被并发修改时 CAS 事务必须失败")
	}
	casErr, ok := translateMetaCASError(txErr, guards)
	if !ok {
		t.Fatalf("应识别为 CAS 冲突: %v", txErr)
	}
	if !strings.Contains(casErr.Error(), "并发修改") {
		t.Fatalf("CAS 冲突错误文案不符: %v", casErr)
	}
	if got := queryText(t, store, `SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, dbID); got != concurrent {
		t.Fatalf("CAS 冲突后不得留下半截写入: got %q want %q", got, concurrent)
	}

	// 再走一次真实的 applyAIGroupTitle：写库前的锁检查必须直接中止，绝不覆盖 name
	if err := store.applyAIGroupTitle(group, "并发窗口测试标题", "test-model"); err == nil {
		t.Fatalf("数据库已加锁时 applyAIGroupTitle 必须中止")
	}
	if got := queryText(t, store, `SELECT name FROM items WHERE id = ?`, dbID); got == "并发窗口测试标题" {
		t.Fatalf("applyAIGroupTitle 绝不能写 items.name: %q", got)
	}
	if !s4FindItem(t, store, item.ID).TitleLocked {
		t.Fatalf("内存条目应同步为已加锁")
	}
}

// TestAISummaryClaimSkipsDBOnlyLock 覆盖 B3 的领取侧：加锁只落在数据库、内存还没同步时，
// 队列必须按数据库事实跳过该组卡（否则会反复发请求、结果又永远被丢弃，队列原地打转）。
func TestAISummaryClaimSkipsDBOnlyLock(t *testing.T) {
	harness := newAIChatTestServer(t, "数据库加锁后的标题")
	store := newAISummaryTestStore(t, harness)
	// 先同步未加锁的、再同步要加锁的：新条目排在最前，保证领取时会先扫到「库里已加锁」那张
	freeItem := syncNoteTweetForTest(t, store, "2828", "未加锁的帖子正文")
	lockedItem := syncNoteTweetForTest(t, store, "2727", "只在数据库里加锁的帖子正文")

	// 只改数据库：内存条目的 TitleLocked 仍为 false（保留 pending 状态，模拟「库里已排队 + 库里已加锁」）
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`,
		`{"title_locked":true,"ai_title_status":"pending"}`, parseDBID(lockedItem.ID))
	if s4FindItem(t, store, lockedItem.ID).TitleLocked {
		t.Fatalf("测试前提不成立：内存条目此时不应已加锁")
	}

	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应能领取到未加锁组卡: ok=%v err=%v", ok, err)
	}
	if job.ItemID != freeItem.ID {
		t.Fatalf("应跳过只在数据库里加锁的组卡: got %s want %s", job.ItemID, freeItem.ID)
	}
	if !s4FindItem(t, store, lockedItem.ID).TitleLocked {
		t.Fatalf("领取时应把数据库的加锁事实同步到内存")
	}
	if got := queryText(t, store, `SELECT name FROM items WHERE id = ?`, parseDBID(lockedItem.ID)); got == "数据库加锁后的标题" {
		t.Fatalf("被跳过的加锁组卡标题不得变化: %q", got)
	}
}

// TestAISummaryBackfillDoesNotStrandInFlightAutoJob 覆盖 B2：
// 自动队列已领取在途任务 A（processing）期间触发 StartAISummaryBackfill，不得使 A 过期被丢弃并卡死在 processing；
// 同时批次中新增入库的帖子 C 不得把进度顶过 Total。
func TestAISummaryBackfillDoesNotStrandInFlightAutoJob(t *testing.T) {
	harness := newAIChatTestServer(t, "新 AI 标题")
	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))

	// 1. 先关闭 AI 入库一条待补生成的历史帖子 B，再开启 AI 入库帖子 A（A 自动进入 pending）
	disabledCfg := harness.config()
	disabledCfg.Enabled = false
	if err := store.UpdateAIConfig(disabledCfg); err != nil {
		t.Fatalf("写入禁用 AI 配置失败: %v", err)
	}
	itemB := syncNoteTweetForTest(t, store, "7102", "历史未生成标题的帖子 B")
	if err := store.UpdateAIConfig(harness.config()); err != nil {
		t.Fatalf("开启 AI 配置失败: %v", err)
	}
	itemA := syncNoteTweetForTest(t, store, "7101", "自动队列先领取的在飞帖子 A")

	// 2. 先领取 A（状态进入 processing，模拟 worker 正在请求模型）
	jobA, ok, err := store.NextAISummaryJob()
	if err != nil || !ok || jobA.ItemID != itemA.ID {
		t.Fatalf("应先领取自动队列帖子 A: ok=%v err=%v job=%+v", ok, err, jobA)
	}
	if status := readItemMetaMap(t, store, itemA.ID)["ai_title_status"]; status != aiTitleStatusProcessing {
		t.Fatalf("领取后 A 应处于 processing: %v", status)
	}

	// 3. 在 A 仍在飞时触发补生成：A 与 B 共 2 组计入批次，且不得递增 aiGeneration 导致 A 作废
	prog, err := store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("启动补生成失败: %v", err)
	}
	if !prog.Running || prog.Total != 2 || prog.Done != 0 || prog.Failed != 0 {
		t.Fatalf("补生成初始进度不符: %+v", prog)
	}

	// 4. 在飞任务 A 正常返回并回写：标题应落库、状态变为 ready、批次进度记 1/2
	ctxA, cancelA := store.AISummaryContext()
	titleA, runErrA := store.RunAISummaryJob(ctxA, jobA)
	cancelA()
	if runErrA != nil {
		t.Fatalf("执行在飞任务 A 失败: %v", runErrA)
	}
	if err := store.CompleteAISummary(jobA, titleA, nil); err != nil {
		t.Fatalf("回写在飞任务 A 失败: %v", err)
	}
	gotA := s4FindItem(t, store, itemA.ID)
	if gotA.Title != "新 AI 标题" || gotA.AITitleStatus != aiTitleStatusReady {
		t.Fatalf("在飞任务 A 绝不能被补生成作废或卡死: %+v", gotA)
	}
	if mid := store.AISummaryProgress(); !mid.Running || mid.Done != 1 || mid.Total != 2 {
		t.Fatalf("完成 A 后补生成进度应为 1/2 且仍在运行: %+v", mid)
	}

	// 5. 补生成运行期间新入库帖子 C：会入自动队列，但不能挤占或顶过批次 Total=2
	itemC := syncNoteTweetForTest(t, store, "7103", "补生成期间新入库的帖子 C")

	// 6. 跑完 B 与 C：补生成最终 Done=2/Total=2/Running=false，且 A/B/C 三条全部 ready
	for i := 0; i < 2; i++ {
		if _, _, err := runOneAISummaryRound(t, store); err != nil {
			t.Fatalf("执行第 %d 个剩余任务失败: %v", i+1, err)
		}
	}
	if job, more, err := store.NextAISummaryJob(); err != nil || more {
		t.Fatalf("队列应已清空: more=%v err=%v job=%+v", more, err, job)
	}
	done := store.AISummaryProgress()
	if done.Running || done.Total != 2 || done.Done != 2 || done.Failed != 0 {
		t.Fatalf("补生成收尾进度不符（C 不得膨胀进度）: %+v", done)
	}
	for _, id := range []string{itemA.ID, itemB.ID, itemC.ID} {
		got := s4FindItem(t, store, id)
		if got.Title != "新 AI 标题" || got.AITitleStatus != aiTitleStatusReady {
			t.Fatalf("条目 %s 应完成 AI 标题生成: %+v", id, got)
		}
	}
}
