package main

import "testing"

// 弹窗显示前必须先提所属窗口：连接管理开着时主窗口的主机密钥
// 确认靠这个不被挡住。pump 取队首显示时 onShow 要被调用一次，
// 队列里排着的第二个等第一个关掉才提。
func TestAlertCenterOnShow(t *testing.T) {
	c := newAlertCenter()
	shown := 0
	c.onShow = func() { shown++ }
	c.queue = []*alertReq{{title: "首次连接"}, {title: "连不上"}}
	c.pump()
	if shown != 1 || c.current == nil || c.current.title != "首次连接" || !c.open.Peek() {
		t.Fatalf("pump 后 shown=%d current=%v open=%v", shown, c.current, c.open.Peek())
	}
	c.pump() // 已有弹窗在显示，不重复提窗
	if shown != 1 {
		t.Fatalf("重复 pump 提了窗 shown=%d", shown)
	}
	c.finish(1)
	if shown != 2 || c.current == nil || c.current.title != "连不上" {
		t.Fatalf("finish 后 shown=%d current=%v", shown, c.current)
	}
}

// 四个弹窗中心都接了提窗钩子，窗口还没建时调用不 panic。
func TestAlertCentersWired(t *testing.T) {
	a := fakeApp(t)
	for name, c := range map[string]*alertCenter{
		"main": a.alertsMain, "conn": a.alertsConn,
		"key": a.alertsKey, "set": a.alertsSet,
	} {
		if c.onShow == nil {
			t.Errorf("%s 弹窗中心没接 onShow", name)
			continue
		}
		c.onShow() // a.win/connWin 等都是 nil，不能 panic
	}
}
