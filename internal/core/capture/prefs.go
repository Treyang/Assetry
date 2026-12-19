package capture

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 系统截屏偏好域与受管键集（本机 macOS 26 实测存在 location 与 location-screenshot，
// 同时兼容 location-screenrecording 与 show-thumbnail：逐键快照、逐键还原，原不存在的键还原时删除）。
const (
	ScreencaptureDomain = "com.apple.screencapture"

	KeyLocation                = "location"
	KeyLocationScreenshot      = "location-screenshot"
	KeyLocationScreenRecording = "location-screenrecording"
	KeyShowThumbnail           = "show-thumbnail"
)

// ManagedKeys 是接管与还原逐键处理的目录路径键集（顺序稳定，便于结果断言）。
var ManagedKeys = []string{KeyLocation, KeyLocationScreenshot, KeyLocationScreenRecording}

// KeySnapshot 记录某个偏好键的原始快照；原不存在时 Present 为 false，绝不臆测为 ~/Desktop。
type KeySnapshot struct {
	Present bool   `json:"present"`
	Type    string `json:"type"`
	Value   string `json:"value"`
}

// PrefsBackend 抽象系统截屏偏好读写，测试经假后端隔离，绝不触碰宿主机真实配置。
type PrefsBackend interface {
	ReadDomain() (map[string]KeySnapshot, error)
	WriteString(key, val string) error
	WriteBool(key string, val bool) error
	DeleteKey(key string) error
	RefreshSystemCapture() error
}

// NormalizeLocationPath 归一目录路径用于比较：展开 ~/、清理多余分隔符。
func NormalizeLocationPath(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if v == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Clean(home)
		}
		return v
	}
	if strings.HasPrefix(v, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			v = filepath.Join(home, strings.TrimPrefix(v, "~/"))
		}
	}
	return filepath.Clean(v)
}

// EqualLocationPath 判断两个目录路径归一后是否相等（空值不相等）。
func EqualLocationPath(a, b string) bool {
	na, nb := NormalizeLocationPath(a), NormalizeLocationPath(b)
	return na != "" && nb != "" && na == nb
}

// DefaultDesktopPath 返回系统默认截图目录（仅用于冲突判定：等于桌面视为缺省不拦截）。
func DefaultDesktopPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, "Desktop")
}

// MacDefaultsBackend 是生产偏好后端，经 /usr/bin/defaults 读写 com.apple.screencapture，
// 刷新动作见 refresh_darwin.go（CFPreferences 同步 + 精准刷新 SystemUIServer）。
type MacDefaultsBackend struct {
	DefaultsPath string // 默认 /usr/bin/defaults
	Runner       func(ctx context.Context, name string, args ...string) ([]byte, error)
	KillRunner   func(timeout time.Duration) error // 仅平台刷新缺省实现时使用，可选
}

func NewMacDefaultsBackend() *MacDefaultsBackend {
	return &MacDefaultsBackend{DefaultsPath: "/usr/bin/defaults"}
}

func (b *MacDefaultsBackend) defaultsPath() string {
	if b != nil && strings.TrimSpace(b.DefaultsPath) != "" {
		return b.DefaultsPath
	}
	return "/usr/bin/defaults"
}

func (b *MacDefaultsBackend) run(ctx context.Context, args ...string) ([]byte, error) {
	if b != nil && b.Runner != nil {
		return b.Runner(ctx, b.defaultsPath(), args...)
	}
	cmd := exec.CommandContext(ctx, b.defaultsPath(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return out, fmt.Errorf("%s %s 失败: %w（%s）", b.defaultsPath(), strings.Join(args, " "), err, msg)
		}
		return out, fmt.Errorf("%s %s 失败: %w", b.defaultsPath(), strings.Join(args, " "), err)
	}
	return out, nil
}

// ReadDomain 经 defaults export 导出并解析 plist，逐键记录类型与值。
func (b *MacDefaultsBackend) ReadDomain() (map[string]KeySnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := b.run(ctx, "export", ScreencaptureDomain, "-")
	if err != nil {
		return nil, fmt.Errorf("读取系统截屏偏好失败: %w", err)
	}
	domain, err := ParsePlistDict(out)
	if err != nil {
		return nil, fmt.Errorf("解析系统截屏偏好失败: %w", err)
	}
	// 导出结果只含已存在键；受管键缺失时如实补为不存在快照由调用方处理，这里不补造。
	return domain, nil
}

// WriteString 写入字符串键。
func (b *MacDefaultsBackend) WriteString(key, val string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := b.run(ctx, "write", ScreencaptureDomain, key, val); err != nil {
		return fmt.Errorf("写入系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}

// WriteBool 写入布尔键（如 show-thumbnail -bool false 关闭右下角 5 秒浮动缩略图，让截图直接落盘）。
func (b *MacDefaultsBackend) WriteBool(key string, val bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	flag := "false"
	if val {
		flag = "true"
	}
	if _, err := b.run(ctx, "write", ScreencaptureDomain, key, "-bool", flag); err != nil {
		return fmt.Errorf("写入系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}

// DeleteKey 删除键；键已不存在时视为成功（还原 absent 键的幂等收尾）。
func (b *MacDefaultsBackend) DeleteKey(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := b.run(ctx, "delete", ScreencaptureDomain, key)
	if err != nil {
		if strings.Contains(err.Error(), "does not exist") {
			return nil
		}
		return fmt.Errorf("删除系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}

// RefreshSystemCapture 委托平台实现完成偏好同步与系统刷新。
func (b *MacDefaultsBackend) RefreshSystemCapture() error {
	return refreshSystemCapturePlatform()
}

// ParsePlistDict 解析 defaults export 输出的 plist 字典为键快照映射。
// 只解析顶层 dict（深度 1）的键值对：嵌套 dict/array 作为值时只记类型并整段跳过，
// 嵌套内部的同名键（如嵌套 dict 里的 location）绝不冒充顶层设置覆盖真值。
func ParsePlistDict(data []byte) (map[string]KeySnapshot, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	out := make(map[string]KeySnapshot)
	var stack []string
	var pendingKey string
	var havePending bool
	collecting := ""
	var collectBuf strings.Builder
	skipDepth := 0 // >0 表示正在整段跳过某嵌套容器值

	isTopDictParent := func() bool {
		if len(stack) == 1 && stack[0] == "dict" {
			return true
		}
		return len(stack) == 2 && stack[0] == "plist" && stack[1] == "dict"
	}
	isScalar := func(name string) bool {
		switch name {
		case "string", "integer", "real", "true", "false", "data", "date":
			return true
		}
		return false
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if skipDepth > 0 {
				skipDepth++
				stack = append(stack, name)
				continue
			}
			parentIsTop := isTopDictParent()
			stack = append(stack, name)
			switch {
			case name == "key" && parentIsTop:
				collecting = name
				collectBuf.Reset()
			case (name == "dict" || name == "array") && parentIsTop && havePending:
				// 嵌套容器值：只记类型，整段跳过其内部键值。
				out[pendingKey] = KeySnapshot{Present: true, Type: name}
				havePending = false
				pendingKey = ""
				skipDepth = 1
			case isScalar(name) && parentIsTop && havePending:
				collecting = name
				collectBuf.Reset()
			}
		case xml.CharData:
			if collecting != "" && skipDepth == 0 {
				collectBuf.WriteString(string(t))
			}
		case xml.EndElement:
			name := t.Name.Local
			if skipDepth > 0 {
				skipDepth--
			} else if collecting != "" && name == collecting {
				text := collectBuf.String()
				if collecting == "key" {
					pendingKey = strings.TrimSpace(text)
					havePending = true
				} else if havePending {
					val := text
					if collecting == "true" {
						val = "true"
					} else if collecting == "false" {
						val = "false"
					}
					out[pendingKey] = KeySnapshot{Present: true, Type: collecting, Value: val}
					havePending = false
					pendingKey = ""
				}
				collecting = ""
				collectBuf.Reset()
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return out, nil
}
