package mcp

import (
	"context"
	"encoding/json"
)

// 本文件定义纯 Go 标准库实现的 MCP JSON-RPC 2.0 协议类型、错误码与插件工具代理抽象。

const (
	// JSONRPCVersion 固定为 JSON-RPC 2.0。
	JSONRPCVersion = "2.0"
	// MCPProtocolVersion 对应 MCP 稳定协议版本。
	MCPProtocolVersion = "2024-11-05"
	// DefaultServerName 是默认暴露给 MCP 客户端的服务端名称。
	DefaultServerName = "assetry"
	// DefaultServerVersion 是未显式指定版本号时的默认服务版本。
	DefaultServerVersion = "0.3.0"

	// JSON-RPC 2.0 标准错误码。
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	// 权限分级常量：L0 只读、L1 安全增量写、L2 敏感变更（必须经人工审批箱）。
	ToolLevelL0 = "L0"
	ToolLevelL1 = "L1"
	ToolLevelL2 = "L2"

	// maxStdioLineBytes 限制 stdio 单行报文上限为 4MB，防止恶意或异常长行触发 OOM。
	maxStdioLineBytes = 4 << 20
)

// ExternalToolSpec 描述外部插件向 MCP 声明的工具元信息。
// 安全铁律：服务端仅聚合 Level == "L0" 的只读工具，拦截任何 L1/L2 伪装工具。
type ExternalToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Level       string         `json:"level"` // 仅允许 "L0" 只读工具自动暴露给 MCP
	InputSchema map[string]any `json:"inputSchema,omitempty"`
}

// ExternalToolProvider 解耦插件宿主（如 M3 internal/plugin.Host）与 MCP 服务端。
type ExternalToolProvider interface {
	ListMCPTools() []ExternalToolSpec
	CallMCPTool(ctx context.Context, name string, args map[string]any) (any, error)
}

// JSONRPCRequest 是客户端发来的 JSON-RPC 2.0 请求或通知报文。
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// JSONRPCError 是 JSON-RPC 2.0 标准错误体。
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// JSONRPCResponse 是 JSON-RPC 2.0 响应报文（用于外部解码与测试断言）。
type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

// jsonrpcSuccessResponse 保证成功响应始终携带 result 字段（即使为空对象 {}），且不含 error 字段。
type jsonrpcSuccessResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

// jsonrpcErrorResponse 保证错误响应始终携带 error 字段，且不含 result 字段。
type jsonrpcErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *JSONRPCError   `json:"error"`
}

// InitializeResult 是 MCP initialize 方法的响应体。
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
}

// ServerCapabilities 声明本 MCP 服务端支持的能力集合。
type ServerCapabilities struct {
	Tools map[string]any `json:"tools"`
}

// ServerInfo 描述服务端名称与版本。
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// MCPTool 是 tools/list 返回的单个工具定义。
type MCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ListToolsResult 是 MCP tools/list 的响应体。
type ListToolsResult struct {
	Tools []MCPTool `json:"tools"`
}

// ToolContent 是 MCP CallToolResult 内的单段输出内容。
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult 是 MCP tools/call 的标准结果体。
type CallToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// callToolParams 是 MCP tools/call 的入参结构。
type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}
