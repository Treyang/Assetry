package ocrhelper

import "context"

const (
	OCROpOCR, OCROpThumb, OCROpPing, OCROpEmbed                        = "ocr", "thumb", "ping", "embed"
	EmbedModeText, EmbedModeImage                                      = "text", "image"
	OCRCodeUnsupported, OCRCodeDecodeFailed, OCRCodeTimeout, OCRCodeIO = "unsupported", "decode_failed", "timeout", "io"
)

type OCRRequest struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	Out  string `json:"out,omitempty"`
	ID   uint64 `json:"id,omitempty"`
	Mode string `json:"mode,omitempty"`
	Text string `json:"text,omitempty"`
}
type highPriorityCtxKey struct{}
type OCRClient interface {
	Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error)
}

func pick[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}
func WithHighPriority(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, highPriorityCtxKey{}, true)
}
func IsHighPriority(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(highPriorityCtxKey{}).(bool)
	return v
}
