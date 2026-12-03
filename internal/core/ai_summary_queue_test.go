package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// syncNoteTweetForTest 真实同步一条纯文字 X 推文，返回刚落库的条目。
func syncNoteTweetForTest(t *testing.T, store *LibraryStore, tweetID, text string) AssetItem {
	t.Helper()
	report, err := store.SyncExternalXBookmarks(ExternalSyncBatch{
		Source: ExternalSourceXBookmark,
		Items: []ExternalSyncItem{{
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
func syncImageTweetForTest(t *testing.T, store *LibraryStore, tweetID, fileName string) AssetItem {
	t.Helper()
	report, err := store.SyncExternalXBookmarks(ExternalSyncBatch{
		Source: ExternalSourceXBookmark,
		Items: []ExternalSyncItem{{
			ExternalID:   tweetID + "#0",
			TweetID:      tweetID,
			Kind:         "image",
			Name:         "X-bar-" + tweetID + ".png",
			Text:         "图片帖正文：" + tweetID,
			URL:          "https://x.com/bar/status/" + tweetID,
			AuthorHandle: "bar",
			MediaIndex:   intPtr(0),
			MediaTotal:   1,
			Image: &ExternalImageInput{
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
func findItemByExternalID(t *testing.T, store *LibraryStore, externalID string) AssetItem {
	t.Helper()
	for _, item := range store.Items() {
		if item.ExternalID == externalID {
			return item
		}
	}
	t.Fatalf("找不到 external_id=%s 的条目", externalID)
	return AssetItem{}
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
	for _, item := range []AssetItem{note, image} {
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

	hits := store.FilterItems(ItemQuery{Text: "向量检索", Filter: SidebarFilter{Kind: FilterAll}})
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
	if got := DisplayTitleForGroup(mustGroupForItem(t, store, locked.ID)); got != "我的手工标题" {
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
	if err := store.UpdateAIConfig(AIConfig{
		Enabled: true, BaseURL: server.URL + "/v1", Model: "test-model", APIKey: testAIAPIKey, TimeoutSec: 5,
	}); err != nil {
		t.Fatalf("保存 AI 测试配置失败: %v", err)
	}
	item := syncNoteTweetForTest(t, store, "666", "失败也不能丢的规则标题正文")
	originalTitle := s4FindItem(t, store, item.ID).Title
	if strings.TrimSpace(originalTitle) == "" {
		t.Fatalf("测试前提不成立：规则标题不应为空")
	}
	ruleHits := idsOf(store.FilterItems(ItemQuery{Text: "失败也不能丢", Filter: SidebarFilter{Kind: FilterAll}}))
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
	if got := idsOf(store.FilterItems(ItemQuery{Text: "失败也不能丢", Filter: SidebarFilter{Kind: FilterAll}})); len(got) != 1 {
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
	for _, item := range []AssetItem{first, second} {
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
func mustGroupForItem(t *testing.T, store *LibraryStore, itemID string) ItemGroup {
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
