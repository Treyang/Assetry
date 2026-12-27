package facade

import (
	"context"
	"errors"
	"testing"

	"assetry/internal/core/model"
)

func TestOpenItemDefaultFallbackToQuickLook(t *testing.T) {
	f := newFixture(t)
	shot := f.itemByRel(f.shelfUID, "prompt-shot.png")
	shotAbs := f.store.ItemAbsPath(shot)

	t.Run("默认工具打开成功时不调用快速预览", func(t *testing.T) {
		var calls []openCall
		f.svc.sys.OpenHandler = func(action, target string) error {
			calls = append(calls, openCall{action: action, target: target})
			return nil
		}
		if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: shot.ID, Action: "default"}); err != nil {
			t.Fatalf("默认打开本地文件不应失败: %v", err)
		}
		if len(calls) != 1 || calls[0].action != "default" || calls[0].target != shotAbs {
			t.Fatalf("应仅调用一次 default，实际: %+v", calls)
		}
	})

	t.Run("默认工具打开失败时自动回退到快速预览", func(t *testing.T) {
		var calls []openCall
		f.svc.sys.OpenHandler = func(action, target string) error {
			calls = append(calls, openCall{action: action, target: target})
			if action == "default" {
				return errors.New("no default application")
			}
			return nil
		}
		if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: shot.ID, Action: "default"}); err != nil {
			t.Fatalf("回退到快速预览成功后应返回 nil，实际: %v", err)
		}
		if len(calls) != 2 || calls[0].action != "default" || calls[1].action != "quicklook" || calls[1].target != shotAbs {
			t.Fatalf("应依次调用 default 和 quicklook，实际: %+v", calls)
		}
	})

	t.Run("默认工具和快速预览均失败时返回错误", func(t *testing.T) {
		var calls []openCall
		defaultErr := errors.New("no default application")
		f.svc.sys.OpenHandler = func(action, target string) error {
			calls = append(calls, openCall{action: action, target: target})
			if action == "default" {
				return defaultErr
			}
			return errors.New("quicklook unavailable")
		}
		err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: shot.ID, Action: "default"})
		if err == nil {
			t.Fatal("默认打开与快速预览均失败时应返回错误")
		}
		if !errors.Is(err, defaultErr) {
			t.Fatalf("返回的错误应保留原始默认打开错误，实际: %v", err)
		}
		if len(calls) != 2 || calls[0].action != "default" || calls[1].action != "quicklook" {
			t.Fatalf("应依次尝试 default 和 quicklook，实际: %+v", calls)
		}
	})

	t.Run("纯链接条目默认打开失败时不回退快速预览", func(t *testing.T) {
		linkItem, err := f.store.IngestExternalClip(model.ExternalClipInput{
			Kind:      "link",
			URL:       "https://example.com/ref",
			Title:     "纯链接条目",
			SourceURL: "https://example.com/ref",
		})
		if err != nil {
			t.Fatalf("创建链接条目失败: %v", err)
		}
		var calls []openCall
		f.svc.sys.OpenHandler = func(action, target string) error {
			calls = append(calls, openCall{action: action, target: target})
			return errors.New("browser failed")
		}
		if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: linkItem.ID, Action: "default"}); err == nil {
			t.Fatal("链接条目打开失败应返回错误")
		}
		if len(calls) != 1 || calls[0].action != "default" {
			t.Fatalf("链接条目不应回退 quicklook，实际: %+v", calls)
		}
	})
}
