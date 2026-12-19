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

const (
	ULIDLength        = 26
	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var (
	ErrInvalidULID     = errors.New("无效的 ULID 标识")
	ErrInvalidAssetURI = errors.New("无效的资产 URI")

	crockfordDecode = func() [256]int8 {
		var table [256]int8
		for i := range table {
			table[i] = -1
		}
		for i := 0; i < len(crockfordAlphabet); i++ {
			c := crockfordAlphabet[i]
			table[c] = int8(i)
			if c >= 'A' && c <= 'Z' {
				table[c+'a'-'A'] = int8(i)
			}
		}
		return table
	}()
)

func EncodeULID(createdAtMs int64, payload [10]byte) string {
	var t uint64
	if createdAtMs > 0 {
		t = uint64(createdAtMs) & 0xFFFFFFFFFFFF
	}
	var out [ULIDLength]byte
	for i := 0; i < 10; i++ {
		out[i] = crockfordAlphabet[(t>>(45-5*i))&0x1F]
	}
	encode5Bytes(out[10:18], payload[0:5])
	encode5Bytes(out[18:26], payload[5:10])
	return string(out[:])
}

func encode5Bytes(dst, src []byte) {
	dst[0] = crockfordAlphabet[(src[0]&0xF8)>>3]
	dst[1] = crockfordAlphabet[((src[0]&0x07)<<2)|((src[1]&0xC0)>>6)]
	dst[2] = crockfordAlphabet[(src[1]&0x3E)>>1]
	dst[3] = crockfordAlphabet[((src[1]&0x01)<<4)|((src[2]&0xF0)>>4)]
	dst[4] = crockfordAlphabet[((src[2]&0x0F)<<1)|((src[3]&0x80)>>7)]
	dst[5] = crockfordAlphabet[(src[3]&0x7C)>>2]
	dst[6] = crockfordAlphabet[((src[3]&0x03)<<3)|((src[4]&0xE0)>>5)]
	dst[7] = crockfordAlphabet[src[4]&0x1F]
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
	for i := 0; i < ULIDLength; i++ {
		c := raw[i]
		val := crockfordDecode[c]
		if val < 0 || (i == 0 && val > 7) {
			return "", false
		}
		if c != crockfordAlphabet[val] {
			canonical = false
		}
	}
	if canonical {
		return raw, true
	}
	var out [ULIDLength]byte
	for i := 0; i < ULIDLength; i++ {
		out[i] = crockfordAlphabet[crockfordDecode[raw[i]]]
	}
	return string(out[:]), true
}

func IsCanonicalULID(s string) bool {
	if len(s) != ULIDLength {
		return false
	}
	for i := 0; i < ULIDLength; i++ {
		c := s[i]
		val := crockfordDecode[c]
		if val < 0 || (i == 0 && val > 7) || c != crockfordAlphabet[val] {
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
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("%w: 路径格式必须为 <library_uid>/<uid>", ErrInvalidAssetURI)
	}
	normLib, ok1 := ParseULID(parts[0])
	normItem, ok2 := ParseULID(parts[1])
	if !ok1 || !ok2 {
		return "", "", fmt.Errorf("%w: %w", ErrInvalidAssetURI, ErrInvalidULID)
	}
	return normLib, normItem, nil
}
