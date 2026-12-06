package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"assetry/internal/facade"
)

// 本文件实现纯 Go MCP JSON-RPC 2.0 服务端（L0 只读 / L1 安全增量写 / L2 审批箱 + L0 插件工具代理）。
// 严格遵守：
//   - 全部读写均经 *facade.Service（不触碰 SQLite 或 mygo/ui）；
//   - 绝不暴露 API Key、扩展配对令牌或挂载目录外任意磁盘路径；
//   - ServeStdio 仅向输出流写规范换行分隔 JSON-RPC 2.0 报文，绝不混入任何调试日志。

// ServerOptions 是构造本地 MCP 服务端的全部依赖。
type ServerOptions struct {
	Facade        *facade.Service
	Approvals     *ApprovalInbox
	PluginTools   ExternalToolProvider // 可选：仅暴露 Level == "L0" 的插件只读工具
	ServerVersion string
}

// Server 是 assetry 的本地 MCP JSON-RPC 2.0 服务端。
type Server struct {
	facade        *facade.Service
	approvals     *ApprovalInbox
	pluginTools   ExternalToolProvider
	serverVersion string
	builtinTools  []MCPTool
	builtinSet    map[string]bool
}

// NewServer 构造并初始化本地 MCP 服务端。
func NewServer(opts ServerOptions) *Server {
	ver := strings.TrimSpace(opts.ServerVersion)
	if ver == "" {
		ver = DefaultServerVersion
	}
	tools := buildBuiltinTools()
	builtinSet := make(map[string]bool, len(tools))
	for _, t := range tools {
		builtinSet[t.Name] = true
	}
	return &Server{
		facade:        opts.Facade,
		approvals:     opts.Approvals,
		pluginTools:   opts.PluginTools,
		serverVersion: ver,
		builtinTools:  tools,
		builtinSet:    builtinSet,
	}
}

// HandleJSONRPC 处理单条 JSON-RPC 2.0 报文并返回序列化后的单行响应字节。
// 对无需回包的通知报文（如 notifications/initialized），返回 (nil, nil)。
func (s *Server) HandleJSONRPC(ctx context.Context, raw []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return marshalErrorResponse(json.RawMessage("null"), CodeParseError, "空的 JSON-RPC 请求报文", nil)
	}

	var req JSONRPCRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return marshalErrorResponse(json.RawMessage("null"), CodeParseError, "JSON 解析失败", err.Error())
	}

	hasID := len(bytes.TrimSpace(req.ID)) > 0
	if hasID && !isValidJSONRPCID(req.ID) {
		return marshalErrorResponse(json.RawMessage("null"), CodeInvalidRequest, "无效的 JSON-RPC id 字段", nil)
	}
	if req.JSONRPC != JSONRPCVersion || strings.TrimSpace(req.Method) == "" {
		id := json.RawMessage("null")
		if hasID {
			id = req.ID
		}
		return marshalErrorResponse(id, CodeInvalidRequest, "无效的 JSON-RPC 2.0 请求（缺少 jsonrpc=2.0 或 method）", nil)
	}

	// 通知报文（无 id）：静默受理且按规范绝不回包
	if !hasID {
		return nil, nil
	}

	switch req.Method {
	case "initialize":
		if err := validateOptionalObjectParams(req.Params); err != nil {
			return marshalErrorResponse(req.ID, CodeInvalidParams, "initialize 参数必须为 JSON 对象", err.Error())
		}
		return marshalSuccessResponse(req.ID, InitializeResult{
			ProtocolVersion: MCPProtocolVersion,
			Capabilities: ServerCapabilities{
				Tools: map[string]any{},
			},
			ServerInfo: ServerInfo{
				Name:    DefaultServerName,
				Version: s.serverVersion,
			},
		})

	case "notifications/initialized":
		// 正常为通知无 id；若客户端附带 id，返回空对象保持兼容
		return marshalSuccessResponse(req.ID, struct{}{})

	case "ping":
		return marshalSuccessResponse(req.ID, struct{}{})

	case "tools/list":
		if err := validateOptionalObjectParams(req.Params); err != nil {
			return marshalErrorResponse(req.ID, CodeInvalidParams, "tools/list 参数必须为 JSON 对象", err.Error())
		}
		return marshalSuccessResponse(req.ID, ListToolsResult{
			Tools: s.listAllTools(),
		})

	case "tools/call":
		return s.handleToolsCall(ctx, req.ID, req.Params)

	default:
		return marshalErrorResponse(req.ID, CodeMethodNotFound, fmt.Sprintf("不支持的方法: %s", req.Method), nil)
	}
}

// ServeStdio 以换行分隔的 JSON-RPC 2.0 报文持续服务标准输入输出流：
//   - 单行上限 4MB 防 OOM；
//   - 仅向 w 输出标准 JSON-RPC 响应行（绝不打印调试日志）；
//   - 支持 ctx 取消与 io.EOF 优雅退出。
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || w == nil {
		return errors.New("ServeStdio 缺少输入或输出流")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	type stdioLine struct {
		data    []byte
		tooLong bool
		err     error
	}

	lines := make(chan stdioLine)
	stop := make(chan struct{})
	defer close(stop)

	go func() {
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			data, tooLong, err := readLineLimited(br, maxStdioLineBytes)
			select {
			case lines <- stdioLine{data: data, tooLong: tooLong, err: err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item := <-lines:
			if item.tooLong {
				resp, err := marshalErrorResponse(json.RawMessage("null"), CodeInvalidRequest, "单行请求报文超过 4MB 上限", nil)
				if err != nil {
					return err
				}
				if err := writeJSONLine(w, resp); err != nil {
					return err
				}
				if item.err == io.EOF {
					return nil
				}
				if item.err != nil {
					return item.err
				}
				continue
			}

			trimmed := bytes.TrimSpace(item.data)
			if len(trimmed) > 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
				resp, err := s.HandleJSONRPC(ctx, trimmed)
				if err != nil {
					return err
				}
				if len(resp) > 0 {
					if err := writeJSONLine(w, resp); err != nil {
						return err
					}
				}
			}

			if item.err == io.EOF {
				return nil
			}
			if item.err != nil {
				return item.err
			}
		}
	}
}

// readLineLimited 从 bufio.Reader 读取一行并在超过 limit 字节时安全丢弃剩余行内容，防止单行 OOM。
func readLineLimited(br *bufio.Reader, limit int) ([]byte, bool, error) {
	var buf bytes.Buffer
	tooLong := false
	for {
		frag, err := br.ReadSlice('\n')
		if !tooLong {
			if buf.Len()+len(frag) > limit {
				tooLong = true
				buf.Reset()
			} else {
				buf.Write(frag)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return buf.Bytes(), tooLong, err
		}
		return buf.Bytes(), tooLong, nil
	}
}

func writeJSONLine(w io.Writer, payload []byte) error {
	line := make([]byte, len(payload)+1)
	copy(line, payload)
	line[len(payload)] = '\n'
	_, err := w.Write(line)
	return err
}

// MARK: - 工具列表与插件代理过滤

func (s *Server) listAllTools() []MCPTool {
	out := make([]MCPTool, 0, len(s.builtinTools))
	for _, t := range s.builtinTools {
		out = append(out, MCPTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: deepCopyMap(t.InputSchema),
		})
	}
	if s.pluginTools == nil {
		return out
	}

	seen := make(map[string]bool, len(s.builtinSet))
	for name := range s.builtinSet {
		seen[name] = true
	}
	for _, ext := range s.pluginTools.ListMCPTools() {
		name := strings.TrimSpace(ext.Name)
		// 严格过滤：仅允许 Level == "L0" 的非空、非内置冲突只读插件工具
		if name == "" || strings.TrimSpace(ext.Level) != ToolLevelL0 || seen[name] {
			continue
		}
		seen[name] = true
		schema := deepCopyMap(ext.InputSchema)
		if len(schema) == 0 {
			schema = map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			}
		}
		desc := strings.TrimSpace(ext.Description)
		if desc == "" {
			desc = "[L0 插件只读] 外部插件提供的只读查询工具"
		} else if !strings.Contains(desc, "L0") {
			desc = "[L0 插件只读] " + desc
		}
		out = append(out, MCPTool{
			Name:        name,
			Description: desc,
			InputSchema: schema,
		})
	}
	return out
}

// lookupAllowedExternalTool 检查外部工具是否在允许暴露的 L0 列表内，阻止直接调用伪装 L1/L2 工具。
func (s *Server) lookupAllowedExternalTool(name string) (ExternalToolSpec, bool) {
	if s.pluginTools == nil {
		return ExternalToolSpec{}, false
	}
	if s.builtinSet[name] {
		return ExternalToolSpec{}, false
	}
	for _, ext := range s.pluginTools.ListMCPTools() {
		if strings.TrimSpace(ext.Name) != name {
			continue
		}
		if strings.TrimSpace(ext.Level) != ToolLevelL0 {
			return ExternalToolSpec{}, false
		}
		return ext, true
	}
	return ExternalToolSpec{}, false
}

// MARK: - tools/call 分发

func (s *Server) handleToolsCall(ctx context.Context, id json.RawMessage, rawParams json.RawMessage) ([]byte, error) {
	if len(bytes.TrimSpace(rawParams)) == 0 {
		return marshalErrorResponse(id, CodeInvalidParams, "tools/call 缺少 params", nil)
	}
	var params callToolParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return marshalErrorResponse(id, CodeInvalidParams, "tools/call 参数格式无效", err.Error())
	}
	name := strings.TrimSpace(params.Name)
	if name == "" {
		return marshalErrorResponse(id, CodeInvalidParams, "tools/call 缺少工具名称 name", nil)
	}

	args := map[string]any{}
	trimmedArgs := bytes.TrimSpace(params.Arguments)
	if len(trimmedArgs) > 0 && !bytes.Equal(trimmedArgs, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmedArgs))
		dec.UseNumber()
		if err := dec.Decode(&args); err != nil {
			return marshalErrorResponse(id, CodeInvalidParams, "tools/call 的 arguments 必须为 JSON 对象", err.Error())
		}
		if args == nil {
			args = map[string]any{}
		}
	}

	// 内置工具分发
	if s.builtinSet[name] {
		res, rpcErr := s.callBuiltinTool(ctx, name, args)
		if rpcErr != nil {
			return marshalErrorResponse(id, rpcErr.Code, rpcErr.Message, rpcErr.Data)
		}
		return marshalSuccessResponse(id, res)
	}

	// 外部插件 L0 工具代理分发
	if _, allowed := s.lookupAllowedExternalTool(name); allowed {
		out, err := s.pluginTools.CallMCPTool(ctx, name, deepCopyMap(args))
		if err != nil {
			return marshalSuccessResponse(id, toolErrorResult(err.Error()))
		}
		return marshalSuccessResponse(id, toolJSONResult(out))
	}

	return marshalErrorResponse(id, CodeInvalidParams, fmt.Sprintf("未知或无权调用的工具: %s", name), nil)
}

func (s *Server) callBuiltinTool(ctx context.Context, name string, args map[string]any) (CallToolResult, *JSONRPCError) {
	switch name {
	// ---- L0 只读 ----
	case "assetry_search":
		return s.toolSearch(ctx, args)
	case "assetry_get_item":
		return s.toolGetItem(ctx, args)
	case "assetry_list_mounts":
		return s.toolListMounts(ctx)
	case "assetry_read_text":
		return s.toolReadText(ctx, args)
	case "assetry_list_approvals":
		return s.toolListApprovals(args)

	// ---- L1 安全增量写 ----
	case "assetry_create_note":
		return s.toolCreateNote(ctx, args)
	case "assetry_add_tag":
		return s.toolAddTag(ctx, args)
	case "assetry_set_tier":
		return s.toolSetTier(ctx, args)
	case "assetry_update_note":
		return s.toolUpdateNote(ctx, args)

	// ---- L2 敏感变更（一律入审批箱，绝不直写） ----
	case ToolDeleteItems:
		return s.toolEnqueueDeleteItems(ctx, args)
	case ToolMoveItems:
		return s.toolEnqueueMoveItems(ctx, args)
	case ToolSaveText:
		return s.toolEnqueueSaveText(ctx, args)

	default:
		return CallToolResult{}, &JSONRPCError{
			Code:    CodeInvalidParams,
			Message: fmt.Sprintf("未知工具: %s", name),
		}
	}
}

// MARK: - L0 只读工具实现

func (s *Server) toolSearch(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	req := facade.SearchRequest{}
	if v, ok := getStringArg(args, "query"); ok {
		req.Query = v
	}
	if v, ok := getStringArg(args, "scope"); ok {
		req.Scope = v
	}
	if v, ok := getStringArg(args, "mountUid"); ok {
		req.MountUID = v
	}
	if v, ok := getStringArg(args, "relPath"); ok {
		req.RelPath = v
	}
	if v, ok := getStringArg(args, "platform"); ok {
		req.Platform = v
	}
	if v, ok := getStringArg(args, "kindGroup"); ok {
		req.KindGroup = v
	}
	if rawExts, exists := args["exts"]; exists && rawExts != nil {
		exts, ok := extractStringSlice(rawExts)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 exts 必须为字符串数组")
		}
		req.Exts = exts
	}
	if rawTags, exists := args["tags"]; exists && rawTags != nil {
		tags, ok := extractStringSlice(rawTags)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 tags 必须为字符串数组")
		}
		req.Tags = tags
	}
	if pinned, _, err := getBoolArg(args, "scopePinned"); err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	} else {
		req.ScopePinned = pinned
	}
	if rawLimit, exists := args["limit"]; exists && rawLimit != nil {
		limit, ok := extractInt64(rawLimit)
		if !ok || limit < 0 {
			return CallToolResult{}, invalidParamsErr("参数 limit 必须为非负整数")
		}
		req.Limit = int(limit)
	}

	res, err := s.facade.Search(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(res), nil
}

func (s *Server) toolGetItem(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	itemID, ok := getStringArg(args, "itemId")
	if !ok || strings.TrimSpace(itemID) == "" {
		return CallToolResult{}, invalidParamsErr("缺少必填参数 itemId")
	}
	detail, err := s.facade.GetItem(ctx, strings.TrimSpace(itemID))
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(detail), nil
}

func (s *Server) toolListMounts(ctx context.Context) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	boot, err := s.facade.GetBootstrap(ctx)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	// 安全边界：只返回挂载点与公开计数，不暴露内部 HubDataDir 或系统内置挂载的宿主磁盘路径
	mounts := make([]facade.MountDTO, len(boot.Mounts))
	for i, m := range boot.Mounts {
		if m.IsSystem {
			m.RootPath = ""
		}
		mounts[i] = m
	}
	return toolJSONResult(map[string]any{
		"mounts":     mounts,
		"counts":     boot.Counts,
		"isReadOnly": boot.IsReadOnly,
	}), nil
}

func (s *Server) toolReadText(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	itemID, ok := getStringArg(args, "itemId")
	if !ok || strings.TrimSpace(itemID) == "" {
		return CallToolResult{}, invalidParamsErr("缺少必填参数 itemId")
	}
	canonicalID := strings.TrimSpace(itemID)
	if detail, err := s.facade.GetItem(ctx, canonicalID); err == nil && strings.TrimSpace(detail.ID) != "" {
		canonicalID = detail.ID
	}
	snap, err := s.facade.ReadTextFile(ctx, canonicalID)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(snap), nil
}

func (s *Server) toolListApprovals(args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.approvals == nil {
		return toolErrorResult("审批箱未初始化"), nil
	}
	statusFilter := ""
	if raw, exists := args["status"]; exists && raw != nil {
		v, ok := raw.(string)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 status 必须为字符串")
		}
		statusFilter = strings.TrimSpace(v)
		if statusFilter != "" && !isValidApprovalStatus(ApprovalStatus(statusFilter)) {
			return CallToolResult{}, invalidParamsErr(fmt.Sprintf("无效的审批状态过滤值: %q", statusFilter))
		}
	}
	all := s.approvals.List()
	filtered := make([]ApprovalTicket, 0, len(all))
	for _, t := range all {
		if statusFilter == "" || string(t.Status) == statusFilter {
			filtered = append(filtered, t)
		}
	}
	return toolJSONResult(map[string]any{
		"tickets": filtered,
		"total":   len(filtered),
	}), nil
}

// MARK: - L1 安全增量写工具实现

func (s *Server) toolCreateNote(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	req := facade.CreateNoteRequest{}
	if v, ok := getStringArg(args, "mountUid"); ok {
		req.MountUID = strings.TrimSpace(v)
	}
	if v, ok := getStringArg(args, "title"); ok {
		req.Title = v
	}
	if v, ok := getStringArg(args, "body"); ok {
		req.Body = v
	}
	if rawTags, exists := args["tags"]; exists && rawTags != nil {
		tags, ok := extractStringSlice(rawTags)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 tags 必须为字符串数组")
		}
		req.Tags = tags
	}
	if journalToday, _, err := getBoolArg(args, "journalToday"); err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	} else {
		req.JournalToday = journalToday
	}
	if !req.JournalToday && strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Body) == "" {
		return CallToolResult{}, invalidParamsErr("新建笔记至少需要提供 title、body 或 journalToday=true")
	}

	detail, err := s.facade.CreateNote(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(detail), nil
}

func (s *Server) toolAddTag(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	}
	tag, ok := getStringArg(args, "tag")
	if !ok || strings.TrimSpace(tag) == "" {
		return CallToolResult{}, invalidParamsErr("缺少必填参数 tag")
	}
	resolvedIDs := resolveCanonicalItemIDs(ctx, s.facade, itemIDs)
	res, err := s.facade.AddTag(ctx, facade.BatchTagRequest{
		ItemIDs: resolvedIDs,
		Tag:     strings.TrimSpace(tag),
	})
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(res), nil
}

func (s *Server) toolSetTier(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	}
	tier, ok := getStringArg(args, "tier")
	if !ok || (strings.TrimSpace(tier) != "asset" && strings.TrimSpace(tier) != "source") {
		return CallToolResult{}, invalidParamsErr("参数 tier 必须为 \"asset\" 或 \"source\"")
	}
	resolvedIDs := resolveCanonicalItemIDs(ctx, s.facade, itemIDs)
	res, err := s.facade.SetTier(ctx, facade.SetTierRequest{
		ItemIDs: resolvedIDs,
		Tier:    strings.TrimSpace(tier),
	})
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(res), nil
}

func (s *Server) toolUpdateNote(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.facade == nil {
		return toolErrorResult("能力门面未初始化"), nil
	}
	itemID, ok := getStringArg(args, "itemId")
	if !ok || strings.TrimSpace(itemID) == "" {
		return CallToolResult{}, invalidParamsErr("缺少必填参数 itemId")
	}

	canonicalID := strings.TrimSpace(itemID)
	if detail, err := s.facade.GetItem(ctx, canonicalID); err == nil && strings.TrimSpace(detail.ID) != "" {
		canonicalID = detail.ID
	}
	req := facade.UpdateItemMetaRequest{ItemID: canonicalID}
	if rawTitle, exists := args["title"]; exists && rawTitle != nil {
		v, ok := rawTitle.(string)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 title 必须为字符串")
		}
		req.Title = &v
	}
	if rawNote, exists := args["note"]; exists && rawNote != nil {
		v, ok := rawNote.(string)
		if !ok {
			return CallToolResult{}, invalidParamsErr("参数 note 必须为字符串")
		}
		req.Note = &v
	}
	if req.Title == nil && req.Note == nil {
		return CallToolResult{}, invalidParamsErr("至少需要提供 title 或 note 之一")
	}

	detail, err := s.facade.UpdateItemMeta(ctx, req)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return toolJSONResult(detail), nil
}

// MARK: - L2 敏感变更（仅入审批箱，绝不直写）

func (s *Server) toolEnqueueDeleteItems(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.approvals == nil {
		return toolErrorResult("审批箱未初始化，拒绝执行删除请求"), nil
	}
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	}
	reason, _ := getStringArg(args, "reason")
	reason = strings.TrimSpace(reason)

	canonicalIDs, titles := s.describeItems(ctx, itemIDs)
	summary := fmt.Sprintf("删除 %d 个条目：%s（批准后移入系统废纸篓，可撤回）", len(canonicalIDs), formatTitleList(titles))
	if reason != "" {
		summary += "；原因：" + reason
	}

	normalizedArgs := map[string]any{
		"itemIds": canonicalIDs,
	}
	if reason != "" {
		normalizedArgs["reason"] = reason
	}

	ticket, err := s.approvals.Enqueue(ToolDeleteItems, summary, normalizedArgs)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return pendingApprovalResult(ticket), nil
}

func (s *Server) toolEnqueueMoveItems(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.approvals == nil {
		return toolErrorResult("审批箱未初始化，拒绝执行移动请求"), nil
	}
	itemIDs, err := parseItemIDsArg(args)
	if err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	}
	targetMountUID, ok := getStringArg(args, "targetMountUid")
	if !ok || strings.TrimSpace(targetMountUID) == "" {
		return CallToolResult{}, invalidParamsErr("缺少必填参数 targetMountUid")
	}
	targetMountUID = strings.TrimSpace(targetMountUID)
	reason, _ := getStringArg(args, "reason")
	reason = strings.TrimSpace(reason)

	canonicalIDs, titles := s.describeItems(ctx, itemIDs)
	mountLabel := s.describeMount(ctx, targetMountUID)
	summary := fmt.Sprintf("移动 %d 个条目（%s）到文件夹「%s」", len(canonicalIDs), formatTitleList(titles), mountLabel)
	if reason != "" {
		summary += "；原因：" + reason
	}

	normalizedArgs := map[string]any{
		"itemIds":        canonicalIDs,
		"targetMountUid": targetMountUID,
	}
	if reason != "" {
		normalizedArgs["reason"] = reason
	}

	ticket, err := s.approvals.Enqueue(ToolMoveItems, summary, normalizedArgs)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return pendingApprovalResult(ticket), nil
}

func (s *Server) toolEnqueueSaveText(ctx context.Context, args map[string]any) (CallToolResult, *JSONRPCError) {
	if s.approvals == nil {
		return toolErrorResult("审批箱未初始化，拒绝执行文本保存请求"), nil
	}
	req, err := parseSaveTextRequest(args)
	if err != nil {
		return CallToolResult{}, invalidParamsErr(err.Error())
	}
	reason, _ := getStringArg(args, "reason")
	reason = strings.TrimSpace(reason)

	canonicalID := req.ItemID
	title := req.ItemID
	if s.facade != nil {
		if detail, err := s.facade.GetItem(ctx, req.ItemID); err == nil {
			if strings.TrimSpace(detail.ID) != "" {
				canonicalID = detail.ID
			}
			if strings.TrimSpace(detail.Title) != "" {
				title = detail.Title
			}
		}
	}
	summary := fmt.Sprintf("覆盖保存文本文件「%s」（新正文 %d 字节，写盘前复验三元组基线）", title, len(req.Content))
	if reason != "" {
		summary += "；原因：" + reason
	}

	normalizedArgs := map[string]any{
		"itemId":  canonicalID,
		"content": req.Content,
		"expected": map[string]any{
			"size":    req.Expected.Size,
			"mtimeNs": req.Expected.MtimeNs,
			"sha256":  req.Expected.Sha256,
		},
	}
	if reason != "" {
		normalizedArgs["reason"] = reason
	}

	ticket, err := s.approvals.Enqueue(ToolSaveText, summary, normalizedArgs)
	if err != nil {
		return toolErrorResult(err.Error()), nil
	}
	return pendingApprovalResult(ticket), nil
}

func (s *Server) describeItems(ctx context.Context, ids []string) ([]string, []string) {
	canonicalIDs := make([]string, 0, len(ids))
	titles := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		canonical := raw
		label := raw
		if s.facade != nil {
			if detail, err := s.facade.GetItem(ctx, raw); err == nil {
				if strings.TrimSpace(detail.ID) != "" {
					canonical = detail.ID
				}
				if strings.TrimSpace(detail.Title) != "" {
					label = detail.Title
				}
			}
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		canonicalIDs = append(canonicalIDs, canonical)
		titles = append(titles, label)
	}
	return canonicalIDs, titles
}

func (s *Server) describeMount(ctx context.Context, mountUID string) string {
	if s.facade != nil {
		if boot, err := s.facade.GetBootstrap(ctx); err == nil {
			for _, m := range boot.Mounts {
				if strings.EqualFold(m.UID, mountUID) && strings.TrimSpace(m.Name) != "" {
					return m.Name
				}
			}
		}
	}
	return mountUID
}

func formatTitleList(titles []string) string {
	if len(titles) == 0 {
		return "（无）"
	}
	const maxShown = 3
	shown := titles
	suffix := ""
	if len(titles) > maxShown {
		shown = titles[:maxShown]
		suffix = fmt.Sprintf(" 等 %d 项", len(titles))
	}
	quoted := make([]string, len(shown))
	for i, t := range shown {
		quoted[i] = "「" + t + "」"
	}
	return strings.Join(quoted, "、") + suffix
}

func pendingApprovalResult(ticket ApprovalTicket) CallToolResult {
	return toolJSONResult(map[string]any{
		"status":     "pending_approval",
		"approvalId": ticket.ID,
		"tool":       ticket.Tool,
		"level":      ticket.Level,
		"summary":    ticket.Summary,
		"message":    "该操作属于 L2 敏感变更，已加入人工审批箱，需用户在桌面端批准后才会执行",
	})
}

// MARK: - 协议响应封装与校验

func isValidJSONRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	switch trimmed[0] {
	case '"':
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		return json.Unmarshal(trimmed, &n) == nil
	default:
		return false
	}
}

func validateOptionalObjectParams(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]any
	return json.Unmarshal(trimmed, &obj)
}

func marshalSuccessResponse(id json.RawMessage, result any) ([]byte, error) {
	return json.Marshal(jsonrpcSuccessResponse{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  result,
	})
}

func marshalErrorResponse(id json.RawMessage, code int, message string, data any) ([]byte, error) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	return json.Marshal(jsonrpcErrorResponse{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error: &JSONRPCError{
			Code:    code,
			Message: message,
			Data:    data,
		},
	})
}

func invalidParamsErr(msg string) *JSONRPCError {
	return &JSONRPCError{
		Code:    CodeInvalidParams,
		Message: msg,
	}
}

func toolJSONResult(v any) CallToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return toolErrorResult(fmt.Sprintf("序列化结果失败: %v", err))
	}
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: string(raw)}},
		IsError: false,
	}
}

func toolErrorResult(msg string) CallToolResult {
	raw, _ := json.Marshal(map[string]any{
		"error": msg,
	})
	return CallToolResult{
		Content: []ToolContent{{Type: "text", Text: string(raw)}},
		IsError: true,
	}
}

// MARK: - 内置工具 Schema 注册表

func buildBuiltinTools() []MCPTool {
	return []MCPTool{
		// ---- L0 只读工具 ----
		{
			Name:        "assetry_search",
			Description: "[L0 只读] 在 assetry 本地资产库中按关键词、文件夹、标签、扩展名与大类检索条目",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":       map[string]any{"type": "string", "description": "全文检索关键词"},
					"scope":       map[string]any{"type": "string", "enum": []string{"all", "assets", "collections", "untagged", "mount"}, "description": "检索范围，默认 all"},
					"mountUid":    map[string]any{"type": "string", "description": "挂载点 UID（scope=mount 时生效）"},
					"relPath":     map[string]any{"type": "string", "description": "挂载目录内相对路径前缀"},
					"platform":    map[string]any{"type": "string", "description": "收藏夹来源平台过滤"},
					"kindGroup":   map[string]any{"type": "string", "description": "大类型分组（image/doc/video/audio/code/other）"},
					"exts":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "扩展名过滤列表"},
					"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "标签过滤列表"},
					"scopePinned": map[string]any{"type": "boolean", "description": "有搜索词时是否强制锁定在当前 scope"},
					"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "description": "最多返回组卡条数"},
				},
			},
		},
		{
			Name:        "assetry_get_item",
			Description: "[L0 只读] 按条目 ID 或稳定 UID 获取完整详情（含标签、备注、OCR、Prompt 元数据与来源链接）",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemId"},
				"properties": map[string]any{
					"itemId": map[string]any{"type": "string", "description": "条目 ID 或稳定 UID"},
				},
			},
		},
		{
			Name:        "assetry_list_mounts",
			Description: "[L0 只读] 列出当前已挂载的本地文件夹、读写权限、状态及条目计数",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "assetry_read_text",
			Description: "[L0 只读] 读取已索引文本条目的正文与乐观锁三元组基线（size/mtimeNs/sha256）",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemId"},
				"properties": map[string]any{
					"itemId": map[string]any{"type": "string", "description": "文本条目 ID"},
				},
			},
		},
		{
			Name:        "assetry_list_approvals",
			Description: "[L0 只读] 查看 L2 人工审批箱中的全部或指定状态的审批单",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string", "enum": []string{"pending", "approved", "rejected", "reverted"}, "description": "可选状态过滤"},
				},
			},
		},

		// ---- L1 安全增量写工具 ----
		{
			Name:        "assetry_create_note",
			Description: "[L1 安全写] 新建收藏夹独立笔记或在指定可写文件夹创建 Markdown/今日日记",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mountUid":     map[string]any{"type": "string", "description": "目标可写文件夹 UID；留空则新建收藏夹独立笔记"},
					"title":        map[string]any{"type": "string", "description": "笔记标题"},
					"body":         map[string]any{"type": "string", "description": "笔记正文（Markdown）"},
					"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "初始标签列表"},
					"journalToday": map[string]any{"type": "boolean", "description": "为 true 且指定 mountUid 时打开或创建今日日记"},
				},
			},
		},
		{
			Name:        "assetry_add_tag",
			Description: "[L1 安全写] 为一个或多个条目（整组同步）追加标签",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemIds", "tag"},
				"properties": map[string]any{
					"itemIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "条目 ID 或 UID 列表"},
					"tag":     map[string]any{"type": "string", "description": "要追加的标签名"},
				},
			},
		},
		{
			Name:        "assetry_set_tier",
			Description: "[L1 安全写] 批量切换条目的资产阶段（asset 精选资产 / source 原始资料）并锁定",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemIds", "tier"},
				"properties": map[string]any{
					"itemIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "条目 ID 或 UID 列表"},
					"tier":    map[string]any{"type": "string", "enum": []string{"asset", "source"}, "description": "目标阶段：asset 或 source"},
				},
			},
		},
		{
			Name:        "assetry_update_note",
			Description: "[L1 安全写] 更新条目的标题或备注元数据（整组同步，不覆盖磁盘正文文件）",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemId"},
				"properties": map[string]any{
					"itemId": map[string]any{"type": "string", "description": "条目 ID 或 UID"},
					"title":  map[string]any{"type": "string", "description": "新的条目展示标题"},
					"note":   map[string]any{"type": "string", "description": "新的条目备注说明"},
				},
			},
		},

		// ---- L2 敏感变更工具（一律入人工审批箱，绝不直写） ----
		{
			Name:        ToolDeleteItems,
			Description: "[L2 需人工审批] 提交删除条目申请进入人工审批箱；绝不直接删文件，需用户在桌面端批准后移入废纸篓",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemIds"},
				"properties": map[string]any{
					"itemIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "待删除条目 ID 或 UID 列表"},
					"reason":  map[string]any{"type": "string", "description": "删除原因（展示在人工审批箱摘要中）"},
				},
			},
		},
		{
			Name:        ToolMoveItems,
			Description: "[L2 需人工审批] 提交跨文件夹移动条目申请进入人工审批箱；绝不直接移动磁盘文件，需用户批准后执行",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemIds", "targetMountUid"},
				"properties": map[string]any{
					"itemIds":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "待移动条目 ID 或 UID 列表"},
					"targetMountUid": map[string]any{"type": "string", "description": "目标可写挂载文件夹 UID"},
					"reason":         map[string]any{"type": "string", "description": "移动原因（展示在人工审批箱摘要中）"},
				},
			},
		},
		{
			Name:        ToolSaveText,
			Description: "[L2 需人工审批] 提交文本文件覆盖保存申请进入人工审批箱；需携带 assetry_read_text 返回的基线，绝不直接写盘",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"itemId", "content", "expected"},
				"properties": map[string]any{
					"itemId":  map[string]any{"type": "string", "description": "目标文本条目 ID"},
					"content": map[string]any{"type": "string", "description": "待保存的完整新正文"},
					"expected": map[string]any{
						"type":     "object",
						"required": []string{"size", "mtimeNs", "sha256"},
						"properties": map[string]any{
							"size":    map[string]any{"type": "integer", "minimum": 0, "description": "读取时的文件字节数"},
							"mtimeNs": map[string]any{"type": "string", "description": "读取时的十进制纳秒修改时间串"},
							"sha256":  map[string]any{"type": "string", "description": "读取时的内容 SHA-256 哈希"},
						},
					},
					"reason": map[string]any{"type": "string", "description": "修改原因（展示在人工审批箱摘要中）"},
				},
			},
		},
	}
}
