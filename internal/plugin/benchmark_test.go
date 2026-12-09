package plugin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// BenchmarkPluginKVReadRPC 测量 kv.get 经完整 RPC 协议链（身份→启用→权限→参数→
// 令牌桶→执行→JSON 信封）的单次开销。目标 p95 ≤ 5ms（本机实测以 ns/op 汇报）。
func BenchmarkPluginKVReadRPC(b *testing.B) {
	hub := b.TempDir()
	mgr, err := NewManager(hub, "0.2.0", newFakeBackend())
	if err != nil {
		b.Fatal(err)
	}
	if err := mgr.Scan(); err != nil {
		b.Fatal(err)
	}
	h := NewHandler(mgr, handlerIdentity)
	id := BuiltinQuickNoteID
	// 预置一条 KV。
	code, env := postRPC(b, h, id, id, "kv.set", map[string]any{"key": "notes", "value": []any{1, 2, 3}})
	_ = code
	_ = env
	body := `{"method":"kv.get","params":{"key":"notes"}}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%90 == 0 {
			// 令牌桶突发 100，重填以测真实执行路径而非限流拒绝路径。
			h.limiter = newRateLimiter()
		}
		req := httptest.NewRequest(http.MethodPost, "assetry-plugin://"+id+"/__host/v1/rpc", strings.NewReader(body))
		req.Host = id
		req = req.WithContext(withCaller(req.Context(), id))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			b.Fatalf("iter %d code=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}
}
