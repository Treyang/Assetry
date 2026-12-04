package identity

import (
	"testing"
	"time"
)

func TestEncodeAndParseULIDCanonicalAndTimestamp(t *testing.T) {
	ts := int64(1469918176385) // ULID 经典参考毫秒时间: 01ARYZ6S41
	var payload [10]byte
	for i := range payload {
		payload[i] = byte(i * 17)
	}
	id := EncodeULID(ts, payload)
	if len(id) != ULIDLength {
		t.Fatalf("长度异常: %d (%q)", len(id), id)
	}
	if id[:10] != "01ARYZ6S41" {
		t.Fatalf("时间段编码不符: got %q want 01ARYZ6S41", id[:10])
	}
	if !IsCanonicalULID(id) {
		t.Fatalf("合法 ULID 应通过规范校验: %q", id)
	}
}

func TestNewULIDAndDeterministicULID(t *testing.T) {
	now := time.UnixMilli(1733356800123)
	a := NewULID(now)
	b := NewULID(now)
	if !IsCanonicalULID(a) || !IsCanonicalULID(b) {
		t.Fatalf("生成 ULID 格式非法: a=%q b=%q", a, b)
	}
	if a == b {
		t.Fatalf("同毫秒连续生成的随机 ULID 不应碰撞: %q", a)
	}
	if a[:10] != b[:10] {
		t.Fatalf("同毫秒生成的 ULID 时间前缀应一致: %q vs %q", a[:10], b[:10])
	}

	d1 := DeterministicULID("01ARYZ6S41TSV4RRFFQ69G5FAV", 1733356800123, "assetry-uid-v3|42|1733356800123")
	d2 := DeterministicULID("01ARYZ6S41TSV4RRFFQ69G5FAV", 1733356800123, "assetry-uid-v3|42|1733356800123")
	d3 := DeterministicULID("01ARYZ6S41TSV4RRFFQ69G5FAV", 1733356800123, "assetry-uid-v3|43|1733356800123")
	dOtherKey := DeterministicULID("01ARYZ6S41TSV4RRFFQ69G5FAW", 1733356800123, "assetry-uid-v3|42|1733356800123")

	if d1 != d2 {
		t.Fatalf("同密钥同消息确定性结果必须完全一致: %q vs %q", d1, d2)
	}
	if d1 == d3 || d1 == dOtherKey {
		t.Fatalf("不同消息或不同密钥必须产生不同 ULID: d1=%q d3=%q other=%q", d1, d3, dOtherKey)
	}
}

func TestParseULIDRejectsInvalidInputs(t *testing.T) {
	valid := "01ARYZ6S41TSV4RRFFQ69G5FAV"
	if norm, ok := ParseULID("01aryz6s41tsv4rrffq69g5fav"); !ok || norm != valid {
		t.Fatalf("小写合法 ULID 应归一为大写: ok=%v norm=%q", ok, norm)
	}
	bad := []string{
		"",
		"01ARYZ6S41",                 // 太短
		valid + "0",                  // 太长
		"81ARYZ6S41TSV4RRFFQ69G5FAV", // 首字符溢出 > 7
		"01ARYZ6S41TSV4RRFFQ69G5FAI", // 含非法字符 I
		"01ARYZ6S41TSV4RRFFQ69G5FAL", // 含非法字符 L
		"01ARYZ6S41TSV4RRFFQ69G5FAO", // 含非法字符 O
		"01ARYZ6S41TSV4RRFFQ69G5FAU", // 含非法字符 U
		"01ARYZ6S41TSV4RRFFQ69G5FA!", // 标点
	}
	for _, s := range bad {
		if _, ok := ParseULID(s); ok {
			t.Fatalf("非法 ULID 不应通过校验: %q", s)
		}
	}
}

func TestAssetURIFormatAndParse(t *testing.T) {
	lib := "01ARYZ6S41TSV4RRFFQ69G5FAV"
	item := "01BRYZ6S41TSV4RRFFQ69G5FAW"
	uri, err := AssetURI(lib, item)
	if err != nil {
		t.Fatalf("构造 URI 失败: %v", err)
	}
	want := "assetry://" + lib + "/" + item
	if uri != want {
		t.Fatalf("URI 格式不符: got %q want %q", uri, want)
	}

	gotLib, gotItem, err := ParseAssetURI("ASSETRY://01aryz6s41tsv4rrffq69g5fav/01bryz6s41tsv4rrffq69g5faw")
	if err != nil {
		t.Fatalf("小写 URI 解析失败: %v", err)
	}
	if gotLib != lib || gotItem != item {
		t.Fatalf("归一结果不对: got (%q,%q) want (%q,%q)", gotLib, gotItem, lib, item)
	}

	badURIs := []string{
		"http://" + lib + "/" + item,
		"assetry://" + lib,
		"assetry://" + lib + "/" + item + "/extra",
		"assetry://" + lib + "/" + item + "?foo=1",
		"assetry://" + lib + "/" + item + "#frag",
		"assetry://BAD/" + item,
		"assetry://" + lib + "/BAD",
	}
	for _, raw := range badURIs {
		if _, _, err := ParseAssetURI(raw); err == nil {
			t.Fatalf("非法 URI 应拒绝解析: %q", raw)
		}
	}
}
