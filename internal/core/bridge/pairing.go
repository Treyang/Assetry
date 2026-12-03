package bridge

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ErrPairingLimit 表示已达配对数量上限，需要先撤销已有配对。
var ErrPairingLimit = errors.New("已达到浏览器扩展配对数量上限")

// extensionIDPattern 是 Chrome/Edge 扩展 ID 的合法形式：32 位 a–p 小写字母。
var extensionIDPattern = regexp.MustCompile(`^[a-p]{32}$`)

// Pairing 是一条已配对的扩展记录；只保存 Token 的 SHA-256 摘要，绝不留明文。
type Pairing struct {
	ExtensionID string `json:"extension_id"`
	ClientName  string `json:"client_name"`
	TokenSHA256 string `json:"token_sha256"`
	PairedAt    string `json:"paired_at"`
}

// pairingFile 是 bridge-pairing.json 的落盘结构。
type pairingFile struct {
	Version  int       `json:"version"`
	Pairings []Pairing `json:"pairings"`
}

// PairingStore 管理浏览器扩展配对凭证；路径由构造参数传入，测试用 t.TempDir()。
type PairingStore struct {
	path  string
	now   func() time.Time
	mu    sync.Mutex
	pairs []Pairing
}

// LoadPairingStore 读取配对凭证文件；文件不存在视为尚无配对。
func LoadPairingStore(path string, now func() time.Time) (*PairingStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("配对凭证文件路径为空")
	}
	if now == nil {
		now = time.Now
	}
	store := &PairingStore{path: path, now: now}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, fmt.Errorf("读取浏览器扩展配对凭证失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return store, nil
	}
	var file pairingFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("浏览器扩展配对凭证文件内容损坏: %w", err)
	}
	for i, pair := range file.Pairings {
		if !validExtensionID(pair.ExtensionID) {
			return nil, fmt.Errorf("配对凭证第 %d 条的扩展 ID 不合法: %q", i+1, pair.ExtensionID)
		}
		if len(pair.TokenSHA256) != sha256.Size*2 {
			return nil, fmt.Errorf("配对凭证第 %d 条的令牌摘要不合法", i+1)
		}
		if _, err := hex.DecodeString(pair.TokenSHA256); err != nil {
			return nil, fmt.Errorf("配对凭证第 %d 条的令牌摘要不是十六进制: %w", i+1, err)
		}
	}
	store.pairs = file.Pairings
	return store, nil
}

// Path 返回配对凭证文件路径（供诊断与测试断言）。
func (s *PairingStore) Path() string { return s.path }

// Add 为扩展签发新令牌并原子落盘；同一扩展重新配对时旧令牌全部作废。
func (s *PairingStore) Add(extensionID, clientName string) (string, error) {
	if !validExtensionID(extensionID) {
		return "", fmt.Errorf("扩展 ID 不合法: %q", extensionID)
	}
	token, err := generateToken()
	if err != nil {
		return "", err
	}
	digest := hashToken(token)
	entry := Pairing{
		ExtensionID: extensionID,
		ClientName:  clientName,
		TokenSHA256: digest,
		PairedAt:    s.now().UTC().Format(time.RFC3339),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]Pairing, 0, len(s.pairs)+1)
	for _, pair := range s.pairs {
		if pair.ExtensionID == extensionID {
			continue
		}
		next = append(next, pair)
	}
	if len(next) >= MaxPairings {
		return "", ErrPairingLimit
	}
	next = append(next, entry)
	previous := s.pairs
	s.pairs = next
	if err := s.saveLocked(); err != nil {
		s.pairs = previous
		return "", err
	}
	return token, nil
}

// Lookup 用常量时间比对照令牌摘要，返回命中的配对记录。
func (s *PairingStore) Lookup(token string) (Pairing, bool) {
	if strings.TrimSpace(token) == "" {
		return Pairing{}, false
	}
	digest := hashToken(strings.TrimSpace(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	found := Pairing{}
	hit := false
	for _, pair := range s.pairs {
		if subtle.ConstantTimeCompare([]byte(pair.TokenSHA256), []byte(digest)) == 1 && !hit {
			found = pair
			hit = true
		}
	}
	return found, hit
}

// HealthProof 为已配对扩展计算免明文令牌的 /v1/health 身份证明：
// 使用落盘的 TokenHash 与随机 nonce 计算 SHA-256，防止扩展在多端口探测时向伪造服务泄露 Bearer Token。
func (s *PairingStore) HealthProof(extensionID, nonce string) (string, bool) {
	if !validHealthNonce(nonce) {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pair := range s.pairs {
		if pair.ExtensionID == extensionID {
			sum := sha256.Sum256([]byte("assetry-health-v1:" + pair.TokenSHA256 + ":" + extensionID + ":" + nonce))
			return hex.EncodeToString(sum[:]), true
		}
	}
	return "", false
}

// validHealthNonce 校验健康探针质询 nonce：16~64 位安全 ASCII 字符。
func validHealthNonce(nonce string) bool {
	if len(nonce) < 16 || len(nonce) > 64 {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		c := nonce[i]
		isHexOrSafe := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '-' || c == '_'
		if !isHexOrSafe {
			return false
		}
	}
	return true
}

// HasExtension 判断该扩展是否已配对（预检回显 ACAO 用）。
func (s *PairingStore) HasExtension(extensionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pair := range s.pairs {
		if pair.ExtensionID == extensionID {
			return true
		}
	}
	return false
}

// Count 返回当前已配对的扩展数量。
func (s *PairingStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pairs)
}

// RevokeAll 撤销全部配对并落盘，返回被撤销的数量。
func (s *PairingStore) RevokeAll() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pairs) == 0 {
		return 0, nil
	}
	removed := len(s.pairs)
	previous := s.pairs
	s.pairs = nil
	if err := s.saveLocked(); err != nil {
		s.pairs = previous
		return 0, err
	}
	return removed, nil
}

// saveLocked 原子写入凭证文件：目录 0700、文件 0600、临时文件 + rename。
func (s *PairingStore) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配对凭证目录失败: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("设置配对凭证目录权限失败: %w", err)
	}
	pairs := s.pairs
	if pairs == nil {
		pairs = []Pairing{}
	}
	data, err := json.MarshalIndent(pairingFile{Version: 1, Pairings: pairs}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配对凭证失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".bridge-pairing-*.tmp")
	if err != nil {
		return fmt.Errorf("创建配对凭证临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return cause
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("设置配对凭证文件权限失败: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入配对凭证失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("fsync 配对凭证失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭配对凭证临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("提交配对凭证失败: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// validExtensionID 校验扩展 ID 形式。
func validExtensionID(id string) bool {
	return extensionIDPattern.MatchString(id)
}

// generateToken 生成 32 字节随机令牌（base64url 无填充）。
func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成配对令牌失败: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// hashToken 返回令牌的 SHA-256 十六进制摘要（落盘与比对都只用它）。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// DefaultPairingPath 返回 os.UserConfigDir()/assetry/bridge-pairing.json（绝不写进资产库目录）。
func DefaultPairingPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "bridge-pairing.json"), nil
}
