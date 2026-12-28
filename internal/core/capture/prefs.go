package capture

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	ScreencaptureDomain        = "com.apple.screencapture"
	KeyLocation                = "location"
	KeyLocationScreenshot      = "location-screenshot"
	KeyLocationScreenRecording = "location-screenrecording"
	KeyShowThumbnail           = "show-thumbnail"
)

var ManagedKeys = []string{KeyLocation, KeyLocationScreenshot, KeyLocationScreenRecording}

type KeySnapshot struct {
	Present bool   `json:"present"`
	Type    string `json:"type"`
	Value   string `json:"value"`
}
type PrefsBackend interface {
	ReadDomain() (map[string]KeySnapshot, error)
	WriteString(key, val string) error
	WriteBool(key string, val bool) error
	DeleteKey(key string) error
	RefreshSystemCapture() error
}

func NormalizeLocationPath(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if v == "~" || strings.HasPrefix(v, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			v = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(v, "~"), "/"))
		}
	}
	return filepath.Clean(v)
}
func EqualLocationPath(a, b string) bool {
	na, nb := NormalizeLocationPath(a), NormalizeLocationPath(b)
	return na != "" && na == nb
}
func DefaultDesktopPath() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "Desktop")
	}
	return ""
}

type MacDefaultsBackend struct {
	DefaultsPath string
	Runner       func(ctx context.Context, name string, args ...string) ([]byte, error)
	KillRunner   func(timeout time.Duration) error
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
func (b *MacDefaultsBackend) run(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if b != nil && b.Runner != nil {
		return b.Runner(ctx, b.defaultsPath(), args...)
	}
	cmd := exec.CommandContext(ctx, b.defaultsPath(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%s %s 失败: %w（%s）", b.defaultsPath(), strings.Join(args, " "), err, msg)
		}
		return out, fmt.Errorf("%s %s 失败: %w", b.defaultsPath(), strings.Join(args, " "), err)
	}
	return out, nil
}
func (b *MacDefaultsBackend) ReadDomain() (map[string]KeySnapshot, error) {
	out, err := b.run("export", ScreencaptureDomain, "-")
	if err != nil {
		return nil, fmt.Errorf("读取系统截屏偏好失败: %w", err)
	}
	d, err := ParsePlistDict(out)
	if err != nil {
		return nil, fmt.Errorf("解析系统截屏偏好失败: %w", err)
	}
	return d, nil
}
func (b *MacDefaultsBackend) WriteString(key, val string) error {
	if _, err := b.run("write", ScreencaptureDomain, key, val); err != nil {
		return fmt.Errorf("写入系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}
func (b *MacDefaultsBackend) WriteBool(key string, val bool) error {
	if _, err := b.run("write", ScreencaptureDomain, key, "-bool", strconv.FormatBool(val)); err != nil {
		return fmt.Errorf("写入系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}
func (b *MacDefaultsBackend) DeleteKey(key string) error {
	if _, err := b.run("delete", ScreencaptureDomain, key); err != nil && !strings.Contains(err.Error(), "does not exist") {
		return fmt.Errorf("删除系统截屏偏好 %s 失败: %w", key, err)
	}
	return nil
}
func (b *MacDefaultsBackend) RefreshSystemCapture() error { return refreshSystemCapturePlatform() }
func ParsePlistDict(data []byte) (map[string]KeySnapshot, error) {
	dec, out := xml.NewDecoder(bytes.NewReader(data)), make(map[string]KeySnapshot)
	var stack []string
	var pendingKey, collecting string
	var havePending bool
	var buf strings.Builder
	skipDepth := 0
	isTop := func() bool {
		return (len(stack) == 1 && stack[0] == "dict") || (len(stack) == 2 && stack[0] == "plist" && stack[1] == "dict")
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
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
			top := isTop()
			stack = append(stack, name)
			if name == "key" && top {
				collecting = name
				buf.Reset()
			} else if (name == "dict" || name == "array") && top && havePending {
				out[pendingKey], havePending, pendingKey, skipDepth = KeySnapshot{Present: true, Type: name}, false, "", 1
			} else if top && havePending && strings.Contains("|string|integer|real|true|false|data|date|", "|"+name+"|") {
				collecting = name
				buf.Reset()
			}
		case xml.CharData:
			if collecting != "" && skipDepth == 0 {
				buf.Write(t)
			}
		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
			} else if collecting != "" && t.Name.Local == collecting {
				if collecting == "key" {
					pendingKey, havePending = strings.TrimSpace(buf.String()), true
				} else if havePending {
					val := buf.String()
					if collecting == "true" || collecting == "false" {
						val = collecting
					}
					out[pendingKey], havePending, pendingKey = KeySnapshot{Present: true, Type: collecting, Value: val}, false, ""
				}
				collecting = ""
				buf.Reset()
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

const (
	PasteboardConcealedType     = "org.nspasteboard.ConcealedType"
	PasteboardTransientType     = "org.nspasteboard.TransientType"
	PasteboardAutoGeneratedType = "org.nspasteboard.AutoGeneratedType"
	SkipReasonSecureInput       = "secure_input"
	SkipReasonConcealed         = "concealed_type"
	SkipReasonTransient         = "transient_type"
	SkipReasonAutoGenerated     = "auto_generated_type"
)

var (
	pasteboardSkipMap = map[string]string{PasteboardConcealedType: SkipReasonConcealed, PasteboardTransientType: SkipReasonTransient, PasteboardAutoGeneratedType: SkipReasonAutoGenerated}
	privacySkipMsgs   = map[string]string{SkipReasonSecureInput: "检测到系统安全输入已开启，已跳过读取剪贴板，请关闭密码框等安全输入后再粘贴收容。", SkipReasonConcealed: "检测到隐私剪贴板（密码管理器内容），已跳过读取。", SkipReasonTransient: "检测到瞬态剪贴板内容，已跳过读取。", SkipReasonAutoGenerated: "检测到自动生成剪贴板内容，已跳过读取。"}
)

func ShouldSkipPasteboard(types []string, secureInput bool) (bool, string) {
	if secureInput {
		return true, SkipReasonSecureInput
	}
	for _, t := range types {
		if r, ok := pasteboardSkipMap[strings.TrimSpace(t)]; ok {
			return true, r
		}
	}
	return false, ""
}
func PrivacySkipMessage(reason string) string {
	if msg, ok := privacySkipMsgs[reason]; ok {
		return msg
	}
	return "检测到隐私剪贴板或安全输入，已跳过读取。"
}
