package uiapp

import (
	"testing"

	"shenzhou_fan/internal/app"
)

func TestPostUIAndToastHeadless(t *testing.T) {
	svc := app.NewService(true, true)
	defer svc.Stop()

	a := New(svc)
	// a.win is nil in headless unit tests; helpers must run safely inline without panicking.
	ran := false
	a.postUI(func() { ran = true })
	if !ran {
		t.Fatalf("expected postUI to execute callback when a.win is nil")
	}

	a.toastMsg("测试消息")
	ev := a.toastEv.Peek()
	if ev.seq != 1 || ev.msg != "测试消息" {
		t.Fatalf("unexpected toast event: %+v", ev)
	}

	a.toastMsg("   ")
	if got := a.toastEv.Peek().seq; got != 1 {
		t.Fatalf("blank toast should be ignored, got seq=%d", got)
	}

	a.postRefreshAndToast("刷新完成")
	ev = a.toastEv.Peek()
	if ev.seq != 2 || ev.msg != "刷新完成" {
		t.Fatalf("unexpected postRefreshAndToast event: %+v", ev)
	}
}
