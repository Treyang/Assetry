package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/facade"
)

// 本文件实现 L2 敏感变更的人工审批箱（ApprovalInbox）。
// 状态文件仅通过 appconfig.WriteConfigFileAtomic 原子写入用户配置目录（0600 权限），
// 绝不写进用户挂载目录，也不触发任何 SQLite 表迁移。

// ApprovalStatus 表示 L2 审批单的生命周期状态。
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
	ApprovalReverted ApprovalStatus = "reverted"
)

// L2 敏感变更工具名称常量。
const (
	ToolDeleteItems = "assetry_delete_items"
	ToolMoveItems   = "assetry_move_items"
	ToolSaveText    = "assetry_save_text"
)

const approvalStoreVersion = 1

// ApprovalTicket 是一条进入人工审批箱的 L2 变更请求。
type ApprovalTicket struct {
	ID           string         `json:"id"`
	Tool         string         `json:"tool"`  // "assetry_delete_items" | "assetry_move_items" | "assetry_save_text"
	Level        string         `json:"level"` // 固定 "L2"
	Summary      string         `json:"summary"`
	Args         map[string]any `json:"args"`
	Status       ApprovalStatus `json:"status"`
	CreatedAt    string         `json:"createdAt"`
	DecidedAt    string         `json:"decidedAt,omitempty"`
	DecisionNote string         `json:"decisionNote,omitempty"`
	Result       map[string]any `json:"result,omitempty"`
	CanRevert    bool           `json:"canRevert,omitempty"`
}

// approvalStoreFile 是落盘到 mcp-approvals.json 的结构化信封。
type approvalStoreFile struct {
	Version int              `json:"version"`
	Tickets []ApprovalTicket `json:"tickets"`
}

// ApprovalInbox 管理所有 L2 审批单的内存状态、并发安全与原子持久化。
// 锁序铁律：任何同时持有两把锁的路径必须先获取 execMu、再获取 mu，绝不反向加锁。
type ApprovalInbox struct {
	path     string
	execMu   sync.Mutex
	mu       sync.Mutex
	tickets  map[string]ApprovalTicket
	inFlight map[string]bool
}

// NewApprovalInbox 打开或初始化位于用户配置目录的审批箱状态文件。
// 文件不存在时初始化空箱；文件存在但损坏时拒绝覆写并直接返回错误。
func NewApprovalInbox(path string) (*ApprovalInbox, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("审批箱状态文件路径为空")
	}
	inbox := &ApprovalInbox{
		path:     trimmed,
		tickets:  make(map[string]ApprovalTicket),
		inFlight: make(map[string]bool),
	}
	raw, exists, err := appconfig.ReadConfigFile(trimmed)
	if err != nil {
		return nil, err
	}
	if !exists {
		return inbox, nil
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("审批箱状态文件已损坏（内容为空），拒绝覆写: %s", trimmed)
	}

	var stored approvalStoreFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&stored); err != nil {
		return nil, fmt.Errorf("审批箱状态文件 JSON 已损坏，拒绝覆写: %w", err)
	}
	if stored.Version != 0 && stored.Version != approvalStoreVersion {
		return nil, fmt.Errorf("审批箱状态文件版本不受支持（version=%d），拒绝覆写", stored.Version)
	}
	for _, ticket := range stored.Tickets {
		if err := validateStoredTicket(ticket); err != nil {
			return nil, fmt.Errorf("审批箱状态文件包含非法审批单，拒绝覆写: %w", err)
		}
		if _, dup := inbox.tickets[ticket.ID]; dup {
			return nil, fmt.Errorf("审批箱状态文件包含重复审批单 ID（%s），拒绝覆写", ticket.ID)
		}
		inbox.tickets[ticket.ID] = deepCopyTicket(ticket)
	}
	return inbox, nil
}

// validateStoredTicket 校验落盘审批单的必填字段与状态合法性。
func validateStoredTicket(t ApprovalTicket) error {
	if strings.TrimSpace(t.ID) == "" {
		return errors.New("审批单缺少 id")
	}
	if !isKnownL2Tool(t.Tool) {
		return fmt.Errorf("未知的 L2 工具: %q", t.Tool)
	}
	if !isValidApprovalStatus(t.Status) {
		return fmt.Errorf("未知的审批状态: %q", t.Status)
	}
	return nil
}

func isKnownL2Tool(tool string) bool {
	switch tool {
	case ToolDeleteItems, ToolMoveItems, ToolSaveText:
		return true
	default:
		return false
	}
}

func isValidApprovalStatus(status ApprovalStatus) bool {
	switch status {
	case ApprovalPending, ApprovalApproved, ApprovalRejected, ApprovalReverted:
		return true
	default:
		return false
	}
}

// Enqueue 将一条 L2 敏感变更请求写入审批箱并原子落盘，绝不直接修改资产库。
func (in *ApprovalInbox) Enqueue(tool, summary string, args map[string]any) (ApprovalTicket, error) {
	tool = strings.TrimSpace(tool)
	if !isKnownL2Tool(tool) {
		return ApprovalTicket{}, fmt.Errorf("仅允许 L2 敏感工具入审批箱，收到: %q", tool)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = fmt.Sprintf("待审批的 L2 变更：%s", tool)
	}

	now := time.Now().UTC()
	ticket := ApprovalTicket{
		ID:        identity.NewULID(now),
		Tool:      tool,
		Level:     ToolLevelL2,
		Summary:   summary,
		Args:      deepCopyMap(args),
		Status:    ApprovalPending,
		CreatedAt: now.Format(time.RFC3339Nano),
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	in.tickets[ticket.ID] = deepCopyTicket(ticket)
	if err := in.persistLocked(); err != nil {
		delete(in.tickets, ticket.ID)
		return ApprovalTicket{}, err
	}
	return deepCopyTicket(ticket), nil
}

// List 按创建时间倒序返回全部审批单的深拷贝。
func (in *ApprovalInbox) List() []ApprovalTicket {
	in.mu.Lock()
	defer in.mu.Unlock()

	out := make([]ApprovalTicket, 0, len(in.tickets))
	for _, t := range in.tickets {
		out = append(out, deepCopyTicket(t))
	}
	sort.Slice(out, func(i, j int) bool {
		ti, errI := parseTicketTime(out[i].CreatedAt)
		tj, errJ := parseTicketTime(out[j].CreatedAt)
		if errI == nil && errJ == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func parseTicketTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

// Get 按审批单 ID 返回深拷贝；不存在时返回 false。
func (in *ApprovalInbox) Get(id string) (ApprovalTicket, bool) {
	key := strings.TrimSpace(id)
	if key == "" {
		return ApprovalTicket{}, false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	t, ok := in.tickets[key]
	if !ok {
		return ApprovalTicket{}, false
	}
	return deepCopyTicket(t), true
}

// Reject 拒绝一条待审批的请求：仅允许 pending -> rejected，对资产库零副作用。
func (in *ApprovalInbox) Reject(id, reason string) (ApprovalTicket, error) {
	key := strings.TrimSpace(id)
	if key == "" {
		return ApprovalTicket{}, errors.New("审批单 ID 不能为空")
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	ticket, ok := in.tickets[key]
	if !ok {
		return ApprovalTicket{}, fmt.Errorf("找不到审批单: %s", key)
	}
	if in.inFlight[key] {
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 正在执行中，请稍候", key)
	}
	if ticket.Status != ApprovalPending {
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 当前状态为 %s，仅待审批状态允许拒绝", key, ticket.Status)
	}

	prev := deepCopyTicket(ticket)
	ticket.Status = ApprovalRejected
	ticket.DecidedAt = time.Now().UTC().Format(time.RFC3339Nano)
	ticket.DecisionNote = strings.TrimSpace(reason)
	if ticket.DecisionNote == "" {
		ticket.DecisionNote = "用户已拒绝该变更"
	}
	ticket.CanRevert = false
	in.tickets[key] = ticket
	if err := in.persistLocked(); err != nil {
		in.tickets[key] = prev
		return ApprovalTicket{}, err
	}
	return deepCopyTicket(ticket), nil
}

// Approve 人工批准一条 pending 审批单，并严格经由 *facade.Service 真实执行对应 L2 变更。
// 通过 execMu + inFlight 防止并发重放，也防止多条删除批次竞争同一个 PendingInPlaceDelete 槽位。
func (in *ApprovalInbox) Approve(ctx context.Context, id string, svc *facade.Service) (ApprovalTicket, error) {
	if svc == nil {
		return ApprovalTicket{}, errors.New("缺少能力门面服务，无法执行审批操作")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(id)
	if key == "" {
		return ApprovalTicket{}, errors.New("审批单 ID 不能为空")
	}

	in.execMu.Lock()
	defer in.execMu.Unlock()

	in.mu.Lock()
	ticket, ok := in.tickets[key]
	if !ok {
		in.mu.Unlock()
		return ApprovalTicket{}, fmt.Errorf("找不到审批单: %s", key)
	}
	if in.inFlight[key] {
		in.mu.Unlock()
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 正在执行中，请勿重复批准", key)
	}
	if ticket.Status != ApprovalPending {
		in.mu.Unlock()
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 当前状态为 %s，仅待审批状态允许批准", key, ticket.Status)
	}
	in.inFlight[key] = true
	snapshot := deepCopyTicket(ticket)
	in.mu.Unlock()

	defer func() {
		in.mu.Lock()
		delete(in.inFlight, key)
		in.mu.Unlock()
	}()

	var (
		result    map[string]any
		note      string
		canRevert bool
		execErr   error
	)

	switch snapshot.Tool {
	case ToolDeleteItems:
		result, note, canRevert, execErr = executeApprovedDelete(ctx, snapshot.Args, svc)
	case ToolMoveItems:
		result, note, canRevert, execErr = executeApprovedMove(ctx, snapshot.Args, svc)
	case ToolSaveText:
		result, note, execErr = executeApprovedSaveText(ctx, snapshot.Args, svc)
		canRevert = false
	default:
		execErr = fmt.Errorf("不支持审批执行的工具: %q", snapshot.Tool)
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	current := in.tickets[key]
	prev := deepCopyTicket(current)
	if execErr != nil {
		// 执行未通过（如文本外部冲突或只读拦截）：保留 pending 状态并如实记录失败原因，绝不静默覆盖
		current.DecisionNote = execErr.Error()
		if result != nil {
			current.Result = deepCopyMap(result)
		}
		in.tickets[key] = current
		if persistErr := in.persistLocked(); persistErr != nil {
			in.tickets[key] = prev
			return deepCopyTicket(prev), fmt.Errorf("%w（同时保存失败记录出错: %v）", execErr, persistErr)
		}
		return deepCopyTicket(current), execErr
	}

	current.Status = ApprovalApproved
	current.DecidedAt = time.Now().UTC().Format(time.RFC3339Nano)
	current.DecisionNote = note
	current.Result = deepCopyMap(result)
	current.CanRevert = canRevert
	in.tickets[key] = current
	if err := in.persistLocked(); err != nil {
		in.tickets[key] = prev
		return ApprovalTicket{}, err
	}
	return deepCopyTicket(current), nil
}

// Revert 撤回一条已批准且允许撤回（CanRevert == true）的 L2 变更。
func (in *ApprovalInbox) Revert(ctx context.Context, id string, svc *facade.Service) (ApprovalTicket, error) {
	if svc == nil {
		return ApprovalTicket{}, errors.New("缺少能力门面服务，无法执行撤回操作")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(id)
	if key == "" {
		return ApprovalTicket{}, errors.New("审批单 ID 不能为空")
	}

	in.execMu.Lock()
	defer in.execMu.Unlock()

	in.mu.Lock()
	ticket, ok := in.tickets[key]
	if !ok {
		in.mu.Unlock()
		return ApprovalTicket{}, fmt.Errorf("找不到审批单: %s", key)
	}
	if in.inFlight[key] {
		in.mu.Unlock()
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 正在执行中，请稍候", key)
	}
	if ticket.Status != ApprovalApproved || !ticket.CanRevert {
		in.mu.Unlock()
		return deepCopyTicket(ticket), fmt.Errorf("审批单 %s 当前不可撤回（status=%s, canRevert=%v）", key, ticket.Status, ticket.CanRevert)
	}
	in.inFlight[key] = true
	snapshot := deepCopyTicket(ticket)
	in.mu.Unlock()

	defer func() {
		in.mu.Lock()
		delete(in.inFlight, key)
		in.mu.Unlock()
	}()

	var (
		revertInfo map[string]any
		note       string
		revertErr  error
	)

	switch snapshot.Tool {
	case ToolDeleteItems:
		undoRes, err := svc.UndoDelete(ctx)
		if err != nil {
			revertErr = err
		} else if !undoRes.Restored {
			msg := strings.TrimSpace(undoRes.Message)
			if msg == "" {
				msg = "没有可撤回的删除记录"
			}
			revertErr = errors.New(msg)
		} else {
			note = undoRes.Message
			revertInfo = map[string]any{
				"restored": undoRes.Restored,
				"itemId":   undoRes.ItemID,
				"title":    undoRes.Title,
				"message":  undoRes.Message,
			}
		}
	case ToolMoveItems:
		revertInfo, note, revertErr = executeRevertMove(ctx, snapshot.Result, svc)
	default:
		revertErr = fmt.Errorf("工具 %q 不支持自动撤回", snapshot.Tool)
	}

	if revertErr != nil {
		return deepCopyTicket(snapshot), revertErr
	}

	in.mu.Lock()
	defer in.mu.Unlock()

	current := in.tickets[key]
	prev := deepCopyTicket(current)
	current.Status = ApprovalReverted
	current.CanRevert = false
	current.DecidedAt = time.Now().UTC().Format(time.RFC3339Nano)
	current.DecisionNote = note
	if current.Result == nil {
		current.Result = map[string]any{}
	}
	current.Result["revert"] = deepCopyMap(revertInfo)
	in.tickets[key] = current
	if err := in.persistLocked(); err != nil {
		in.tickets[key] = prev
		return ApprovalTicket{}, err
	}
	return deepCopyTicket(current), nil
}

// executeApprovedDelete 执行人工已批准的删除：若命中库内原文件二次确认，则显式提交 Confirmed=true 完成移入废纸篓。
func executeApprovedDelete(ctx context.Context, args map[string]any, svc *facade.Service) (map[string]any, string, bool, error) {
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return nil, "", false, err
	}
	// 将可能的 UID 规范化为条目 ID，确保 DeleteItems 精确匹配待确认批次
	resolvedIDs := resolveCanonicalItemIDs(ctx, svc, itemIDs)

	res, err := svc.DeleteItems(ctx, facade.DeleteItemsRequest{
		ItemIDs:   resolvedIDs,
		Confirmed: false,
	})
	if err != nil {
		return nil, "", false, err
	}
	if res.Outcome == "needs_confirm" {
		res, err = svc.DeleteItems(ctx, facade.DeleteItemsRequest{
			ItemIDs:   resolvedIDs,
			Confirmed: true,
		})
		if err != nil {
			return nil, "", false, err
		}
	}
	if res.Outcome != "performed" {
		msg := strings.TrimSpace(res.Message)
		if msg == "" {
			msg = fmt.Sprintf("删除未完成（outcome=%s）", res.Outcome)
		}
		return map[string]any{
			"outcome": res.Outcome,
			"message": msg,
			"canUndo": res.CanUndo,
		}, "", false, errors.New(msg)
	}
	return map[string]any{
		"outcome":      res.Outcome,
		"message":      res.Message,
		"canUndo":      res.CanUndo,
		"pendingCount": res.PendingCount,
		"itemIds":      resolvedIDs,
	}, res.Message, res.CanUndo, nil
}

// executeApprovedMove 执行人工已批准的跨挂载移动，并记录 origMounts 映射便于后续定位与撤回。
func executeApprovedMove(ctx context.Context, args map[string]any, svc *facade.Service) (map[string]any, string, bool, error) {
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return nil, "", false, err
	}
	targetMountUID, ok := getStringArg(args, "targetMountUid")
	if !ok || strings.TrimSpace(targetMountUID) == "" {
		return nil, "", false, errors.New("移动审批单缺少目标文件夹 targetMountUid")
	}
	targetMountUID = strings.TrimSpace(targetMountUID)

	resolvedIDs := make([]string, 0, len(itemIDs))
	origMounts := make(map[string]string, len(itemIDs))
	allHaveOrig := true
	for _, rawID := range itemIDs {
		detail, err := svc.GetItem(ctx, rawID)
		if err == nil && detail.ID != "" {
			resolvedIDs = append(resolvedIDs, detail.ID)
			if strings.TrimSpace(detail.MountUID) != "" && detail.MountUID != targetMountUID {
				origMounts[detail.ID] = detail.MountUID
			} else {
				allHaveOrig = false
			}
		} else {
			resolvedIDs = append(resolvedIDs, rawID)
			allHaveOrig = false
		}
	}

	res, err := svc.MoveToMount(ctx, facade.MoveToMountRequest{
		ItemIDs:        resolvedIDs,
		TargetMountUID: targetMountUID,
	})
	if err != nil {
		return nil, "", false, err
	}
	if res.Affected == 0 {
		return map[string]any{
			"affected":       0,
			"targetMountUid": targetMountUID,
			"origMounts":     origMounts,
		}, "", false, errors.New("移动未生效：没有可移动的实体文件（可能已在目标文件夹或缺少本地文件）")
	}

	// 记录原挂载映射，支持原位回退（至少存在可回退的原挂载记录）
	canRevert := allHaveOrig && len(origMounts) > 0 && res.Affected == len(origMounts)
	note := fmt.Sprintf("已移动 %d 个条目到目标文件夹", res.Affected)
	return map[string]any{
		"affected":       res.Affected,
		"updated":        res.Updated,
		"targetMountUid": targetMountUID,
		"origMounts":     origMounts,
	}, note, canRevert, nil
}

// executeRevertMove 按审批结果里保存的 origMounts 映射把已移动条目移回原挂载文件夹。
func executeRevertMove(ctx context.Context, result map[string]any, svc *facade.Service) (map[string]any, string, error) {
	if result == nil {
		return nil, "", errors.New("缺少原挂载记录，无法撤回移动")
	}
	origMounts, ok := extractStringMap(result["origMounts"])
	if !ok || len(origMounts) == 0 {
		return nil, "", errors.New("缺少有效的原挂载映射（origMounts），无法撤回移动")
	}
	// 按原挂载 UID 分组后逐组移回（顺序确定，单条与多条均兼容）
	byMount := make(map[string][]string)
	for itemID, origUID := range origMounts {
		if strings.TrimSpace(itemID) == "" || strings.TrimSpace(origUID) == "" {
			return nil, "", errors.New("原挂载映射包含空 ID 或空挂载 UID，无法撤回移动")
		}
		byMount[origUID] = append(byMount[origUID], itemID)
	}
	mountUIDs := make([]string, 0, len(byMount))
	for uid := range byMount {
		mountUIDs = append(mountUIDs, uid)
	}
	sort.Strings(mountUIDs)

	totalMoved := 0
	for _, origUID := range mountUIDs {
		ids := byMount[origUID]
		sort.Strings(ids)
		res, err := svc.MoveToMount(ctx, facade.MoveToMountRequest{
			ItemIDs:        ids,
			TargetMountUID: origUID,
		})
		if err != nil {
			return nil, "", fmt.Errorf("移回原文件夹（%s）失败: %w", origUID, err)
		}
		if res.Affected == 0 {
			return nil, "", fmt.Errorf("移回原文件夹（%s）未生效，条目可能已被移动或删除", origUID)
		}
		totalMoved += res.Affected
	}
	note := fmt.Sprintf("已将 %d 个条目移回原文件夹", totalMoved)
	return map[string]any{
		"restored":   true,
		"moved":      totalMoved,
		"origMounts": origMounts,
	}, note, nil
}

// executeApprovedSaveText 执行人工已批准的文本保存，严格复验三元组基线；命中 conflict: 时绝不静默覆盖。
func executeApprovedSaveText(ctx context.Context, args map[string]any, svc *facade.Service) (map[string]any, string, error) {
	req, err := parseSaveTextRequest(args)
	if err != nil {
		return nil, "", err
	}
	saved, err := svc.SaveTextFile(ctx, req)
	if err != nil {
		if isConflictError(err) {
			return map[string]any{
				"conflict": true,
				"error":    err.Error(),
			}, "", err
		}
		return map[string]any{
			"error": err.Error(),
		}, "", err
	}
	return map[string]any{
		"itemId":  saved.ItemID,
		"size":    saved.Size,
		"mtimeNs": saved.MtimeNs,
		"sha256":  saved.Sha256,
	}, "已按基线原子保存文本文件", nil
}

func isConflictError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.HasPrefix(msg, "conflict:") || strings.Contains(msg, "conflict:")
}

// resolveCanonicalItemIDs 尝试把传入的条目 ID/UID 规范化为条目 ID（查不到时保留原值）。
func resolveCanonicalItemIDs(ctx context.Context, svc *facade.Service, ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		canonical := raw
		if svc != nil {
			if detail, err := svc.GetItem(ctx, raw); err == nil && strings.TrimSpace(detail.ID) != "" {
				canonical = detail.ID
			}
		}
		if !seen[canonical] {
			seen[canonical] = true
			out = append(out, canonical)
		}
	}
	return out
}

// persistLocked 把全部审批单按固定顺序原子写入 mcp-approvals.json（调用方必须持有 in.mu）。
func (in *ApprovalInbox) persistLocked() error {
	tickets := make([]ApprovalTicket, 0, len(in.tickets))
	for _, t := range in.tickets {
		tickets = append(tickets, deepCopyTicket(t))
	}
	sort.Slice(tickets, func(i, j int) bool {
		if tickets[i].CreatedAt != tickets[j].CreatedAt {
			return tickets[i].CreatedAt > tickets[j].CreatedAt
		}
		return tickets[i].ID > tickets[j].ID
	})
	payload := approvalStoreFile{
		Version: approvalStoreVersion,
		Tickets: tickets,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化审批箱状态失败: %w", err)
	}
	data = append(data, '\n')
	return appconfig.WriteConfigFileAtomic(in.path, data)
}

// MARK: - 深拷贝与参数解析辅助

func deepCopyTicket(t ApprovalTicket) ApprovalTicket {
	cp := t
	cp.Args = deepCopyMap(t.Args)
	cp.Result = deepCopyMap(t.Result)
	return cp
}

func deepCopyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = deepCopyValue(v)
	}
	return dst
}

func deepCopyValue(v any) any {
	switch val := v.(type) {
	case nil, string, bool, int, int64, float64, json.Number:
		return val
	case map[string]any:
		return deepCopyMap(val)
	case map[string]string:
		dst := make(map[string]string, len(val))
		for k, s := range val {
			dst[k] = s
		}
		return dst
	case []string:
		dst := make([]string, len(val))
		copy(dst, val)
		return dst
	case []any:
		dst := make([]any, len(val))
		for i, item := range val {
			dst[i] = deepCopyValue(item)
		}
		return dst
	default:
		// 兜底：通过 JSON 往返隔绝任何未知复合类型的共享引用
		raw, err := json.Marshal(val)
		if err != nil {
			return val
		}
		var cloned any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&cloned); err != nil {
			return val
		}
		return cloned
	}
}

func getStringArg(args map[string]any, key string) (string, bool) {
	if args == nil {
		return "", false
	}
	raw, exists := args[key]
	if !exists || raw == nil {
		return "", false
	}
	s, ok := raw.(string)
	return s, ok
}

func getBoolArg(args map[string]any, key string) (bool, bool, error) {
	if args == nil {
		return false, false, nil
	}
	raw, exists := args[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("参数 %s 必须为布尔值", key)
	}
	return b, true, nil
}

func extractInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		if float64(int64(n)) != n {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}

func extractStringSlice(v any) ([]string, bool) {
	switch raw := v.(type) {
	case []string:
		out := make([]string, 0, len(raw))
		for _, s := range raw {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, true
	case []any:
		out := make([]string, 0, len(raw))
		for _, elem := range raw {
			s, ok := elem.(string)
			if !ok {
				return nil, false
			}
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, true
	default:
		return nil, false
	}
}

func extractStringMap(v any) (map[string]string, bool) {
	switch raw := v.(type) {
	case map[string]string:
		out := make(map[string]string, len(raw))
		for k, val := range raw {
			out[k] = val
		}
		return out, true
	case map[string]any:
		out := make(map[string]string, len(raw))
		for k, val := range raw {
			s, ok := val.(string)
			if !ok {
				return nil, false
			}
			out[k] = s
		}
		return out, true
	default:
		return nil, false
	}
}

func parseItemIDsArg(args map[string]any) ([]string, error) {
	if args == nil {
		return nil, errors.New("缺少条目 ID 列表参数 itemIds")
	}
	if raw, exists := args["itemIds"]; exists && raw != nil {
		ids, ok := extractStringSlice(raw)
		if !ok {
			return nil, errors.New("参数 itemIds 必须为字符串数组")
		}
		if len(ids) == 0 {
			return nil, errors.New("参数 itemIds 不能为空")
		}
		return dedupeStrings(ids), nil
	}
	if single, ok := getStringArg(args, "itemId"); ok && strings.TrimSpace(single) != "" {
		return []string{strings.TrimSpace(single)}, nil
	}
	return nil, errors.New("缺少条目 ID 列表参数 itemIds")
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func parseSaveTextRequest(args map[string]any) (facade.SaveTextRequest, error) {
	itemID, ok := getStringArg(args, "itemId")
	if !ok || strings.TrimSpace(itemID) == "" {
		return facade.SaveTextRequest{}, errors.New("缺少必填字符串参数 itemId")
	}
	rawContent, hasContent := args["content"]
	if !hasContent {
		return facade.SaveTextRequest{}, errors.New("缺少必填字符串参数 content")
	}
	content, ok := rawContent.(string)
	if !ok {
		return facade.SaveTextRequest{}, errors.New("参数 content 必须为字符串")
	}

	var (
		expectedSize    int64
		expectedMtimeNs string
		expectedSha256  string
	)
	if rawExp, exists := args["expected"]; exists && rawExp != nil {
		expMap, ok := rawExp.(map[string]any)
		if !ok {
			return facade.SaveTextRequest{}, errors.New("参数 expected 必须为包含 size/mtimeNs/sha256 的对象")
		}
		if rawSize, has := expMap["size"]; has && rawSize != nil {
			sz, ok := extractInt64(rawSize)
			if !ok || sz < 0 {
				return facade.SaveTextRequest{}, errors.New("参数 expected.size 必须为非负整数")
			}
			expectedSize = sz
		}
		if rawMtime, has := expMap["mtimeNs"]; has && rawMtime != nil {
			mtimeStr, ok := parseMtimeNsValue(rawMtime)
			if !ok {
				return facade.SaveTextRequest{}, errors.New("参数 expected.mtimeNs 必须为十进制纳秒字符串或整数")
			}
			expectedMtimeNs = mtimeStr
		}
		if rawSha, has := expMap["sha256"]; has && rawSha != nil {
			s, ok := rawSha.(string)
			if !ok {
				return facade.SaveTextRequest{}, errors.New("参数 expected.sha256 必须为字符串")
			}
			expectedSha256 = strings.TrimSpace(s)
		}
	} else {
		if rawSize, has := args["baseSize"]; has && rawSize != nil {
			sz, ok := extractInt64(rawSize)
			if !ok || sz < 0 {
				return facade.SaveTextRequest{}, errors.New("参数 baseSize 必须为非负整数")
			}
			expectedSize = sz
		}
		if rawMtime, has := args["baseMtimeNs"]; has && rawMtime != nil {
			mtimeStr, ok := parseMtimeNsValue(rawMtime)
			if !ok {
				return facade.SaveTextRequest{}, errors.New("参数 baseMtimeNs 必须为十进制纳秒字符串或整数")
			}
			expectedMtimeNs = mtimeStr
		}
		if rawSha, has := args["baseSha256"]; has && rawSha != nil {
			s, ok := rawSha.(string)
			if !ok {
				return facade.SaveTextRequest{}, errors.New("参数 baseSha256 必须为字符串")
			}
			expectedSha256 = strings.TrimSpace(s)
		}
	}

	if expectedSha256 == "" || expectedMtimeNs == "" {
		return facade.SaveTextRequest{}, errors.New("保存文本必须提供完整的乐观锁基线（expected.size / expected.mtimeNs / expected.sha256）")
	}
	if _, err := strconv.ParseInt(expectedMtimeNs, 10, 64); err != nil {
		return facade.SaveTextRequest{}, fmt.Errorf("基线时间戳 mtimeNs 格式无效: %w", err)
	}

	return facade.SaveTextRequest{
		ItemID:  strings.TrimSpace(itemID),
		Content: content,
		Expected: facade.TextBaselineDTO{
			Size:    expectedSize,
			MtimeNs: expectedMtimeNs,
			Sha256:  expectedSha256,
		},
	}, nil
}

func parseMtimeNsValue(v any) (string, bool) {
	switch val := v.(type) {
	case string:
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return "", false
		}
		if _, err := strconv.ParseInt(trimmed, 10, 64); err != nil {
			return "", false
		}
		return trimmed, true
	case json.Number:
		i, err := val.Int64()
		if err != nil {
			return "", false
		}
		return strconv.FormatInt(i, 10), true
	case int:
		return strconv.FormatInt(int64(val), 10), true
	case int64:
		return strconv.FormatInt(val, 10), true
	default:
		return "", false
	}
}
