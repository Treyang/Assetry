package facade

import (
	"context"
	"reflect"
	"testing"
)

func TestStartItemDragDedupsAndHandlesMissingHook(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 未注入拖出回调时安全返回 started=false，不报错
	resp, err := f.svc.StartItemDrag(ctx, StartItemDragRequest{ItemIDs: []string{"1"}, Width: 180, Height: 120})
	if err != nil || resp.Started {
		t.Fatalf("未注入回调应安全返回 false: resp=%+v err=%v", resp, err)
	}

	var gotIDs []string
	var gotW, gotH float32
	f.svc.sys.StartItemDrag = func(ids []string, w, h float32) (bool, error) {
		gotIDs, gotW, gotH = append([]string(nil), ids...), w, h
		return true, nil
	}

	resp, err = f.svc.StartItemDrag(ctx, StartItemDragRequest{ItemIDs: []string{" 1 ", "", "2", "1", "3"}, Width: 240, Height: 180})
	if err != nil || !resp.Started {
		t.Fatalf("应启动原生拖出: resp=%+v err=%v", resp, err)
	}
	if !reflect.DeepEqual(gotIDs, []string{"1", "2", "3"}) || gotW != 240 || gotH != 180 {
		t.Fatalf("拖出参数未清洗去重或尺寸丢失: ids=%v w=%v h=%v", gotIDs, gotW, gotH)
	}

	// 空列表不触发钩子
	gotIDs = nil
	resp, err = f.svc.StartItemDrag(ctx, StartItemDragRequest{ItemIDs: []string{"", "  "}})
	if err != nil || resp.Started || gotIDs != nil {
		t.Fatalf("空列表不应触发拖出: resp=%+v err=%v ids=%v", resp, err, gotIDs)
	}
}
