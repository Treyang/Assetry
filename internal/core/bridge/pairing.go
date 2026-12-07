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

var (
	ErrPairingLimit    = errors.New("已达到浏览器扩展配对数量上限")
	extensionIDPattern = regexp.MustCompile(`^[a-p]{32}$`)
)

type Pairing struct {
	ExtensionID string `json:"extension_id"`
	ClientName  string `json:"client_name"`
	TokenSHA256 string `json:"token_sha256"`
	PairedAt    string `json:"paired_at"`
}

type pairingFile struct {
	Version  int       `json:"version"`
	Pairings []Pairing `json:"pairings"`
}

type PairingStore struct {
	path  string
	now   func() time.Time
	mu    sync.Mutex
	pairs []Pairing
}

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

func (s *PairingStore) Path() string { return s.path }

func (s *PairingStore) Add(extensionID, clientName string) (string, error) {
	if !validExtensionID(extensionID) {
		return "", fmt.Errorf("扩展 ID 不合法: %q", extensionID)
	}
	token, err := generateToken()
	if err != nil {
		return "", err
	}
	entry := Pairing{
		ExtensionID: extensionID, ClientName: clientName,
		TokenSHA256: hashToken(token), PairedAt: s.now().UTC().Format(time.RFC3339),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]Pairing, 0, len(s.pairs)+1)
	for _, pair := range s.pairs {
		if pair.ExtensionID != extensionID {
			next = append(next, pair)
		}
	}
	if len(next) >= MaxPairings {
		return "", ErrPairingLimit
	}
	previous := s.pairs
	s.pairs = append(next, entry)
	if err := s.saveLocked(); err != nil {
		s.pairs = previous
		return "", err
	}
	return token, nil
}

func (s *PairingStore) Lookup(token string) (Pairing, bool) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return Pairing{}, false
	}
	digest := hashToken(trimmed)
	s.mu.Lock()
	defer s.mu.Unlock()
	var found Pairing
	hit := false
	for _, pair := range s.pairs {
		if subtle.ConstantTimeCompare([]byte(pair.TokenSHA256), []byte(digest)) == 1 && !hit {
			found, hit = pair, true
		}
	}
	return found, hit
}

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

func validHealthNonce(nonce string) bool {
	if len(nonce) < 16 || len(nonce) > 64 {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		c := nonce[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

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

func (s *PairingStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pairs)
}

func (s *PairingStore) RevokeAll() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pairs) == 0 {
		return 0, nil
	}
	removed, previous := len(s.pairs), s.pairs
	s.pairs = nil
	if err := s.saveLocked(); err != nil {
		s.pairs = previous
		return 0, err
	}
	return removed, nil
}

func (s *PairingStore) saveLocked() error {
	pairs := s.pairs
	if pairs == nil {
		pairs = []Pairing{}
	}
	return writeConfigJSONAtomic(s.path, ".bridge-pairing-*.tmp", "配对凭证", pairingFile{Version: 1, Pairings: pairs})
}

func writeConfigJSONAtomic(path, tmpPattern, label string, payload any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建%s目录失败: %w", label, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("设置%s目录权限失败: %w", label, err)
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化%s失败: %w", label, err)
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("创建%s临时文件失败: %w", label, err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error { _ = tmp.Close(); _ = os.Remove(tmpName); return cause }
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("设置%s文件权限失败: %w", label, err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入%s失败: %w", label, err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("fsync %s失败: %w", label, err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭%s临时文件失败: %w", label, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("提交%s失败: %w", label, err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func validExtensionID(id string) bool { return extensionIDPattern.MatchString(id) }

func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成配对令牌失败: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func defaultBridgeConfigPath(fileName string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", fileName), nil
}

func DefaultPairingPath() (string, error) { return defaultBridgeConfigPath("bridge-pairing.json") }
