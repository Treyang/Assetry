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
	// ULIDLength 是标准 Crockford Base32 ULID 字符串长度。
	ULIDLength = 26

	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var crockfordDecode = func() [256]int8 {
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

// ErrInvalidULID 表示输入不是合法的 26 位 Crockford Base32 ULID。
var ErrInvalidULID = errors.New("无效的 ULID 标识")

// ErrInvalidAssetURI 表示输入不是合法的 assetry://<library_uid>/<uid> 资产标识 URI。
var ErrInvalidAssetURI = errors.New("无效的资产 URI")

// EncodeULID 把 48 位毫秒时间戳与 80 位载荷编码为标准 26 位大写 Crockford Base32 ULID。
func EncodeULID(createdAtMs int64, payload [10]byte) string {
	var t uint64
	if createdAtMs > 0 {
		t = uint64(createdAtMs) & 0xFFFFFFFFFFFF
	}

	var out [ULIDLength]byte
	out[0] = crockfordAlphabet[(t>>45)&0x1F]
	out[1] = crockfordAlphabet[(t>>40)&0x1F]
	out[2] = crockfordAlphabet[(t>>35)&0x1F]
	out[3] = crockfordAlphabet[(t>>30)&0x1F]
	out[4] = crockfordAlphabet[(t>>25)&0x1F]
	out[5] = crockfordAlphabet[(t>>20)&0x1F]
	out[6] = crockfordAlphabet[(t>>15)&0x1F]
	out[7] = crockfordAlphabet[(t>>10)&0x1F]
	out[8] = crockfordAlphabet[(t>>5)&0x1F]
	out[9] = crockfordAlphabet[t&0x1F]

	encode5Bytes(out[10:18], payload[0:5])
	encode5Bytes(out[18:26], payload[5:10])
	return string(out[:])
}

func encode5Bytes(dst []byte, src []byte) {
	dst[0] = crockfordAlphabet[(src[0]&0xF8)>>3]
	dst[1] = crockfordAlphabet[((src[0]&0x07)<<2)|((src[1]&0xC0)>>6)]
	dst[2] = crockfordAlphabet[(src[1]&0x3E)>>1]
	dst[3] = crockfordAlphabet[((src[1]&0x01)<<4)|((src[2]&0xF0)>>4)]
	dst[4] = crockfordAlphabet[((src[2]&0x0F)<<1)|((src[3]&0x80)>>7)]
	dst[5] = crockfordAlphabet[(src[3]&0x7C)>>2]
	dst[6] = crockfordAlphabet[((src[3]&0x03)<<3)|((src[4]&0xE0)>>5)]
	dst[7] = crockfordAlphabet[src[4]&0x1F]
}

// NewULID 使用指定时间戳与 crypto/rand 80 位熵生成标准 ULID（零时间默认取当前时刻）。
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

// DeterministicULID 以 seedKey 为密钥、createdAtMs 为时间部分、HMAC-SHA256(msg)[:10] 为载荷生成确定性 ULID。
func DeterministicULID(seedKey string, createdAtMs int64, msg string) string {
	mac := hmac.New(sha256.New, []byte(seedKey))
	mac.Write([]byte(msg))
	sum := mac.Sum(nil)
	var payload [10]byte
	copy(payload[:], sum[:10])
	return EncodeULID(createdAtMs, payload)
}

// ParseULID 对 26 位 ULID 做大小写不敏感 Crockford Base32 校验，合法时返回规范大写形式。
func ParseULID(raw string) (string, bool) {
	if len(raw) != ULIDLength {
		return "", false
	}
	var out [ULIDLength]byte
	for i := 0; i < ULIDLength; i++ {
		val := crockfordDecode[raw[i]]
		if val < 0 {
			return "", false
		}
		if i == 0 && val > 7 {
			// 标准 128-bit ULID 首字符最高位仅能取 0..7
			return "", false
		}
		out[i] = crockfordAlphabet[val]
	}
	return string(out[:]), true
}

// IsCanonicalULID 判断字符串是否已是严格大写的规范 26 位 Crockford Base32 ULID。
func IsCanonicalULID(s string) bool {
	norm, ok := ParseULID(s)
	return ok && norm == s
}

// AssetURI 构造对外统一标识 URI：assetry://<library_uid>/<uid>。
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

// ParseAssetURI 解析 assetry://<library_uid>/<uid>（无 query/fragment，两段大小写不敏感并归一为大写）。
func ParseAssetURI(raw string) (libraryUID, itemUID string, err error) {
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
	normLib, ok := ParseULID(parts[0])
	if !ok {
		return "", "", fmt.Errorf("%w: %w", ErrInvalidAssetURI, ErrInvalidULID)
	}
	normItem, ok := ParseULID(parts[1])
	if !ok {
		return "", "", fmt.Errorf("%w: %w", ErrInvalidAssetURI, ErrInvalidULID)
	}
	return normLib, normItem, nil
}
