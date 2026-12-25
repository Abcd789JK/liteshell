package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/knownhosts"
)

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

// 指纹变了在弹窗里直接选：更新新指纹并继续连接，取消则保留旧指纹拒绝。
func TestVerifyHostKeyMismatchCanUpdateAndConnect(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	a.known = knownhosts.New(filepath.Join(t.TempDir(), "known_hosts.json"))
	if err := a.known.Record("192.0.2.10:22", "SHA256:old"); err != nil {
		t.Fatal(err)
	}
	choose := func(fingerprint string, button int) error {
		done := make(chan error, 1)
		go func() { done <- a.verifyHostKey("192.0.2.10:22", fingerprint) }()
		var req *alertReq
		waitFor(t, "主机密钥弹窗", func() bool {
			a.alertsMain.mu.Lock()
			defer a.alertsMain.mu.Unlock()
			req = a.alertsMain.current
			return req != nil
		})
		if button == 1 {
			if len(req.buttons) != 2 || req.buttons[0].label != "取消连接" ||
				req.buttons[1].label != "更新指纹并连接" || !req.buttons[1].danger {
				t.Fatalf("弹窗按钮不对：%+v", req.buttons)
			}
			if strings.Contains(req.detail, "known_hosts.json") {
				t.Fatalf("不应再让用户手改 known_hosts.json：%q", req.detail)
			}
		}
		runSyncMain(func() { a.alertsMain.finish(button) })
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			t.Fatal("选完按钮后连接校验仍阻塞")
			return nil
		}
	}
	if err := choose("SHA256:new", 1); err != nil {
		t.Fatalf("更新指纹后应继续连接，得 %v", err)
	}
	if got := a.known.Check("192.0.2.10:22", "SHA256:new"); got != knownhosts.Match {
		t.Fatalf("新指纹应已保存，得 %v", got)
	}
	if err := choose("SHA256:third", 0); !errors.Is(err, knownhosts.ErrMismatch) {
		t.Fatalf("取消更新应拒绝连接，得 %v", err)
	}
	if got := a.known.Check("192.0.2.10:22", "SHA256:new"); got != knownhosts.Match {
		t.Fatalf("取消后应保留当前指纹，得 %v", got)
	}
}
