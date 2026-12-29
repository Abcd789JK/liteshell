// 在线升级界面：设置「关于」页检查更新，下载校验后手动替换。
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/update"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// updateState 升级流程状态，信号驱动弹窗重画。
type updateState struct {
	open     *ui.Signal[bool]
	status   *ui.Signal[string] // checking/latest/available/downloading/done/error
	detail   *ui.Signal[string]
	progress *ui.Signal[float64]
	rel      *update.Release
	cancel   context.CancelFunc
	donePath string
}

func newUpdateState() *updateState {
	return &updateState{
		open: ui.NewSignal(false), status: ui.NewSignal("idle"),
		detail: ui.NewSignal(""), progress: ui.NewSignal(0.0),
	}
}

// checkUpdate 点「检查更新」：查 GitHub 最新 Release。
func (a *app) checkUpdate() {
	u := a.upd
	if u.status.Peek() == "checking" || u.status.Peek() == "downloading" {
		u.open.Set(true)
		return
	}
	u.status.Set("checking")
	u.detail.Set("")
	u.open.Set(true)
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel // shutdown 统一取消检查/下载
	go func() {
		defer recoverPanic("检查更新")
		update.SetVersion(mygo.App.Version())
		rel, err := update.FetchLatest(ctx, "")
		// 信号图只能在 UI 线程写：goroutine 里直接 Set 会同步重建弹窗，
		// available 分支重建量大（滚动区+下载按钮），真机直接闪退。
		status, detail := updateCheckResult(mygo.App.Version(), rel, err)
		mygo.RunOnMain(func() {
			if ctx.Err() != nil || a.closed.Load() {
				return // 已取消/关窗，迟到结果不回写
			}
			if err == nil {
				u.rel = rel
			}
			u.status.Set(status)
			u.detail.Set(detail)
		})
	}()
}

// updateCheckResult 检查更新结果到弹窗状态的纯映射（可单测）。
func updateCheckResult(cur string, rel *update.Release, err error) (status, detail string) {
	if err != nil {
		if errors.Is(err, update.ErrRateLimited) {
			return "error", "检查失败，请求太频繁，稍后再试。\n" + err.Error()
		}
		return "error", "检查失败，网络可能不通，稍后再试。\n" + err.Error()
	}
	if !update.Newer(cur, rel.Tag) {
		return "latest", fmt.Sprintf("当前 %s 已是最新版（最新发布 %s）。", cur, rel.Tag)
	}
	return "available", ""
}

// downloadUpdate 下载选中的包并校验，成功提示手动替换。
func (a *app) downloadUpdate(asset update.Asset) {
	u := a.upd
	rel := u.rel
	if rel == nil || u.status.Peek() == "downloading" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.status.Set("downloading")
	u.progress.Set(0)
	u.detail.Set(asset.Name)
	go func() {
		defer recoverPanic("下载更新")
		dir := filepath.Join(filepath.Dir(a.settingsPath), "update")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			// 不回退 Downloads 等世界可读目录放更新包。
			mygo.RunOnMain(func() {
				u.status.Set("error")
				u.detail.Set("更新目录建不了：" + err.Error())
			})
			return
		}
		lastReport := time.Time{}
		path, err := update.Download(ctx, asset.URL, dir, asset.Name, func(done, total int64) {
			if total > 0 && (done >= total || time.Since(lastReport) >= 150*time.Millisecond) {
				lastReport = time.Now()
				p := float64(done) / float64(total)
				mygo.RunOnMain(func() { u.progress.Set(p) })
			}
		})
		if err != nil {
			mygo.RunOnMain(func() {
				if ctx.Err() != nil {
					u.status.Set("available")
					u.detail.Set("已取消下载。")
					return
				}
				u.status.Set("error")
				u.detail.Set("下载失败，稍后再试。\n" + err.Error())
			})
			return
		}
		if verr := update.VerifyAsset(ctx, rel.Assets, asset.Name, path); verr != nil {
			os.Remove(path)
			mygo.RunOnMain(func() {
				u.status.Set("error")
				u.detail.Set(verr.Error() + "，下载包已删除，不要用它替换。")
			})
			return
		}
		mygo.RunOnMain(func() {
			u.donePath = path
			u.progress.Set(1)
			u.status.Set("done")
			u.detail.Set(path)
		})
	}()
}

// updateDialog 升级弹窗，挂在设置窗口。
func (a *app) updateDialog() {
	u := a.upd
	ui.Dialog(u.open, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM), s.MaxWidth(480))
		panel.Children(func() {
			ui.Dynamic(func() {
				switch u.status.Get() {
				case "checking":
					ui.Text("检查更新").Style(dlgTitle)
					ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
						spinner("正在检查更新")
						ui.Text("正在检查更新…").Style(s.FontSize(textBody), s.TextColor(cText))
					})
				case "latest":
					ui.Text("已是最新版").Style(dlgTitle)
					ui.Text(u.detail.Get()).Style(s.FontSize(textBody), s.TextColor(cText))
					a.updateCloseBtn("好")
				case "available":
					rel := u.rel
					ui.Text("发现新版 " + rel.Tag).Style(dlgTitle)
					body := strings.TrimSpace(rel.Body)
					if len([]rune(body)) > 600 {
						body = string([]rune(body)[:600]) + "…"
					}
					if body != "" {
						ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.updScroll).
							Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
							ui.Text(body).Style(s.FontSize(textBody), s.TextColor(cMuted), gutterRight(a.updScroll, 0))
						})
					}
					if d := u.detail.Get(); d != "" {
						ui.Text(d).Style(s.FontSize(textCaption), s.TextColor(cMuted))
					}
					assets := update.PickAssets(runtime.GOOS, rel.Tag, rel.Assets)
					if len(assets) == 0 {
						ui.Text("这个版本没有当前平台的包。").
							Style(s.FontSize(textBody), s.TextColor(cText))
					}
					for _, asset := range assets {
						asset := asset
						label := "下载 " + asset.Name
						if strings.HasSuffix(asset.Name, ".zip") {
							label = "下载便携包（zip）"
						} else if strings.HasSuffix(asset.Name, "-setup.exe") {
							label = "下载安装包（setup.exe）"
						}
						ui.Button(label).Style(dlgBtnPrimary).OnClick(func() { a.downloadUpdate(asset) })
					}
					a.updateCloseBtn("稍后再说")
				case "downloading":
					ui.Text("正在下载").Style(dlgTitle)
					ui.Text(u.detail.Get()).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
					progressBar(u.progress.Get(), "下载更新进度")
					ui.Text(func() string {
						return fmt.Sprintf("%d%%", int(u.progress.Get()*100))
					}).Style(mono, s.FontSize(textBody), s.TextColor(cText))
					ui.Button("取消下载").Style(dlgBtn).OnClick(func() {
						if u.cancel != nil {
							u.cancel()
						}
					})
				case "done":
					ui.Text("下载完成，校验通过").Style(dlgTitle)
					ui.Text("文件在：\n"+u.detail.Get()+
						"\n\n手动替换：关掉 LiteShell，解压覆盖旧程序（安装包则直接运行安装），再重新打开。配置不受影响。").
						Style(s.FontSize(textBody), s.TextColor(cText))
					ui.Row().Style(s.Gap(space4)).Children(func() {
						ui.Button("打开所在文件夹").Style(dlgBtnPrimary).OnClick(func() {
							if err := mygo.Shell.OpenPath(filepath.Dir(u.donePath)); err != nil {
								a.alertsSet.errorRaw("打开失败", errHuman, err.Error())
							}
						})
						ui.Button("好").Style(dlgBtn).AutoFocus().OnClick(func() { u.open.Set(false) })
					})
				case "error":
					ui.Text("更新没成").Style(dlgTitle)
					ui.Text(u.detail.Get()).Style(s.FontSize(textBody), s.TextColor(cText))
					a.updateCloseBtn("好")
				}
			})
		})
	})
}

func (a *app) updateCloseBtn(label string) {
	ui.Button(label).Style(dlgBtn).AutoFocus().OnClick(func() { a.upd.open.Set(false) })
}
