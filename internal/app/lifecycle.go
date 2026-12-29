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

// remoteOpTimeout 一次性远程操作（删除/新建/重命名/chmod/快速删除/
// 粘贴 cp）上限：假死连接不无限挂住，超时毒化/关通道打断。
var remoteOpTimeout = 5 * time.Minute

// opInterruptGrace 超时打断后等辅助 goroutine 退出的宽限：关通道
// 一般立即打断阻塞的 SFTP 请求；宽限内没退也不再等，不拖住调用方。
var opInterruptGrace = 2 * time.Second

var errRemoteOpTimeout = errors.New("远程操作超时")

func isRemoteOpTimeout(err error) bool { return errors.Is(err, errRemoteOpTimeout) }

// runWithInterrupt 在辅助 goroutine 跑无 ctx 的阻塞操作，超时/取消
// 时调 interrupt 打断（毒化并在无登记使用时关 SFTP 通道），再等
// goroutine 在宽限内退出回收，不留挂死 goroutine。interrupt 返回
// 是否真的打断了；没打断（如导航 seq 已被取代）不空等宽限。
// release 是调用方登记 files 使用的释放函数：超时先交还自己的
// 登记，interrupt 才能在没人用时真关通道；release 自带 once，
// 调用方 defer 再调无害。正常完成不碰 release。
func runWithInterrupt[T any](ctx context.Context, timeout time.Duration,
	release func(), interrupt func() bool, fn func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if rec := recover(); rec != nil {
				r.err = fmt.Errorf("%v", rec)
			}
			ch <- r
		}()
		r.v, r.err = fn()
	}()
	var timer *time.Timer
	var timeoutCh <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		interruptAndWait(release, interrupt, ch)
		var zero T
		return zero, ctx.Err()
	case <-timeoutCh:
		interruptAndWait(release, interrupt, ch)
		var zero T
		return zero, fmt.Errorf("%w（%s）", errRemoteOpTimeout, timeout)
	}
}

func interruptAndWait[T any](release func(), interrupt func() bool, ch chan T) {
	if release != nil {
		release() // 先交还自己的登记，毒化才可能真关通道
	}
	if interrupt == nil || !interrupt() {
		return
	}
	timer := time.NewTimer(opInterruptGrace)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
}

// runFilesOpTimeout 跑一条无 ctx 的 SFTP 操作带上限：超时毒化该
// 客户端并打断阻塞请求，新操作走 ensureFiles 重建。
func (t *tab) runFilesOpTimeout(fc *files.Client, release func(),
	timeout time.Duration, fn func() error) error {
	_, err := runWithInterrupt(context.Background(), timeout, release,
		func() bool { return t.interruptFiles(fc) },
		func() (struct{}, error) { return struct{}{}, fn() })
	if errors.Is(err, errRemoteOpTimeout) {
		return fmt.Errorf("操作超时（%s），已重置文件连接，请刷新确认结果", timeout)
	}
	return err
}

// cleanupWithTimeout 清理动作带上限：远程临时包删除卡住不拖住传输收尾。
// 超时后清理 goroutine 自行结束，错误忽略（临时包留服务器 /tmp）。
func cleanupWithTimeout(timeout time.Duration, fn func() error) {
	_, _ = runWithInterrupt(context.Background(), timeout, nil, nil,
		func() (struct{}, error) { return struct{}{}, fn() })
}

// cleanupFilesWithTimeout 同 cleanupWithTimeout，超时毒化客户端打断
// 清理 goroutine；传输还登记着使用时等它释放才真关，不误伤传输
// 的独占通道，清理 goroutine 随之回收。
func cleanupFilesWithTimeout(t *tab, fc *files.Client, timeout time.Duration, fn func() error) {
	_, _ = runWithInterrupt(context.Background(), timeout, nil,
		func() bool { return t.interruptFiles(fc) },
		func() (struct{}, error) { return struct{}{}, fn() })
}

// removeTmpTimeout 删服务器临时包，带超时。
func removeTmpTimeout(t *tab, fc *files.Client, tmp string) {
	if fc == nil || tmp == "" {
		return
	}
	cleanupFilesWithTimeout(t, fc, 10*time.Second, func() error {
		// 连带清上传保留的 .part/.meta，随机临时名重试不会再用它们。
		_ = fc.RemoveAll(tmp + ".part")
		_ = fc.RemoveAll(tmp + ".part.meta")
		return fc.RemoveAll(tmp)
	})
}

// existsTimeout 查远程路径存在带超时：假死连接不无限挂住一次性操作。
// 返回 (存在, 查清了没有)；没查清时调用方按不能继续处理。
// 超时/取消毒化客户端打断查询 goroutine；release 是调用方的使用
// 登记，超时交还以便真关通道（没登记传 nil）。
func existsTimeout(t *tab, ctx context.Context, fc *files.Client, release func(),
	p string, timeout time.Duration) (bool, bool) {
	ok, err := runWithInterrupt(ctx, timeout, release,
		func() bool { return t.interruptFiles(fc) },
		func() (bool, error) { return fc.ExistsErr(p) })
	return ok, err == nil
}

// shutdown 主窗口关闭收尾：先置 closed 挡住一切完成回装，
// 再取消传输/一次性命令、作废自动重连、关会话与 SFTP，
// 最后唤醒阻塞弹窗（ask/手输密码）统一回取消值。
// 重复调用安全。进程退出语义无法在单测里真机验证，代码层按此顺序做对。
func (a *app) shutdown() {
	if !a.closed.CompareAndSwap(false, true) {
		return
	}
	flushAllTextSettings()
	a.flushSettings()
	if a.upd != nil && a.upd.cancel != nil {
		a.upd.cancel() // 升级检查/下载随关窗取消，不留后台网络
	}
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
