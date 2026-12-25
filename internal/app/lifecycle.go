// 会话生命周期共用件：关窗收尾、一次性远程命令登记、
// 意图过期错误与 panic 清理。并发/代数规则集中在这里，
// 各操作入口只捕获意图、执行时校验。
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
)

// errSessionChanged 意图产生后会话已断开/重连：按已取消收尾，
// 但与用户手动取消区分，界面要提示重新操作。
var errSessionChanged = errors.New("连接已断开或已重连")

const staleIntentMsg = "连接已断开或已重连，这次操作已取消，请重新操作。"

func staleErr() error {
	return fmt.Errorf("%w: %w", errSessionChanged, context.Canceled)
}

func isStaleErr(err error) bool { return errors.Is(err, errSessionChanged) }

// intentCurrent 意图绑定的标签+代数现在是否仍是同一会话。
func (a *app) intentCurrent(t *tab, gen int64) bool {
	if t == nil || a.closed.Load() {
		return false
	}
	cur := t.snapshot()
	return !cur.closed && cur.sess != nil && cur.gen == gen
}

// panicCleanup defer 用：panic 时先跑清理再原样抛出给 recoverPanic 记日志；
// 正常返回不跑清理，不误删新一轮登记。
func panicCleanup(cleanup func()) {
	if r := recover(); r != nil {
		cleanup()
		panic(r)
	}
}

// oneOffJob 一次性远程命令（粘贴 cp、快速删除 rm）的取消登记。
type oneOffJob struct {
	tab    *tab
	gen    int64
	cancel context.CancelFunc
}

// startOneOff 登记一条可取消的一次性命令，done 必须调用注销。
func (a *app) startOneOff(t *tab, gen int64) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	a.oneOffMu.Lock()
	if a.oneOffJobs == nil {
		a.oneOffJobs = map[int64]*oneOffJob{}
	}
	a.oneOffSeq++
	id := a.oneOffSeq
	a.oneOffJobs[id] = &oneOffJob{tab: t, gen: gen, cancel: cancel}
	a.oneOffMu.Unlock()
	if a.closed.Load() || !a.intentCurrent(t, gen) {
		cancel()
	}
	return ctx, func() {
		a.oneOffMu.Lock()
		delete(a.oneOffJobs, id)
		a.oneOffMu.Unlock()
		cancel()
	}
}

// cancelOneOffs 取消某标签全部一次性命令（断开/重连/关标签时，
// 与 cancelTabTransfers 同批调用）。
func (a *app) cancelOneOffs(t *tab) {
	a.oneOffMu.Lock()
	var cancels []context.CancelFunc
	for _, job := range a.oneOffJobs {
		if job.tab == t {
			cancels = append(cancels, job.cancel)
		}
	}
	a.oneOffMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (a *app) cancelAllOneOffs() {
	a.oneOffMu.Lock()
	var cancels []context.CancelFunc
	for _, job := range a.oneOffJobs {
		cancels = append(cancels, job.cancel)
	}
	a.oneOffMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// cleanupWithTimeout 清理动作带上限：远程临时包删除卡住不拖住传输收尾。
// 超时后清理 goroutine 自行结束，错误忽略（临时包留服务器 /tmp）。
func cleanupWithTimeout(timeout time.Duration, fn func() error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }() // 清理 panic 不拖垮收尾
		_ = fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// removeTmpTimeout 删服务器临时包，带超时。
func removeTmpTimeout(fc *files.Client, tmp string) {
	if fc == nil || tmp == "" {
		return
	}
	cleanupWithTimeout(10*time.Second, func() error {
		// 连带清上传保留的 .part/.meta，随机临时名重试不会再用它们。
		_ = fc.RemoveAll(tmp + ".part")
		_ = fc.RemoveAll(tmp + ".part.meta")
		return fc.RemoveAll(tmp)
	})
}

// existsTimeout 查远程路径存在带超时：假死连接不无限挂住一次性操作。
// 返回 (存在, 查清了没有)；没查清时调用方按不能继续处理。
func existsTimeout(ctx context.Context, fc *files.Client, p string, timeout time.Duration) (bool, bool) {
	type result struct {
		ok  bool
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("%v", r)}
			}
		}()
		ok, err := fc.ExistsErr(p)
		ch <- result{ok, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.ok, r.err == nil
	case <-ctx.Done():
		return false, false
	case <-timer.C:
		return false, false
	}
}

// shutdown 主窗口关闭收尾：先置 closed 挡住一切完成回装，
// 再取消传输/一次性命令、作废自动重连、关会话与 SFTP，
// 最后唤醒阻塞弹窗（ask/手输密码）统一回取消值。
// 重复调用安全。进程退出语义无法在单测里真机验证，代码层按此顺序做对。
func (a *app) shutdown() {
	if !a.closed.CompareAndSwap(false, true) {
		return
	}
	a.flushSettings()
	a.cancelAllTransfers()
	a.cancelAllOneOffs()
	for _, t := range a.tabs.Peek() {
		t.autoGen++ // 作废排着的自动重连计时
		old := t.invalidateSnap(true)
		t.closeFiles()
		if t.term != nil {
			t.term.Close()
		}
		if old.sess != nil {
			old.sess.Close()
		}
	}
	for _, ed := range a.editors {
		if ed.closed != nil {
			ed.closed.Store(true)
		}
		if ed.alerts != nil {
			ed.alerts.cancelAll()
		}
	}
	for _, c := range []*alertCenter{a.alertsMain, a.alertsConn, a.alertsKey, a.alertsSet} {
		if c != nil {
			c.cancelAll()
		}
	}
	if a.pwCancel != nil {
		a.pwCancelOnce.Do(func() { close(a.pwCancel) })
	}
	a.wakeMonitor() // 让监控循环醒来看到 closed 退出
}
