package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
)

const ULIDLength, crockfordAlphabet = 26, "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ErrInvalidULID, ErrInvalidAssetURI = errors.New("无效的 ULID 标识"), errors.New("无效的资产 URI")
	crockfordDecode                    = func() [256]int8 {
		var t [256]int8
		for i := range t {
			t[i] = -1
		}
		for i := range len(crockfordAlphabet) {
			c := crockfordAlphabet[i]
			t[c] = int8(i)
			if c >= 'A' && c <= 'Z' {
				t[c+'a'-'A'] = int8(i)
			}
		}
		return t
	}()
)

func EncodeULID(createdAtMs int64, payload [10]byte) string {
	var t uint64
	if createdAtMs > 0 {
		t = uint64(createdAtMs) & 0xFFFFFFFFFFFF
	}
	var out [ULIDLength]byte
	for i := range 10 {
		out[i] = crockfordAlphabet[(t>>(45-5*i))&0x1F]
	}
	for k := range 2 {
		d, s := out[10+8*k:], payload[5*k:]
		d[0], d[1], d[2], d[3] = crockfordAlphabet[(s[0]&0xF8)>>3], crockfordAlphabet[((s[0]&0x07)<<2)|((s[1]&0xC0)>>6)], crockfordAlphabet[(s[1]&0x3E)>>1], crockfordAlphabet[((s[1]&0x01)<<4)|((s[2]&0xF0)>>4)]
		d[4], d[5], d[6], d[7] = crockfordAlphabet[((s[2]&0x0F)<<1)|((s[3]&0x80)>>7)], crockfordAlphabet[(s[3]&0x7C)>>2], crockfordAlphabet[((s[3]&0x03)<<3)|((s[4]&0xE0)>>5)], crockfordAlphabet[s[4]&0x1F]
	}
	return string(out[:])
}
func NewULID(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	var payload [10]byte
	if _, err := rand.Read(payload[:]); err != nil {
		panic(fmt.Errorf("读取系统随机源失败: %w", err))
	}
	return EncodeULID(now.UnixMilli(), payload)
}
func DeterministicULID(seedKey string, createdAtMs int64, msg string) string {
	mac := hmac.New(sha256.New, []byte(seedKey))
	mac.Write([]byte(msg))
	var payload [10]byte
	copy(payload[:], mac.Sum(nil)[:10])
	return EncodeULID(createdAtMs, payload)
}
func ParseULID(raw string) (string, bool) {
	if len(raw) != ULIDLength {
		return "", false
	}
	canonical := true
	for i := range ULIDLength {
		c := raw[i]
		v := crockfordDecode[c]
		if v < 0 || (i == 0 && v > 7) {
			return "", false
		}
		canonical = canonical && c == crockfordAlphabet[v]
	}
	if canonical {
		return raw, true
	}
	var out [ULIDLength]byte
	for i := range ULIDLength {
		out[i] = crockfordAlphabet[crockfordDecode[raw[i]]]
	}
	return string(out[:]), true
}
func IsCanonicalULID(s string) bool {
	if len(s) != ULIDLength {
		return false
	}
	for i := range ULIDLength {
		if c, v := s[i], crockfordDecode[s[i]]; v < 0 || (i == 0 && v > 7) || c != crockfordAlphabet[v] {
			return false
		}
	}
	return true
}
func AssetURI(libraryUID, itemUID string) (string, error) {
	normLib, ok := ParseULID(libraryUID)
	if !ok {
		return "", fmt.Errorf("%w: library_uid %q", ErrInvalidULID, libraryUID)
	}
	normItem, ok := ParseULID(itemUID)
	if !ok {
		return "", fmt.Errorf("%w: item_uid %q", ErrInvalidULID, itemUID)
	}
	return Scheme + "://" + normLib + "/" + normItem, nil
}
func ParseAssetURI(raw string) (string, string, error) {
	prefix := Scheme + "://"
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return "", "", fmt.Errorf("%w: 协议头必须为 %s", ErrInvalidAssetURI, prefix)
	}
	rest := raw[len(prefix):]
	if strings.ContainsAny(rest, "?#") {
		return "", "", fmt.Errorf("%w: 不允许携带 query 或 fragment", ErrInvalidAssetURI)
	}
	lib, item, ok := strings.Cut(rest, "/")
	if !ok || strings.Contains(item, "/") {
		return "", "", fmt.Errorf("%w: 路径格式必须为 <library_uid>/<uid>", ErrInvalidAssetURI)
	}
	normLib, ok1 := ParseULID(lib)
	normItem, ok2 := ParseULID(item)
	if !ok1 || !ok2 {
		return "", "", fmt.Errorf("%w: %w", ErrInvalidAssetURI, ErrInvalidULID)
	}
	return normLib, normItem, nil
}

const Scheme = "assetry"
