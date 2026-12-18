package ocrhelper

import "context"

// OCRHelper 请求/响应协议（与 ocr-helper Swift 侧 OCRProtocol.swift 字段一一对应）。
// JSON key 锁定后不得改动：请求经 stdin 传入，stdout 输出一行 JSON。
const (
	OCROpOCR   = "ocr"
	OCROpThumb = "thumb" // S5 缩略图预留；S4 收到时返回 unsupported
	OCROpPing  = "ping"  // 常驻模式探活，响应 text=pong
	OCROpEmbed = "embed" // 018 M5 语义嵌入：mode=text 走文本向量、mode=image 走图片特征向量
)

// Embed 子模式（与 Swift OCRProtocol.embedModeText/Image 一一对应）。
const (
	EmbedModeText  = "text"
	EmbedModeImage = "image"
)

// OCR 失败错误码（与 Swift OCRResponse.code 对齐）。
const (
	OCRCodeUnsupported  = "unsupported"
	OCRCodeDecodeFailed = "decode_failed"
	OCRCodeTimeout      = "timeout"
	OCRCodeIO           = "io"
)

// OCRRequest 是发给 Swift Helper 的单个请求。
type OCRRequest struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	Out  string `json:"out,omitempty"`  // thumb 输出路径，ocr 不用
	ID   uint64 `json:"id,omitempty"`   // 常驻模式关联 ID；单次模式为 0 省略
	Mode string `json:"mode,omitempty"` // embed 子模式 text/image；其余操作省略
	Text string `json:"text,omitempty"` // embed(mode=text) 待嵌入文本；其余操作省略
}

type highPriorityCtxKey struct{}

// WithHighPriority 标记该次 Swift Helper 调用为交互高优（如实时混合搜索、可见视口缩略图），
// 在常驻进程池槽位争抢时优先于后台批处理任务获取空闲槽位。
func WithHighPriority(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, highPriorityCtxKey{}, true)
}

// IsHighPriority 返回上下文是否带有交互高优标记。
func IsHighPriority(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(highPriorityCtxKey{}).(bool)
	return v
}

// OCRClient 抽象「对一张图执行一次 Helper 调用」，便于单测注入替身。
type OCRClient interface {
	Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error)
}
