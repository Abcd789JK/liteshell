// 主窗口布局与终端区。
package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/shellcwd"
	"github.com/Abcd789JK/liteshell/internal/termscheme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// invalidateMain 强制主窗口再画一帧：分隔条拖动改高度后虚拟表格
// 要下一帧才按新高度建行，空闲时帧循环停住会留空白带，补一帧。
func (a *app) invalidateMain() {
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
}

// focusWindow 把窗口提到前面并聚焦；窗口还没建或已销毁就跳过。
func focusWindow(w *mygo.Window) {
	if w != nil && !w.IsDestroyed() {
		w.Focus()
	}
}

func (a *app) view() {
	installThemes()
	a.clampLayout()
	ui.Shortcut(ui.Ctrl, ui.KeyJ, a.toggleBottom) // 收起/展开底栏，终端内由 wireTermKeys 拦截
	ui.Shortcut(0, ui.KeyF6, func() { a.cycleFocus(1) })
	ui.Shortcut(ui.Shift, ui.KeyF6, func() { a.cycleFocus(-1) })
	// 左侧整列监控，右边终端 + 底部三页签；连接管理在独立窗口。
	// 双击分隔条按当前窗口大小用默认比例公式恢复这一栏。
	left, _, _ := a.defaultLayout()
	a.leftSplit = ui.Split(a.leftW, a.monitorPane, a.rightPane).
		Reset(left)
	// 组合约束：文件表保底 480（+面板内边距 24），监控+目录树不能挤掉它。
	a.leftSplit.LimitsFunc(func(room float32) ui.SplitLimits {
		return ui.SplitLimits{FirstMin: 170, FirstMax: 420, SecondMin: a.treeW.Peek() + 504}
	})
	a.leftSplit.Style(fill, s.Background(cWindow))
	a.nameDialog()
	a.cmdDialogs()
	a.deleteFileDialog()
	a.rmDialog()
	a.chmodDialog()
	a.sysInfoDialog()
	a.passwordPromptDialog()
	a.alertsMain.mount()
	alertDialog(a.confirmOpen, "发送这条命令？", func() string { return "这条带 ⚠️，多半是删除类操作，确认再发。" },
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "发送", Destructive: true, OnClick: func() { a.confirmPendingCmd() }})
	alertDialog(a.closeTabOpen, "关闭这个标签？",
		func() string {
			if a.closeTabTarget != nil {
				return "「" + a.closeTabTarget.title + "」会断开连接。"
			}
			return ""
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "关闭", Destructive: true, OnClick: func() {
			if a.closeTabTarget != nil {
				a.closeTab(a.closeTabTarget)
				a.closeTabTarget = nil
			}
		}})
}

// tabScrollAnim 标签溢出滚动动画，reduced-motion 时框架自动瞬时。
var tabScrollAnim = ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut}

// clampLayout 窗口缩小时钳回监控+目录树，文件表保底 480；只改显示信号。
func (a *app) clampLayout() {
	w, _ := a.currentWinSize()
	a.clampLayoutFor(w)
}

func (a *app) clampLayoutFor(w int) {
	// 最小化/恢复过渡时窗口宽会短暂变小（甚至 160），不能拿它钳
	// 分区尺寸——钳了就永久变样，恢复后也回不来。小于最小窗宽
	// 900 的一律不当真。
	if w < 900 {
		return
	}
	maxSum := float32(w) - 504
	if maxSum < 310 {
		maxSum = 310
	}
	left, tree := a.leftW.Peek(), a.treeW.Peek()
	if left+tree <= maxSum {
		return
	}
	// 先缩目录树到 110，再缩监控到 170。
	if tree > 110 {
		tree = max(110, maxSum-left)
	}
	if left+tree > maxSum {
		left = max(170, maxSum-tree)
	}
	a.leftW.Set(left)
	a.treeW.Set(tree)
}

// cycleFocus F6 在终端→命令框→底栏→文件工具栏→监控列→工具栏间
// 轮换焦点，不动 shell 的 Tab。
func (a *app) cycleFocus(dir int) {
	// 底栏整藏（无页签）或文件区无会话时，跳过对应焦点区。
	for {
		a.focusZone = (a.focusZone + dir + 6) % 6
		if a.focusZone == 1 && a.activeTab.Peek() == "" {
			continue
		}
		if (a.focusZone == 2 || a.focusZone == 3) && !a.bottomVisible() {
			continue
		}
		if a.focusZone == 3 && !a.fileReady.Peek() {
			continue
		}
		if a.focusZone == 5 && !a.bottomVisible() {
			continue // 无页签时左上连接管理按钮不显示
		}
		break
	}
	switch a.focusZone {
	case 1:
		a.cmdInputEl.Focus()
	case 2:
		a.bottomTabEl.Focus()
	case 3:
		if a.bottomHidden.Peek() {
			a.toggleBottom()
		}
		a.bottomTab.Set(bottomFiles)
		a.fileAddrEl.Focus()
	case 4:
		a.monitorEl.Focus()
	case 5:
		a.toolbarEl.Focus()
	default:
		a.termEl.Focus()
	}
}

// pwPromptResult 手输密码结果：ok=false 是取消/Esc/关窗，
// ok=true 且 pw 为空是用户确认用空密码连接，两者不能混。
type pwPromptResult struct {
	pw string
	ok bool
}

// promptPassword 连接时手输密码（没存密码或系统凭据库不可用），
// 后台 goroutine 调用，阻塞等用户输入。
// 返回 (密码, 是否勾了保存, 是否确认)；保存动作由调用方做。
func (a *app) promptPassword(title, body string) (string, bool, bool) {
	if a.closed.Load() {
		return "", false, false
	}
	a.pwPromptMu.Lock()
	defer a.pwPromptMu.Unlock()
	if a.closed.Load() {
		return "", false, false
	}
	result := make(chan pwPromptResult, 1)
	runOnMain(func() {
		a.pwPromptTitle, a.pwPromptBody = title, body
		a.pwPromptText.Set("")
		a.pwPromptSave.Set(false)
		a.pwPromptResult = result
		focusWindow(a.win)
		a.pwPromptOpen.Set(true)
	})
	select {
	case r := <-result:
		save := false
		runOnMain(func() { save = a.pwPromptSave.Peek() })
		return r.pw, r.ok && r.pw != "" && save, r.ok
	case <-a.pwCancel: // 关窗统一唤醒回取消，不占住 pwPromptMu
		return "", false, false
	}
}

// passwordPromptDialog 手输密码弹窗，只在主窗口挂一份。
func (a *app) passwordPromptDialog() {
	finish := func(pw string, ok bool) {
		ch := a.pwPromptResult
		a.pwPromptResult = nil
		a.pwPromptOpen.Set(false)
		a.pwPromptText.Set("")
		if ch != nil {
			ch <- pwPromptResult{pw: pw, ok: ok}
		}
	}
	// Esc/点外关掉弹窗算取消，别让等密码的 goroutine 挂住。
	ui.Effect(func() {
		if !a.pwPromptOpen.Get() && a.pwPromptResult != nil {
			finish("", false)
		}
	})
	ui.Dialog(a.pwPromptOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text(a.pwPromptTitle).Style(dlgTitle)
		ui.Text(a.pwPromptBody).Style(bodyText)
		ui.TextInput(a.pwPromptText).Password(true).Placeholder("输入密码").
			OnSubmit(func() { finish(a.pwPromptText.Peek(), true) }).Label("密码").
			Style(inputStyle, s.Width(s.Fill)).AutoFocus()
		ui.Checkbox(a.pwPromptSave, "保存密码到系统凭据库，下次不用再输")
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { finish("", false) })
			ui.PrimaryButton("连接").Style(dlgBtnPrimary).
				OnClick(func() { finish(a.pwPromptText.Peek(), true) })
		})
	})
}

// applyShellDir 用监控合并 exec 带回的 CWD 段更新终端 shell 当前目录
// （不改服务器配置，靠 /proc 找兄弟进程），目录变了才让 SFTP 面板跟随，
// 手动导航不会被立刻拽回去。监控 goroutine 调用，标签字段回主线程写。
func (a *app) applyShellDir(t *tab, snap sessSnap, shellPID int, out string) {
	dir, pid, ok := shellcwd.Pick(shellcwd.Parse(out), shellPID)
	if !ok {
		return
	}
	a.onMainIfCurrent(t, snap, func() {
		if dir == t.shellDir {
			return // 期间重连换了会话，这次结果作废
		}
		t.shellDir, t.shellPID = dir, pid
		t.termDir = dir
		if a.followCd.Peek() && dir != t.fileDir {
			a.loadDirMode(t, dir, navFresh)
		}
	})
}

// clickConn 单击选中，400ms 内第二次点击算双击直接连接（已删除的不连）。

func (a *app) bottomVisible() bool {
	return len(a.tabs.Get()) > 0
}

// rightPane 右边：标签栏 + 终端 + 命令框，下方底部面板（文件/传输/命令）。
// 无页签时底栏整藏；展开/收起与所选页签状态不动，有页签原样恢复。
func (a *app) rightPane() {
	// 底栏高度变化（拖分隔条/收起展开）后补一帧，文件行按新高度填满。
	ui.Effect(func() {
		a.sftpH.Get()
		a.invalidateMain()
	})
	ui.DynamicOn(a.bottomVisible, func(visible bool) {
		if !visible {
			ui.Column().Style(fill).Children(a.termPane)
			return
		}
		_, bottom, _ := a.defaultLayout()
		a.bottomSplit = ui.SplitVertical(a.sftpH, a.termPane, a.bottomPane).Second().
			// 限值动态读收起状态：收起时下限同步降到页签条高 37 且锁死
			// （拖不动），不然分隔条把高度钳回 120、页签条下留空白带。
			LimitsFunc(func(room float32) ui.SplitLimits {
				if a.bottomHidden.Peek() {
					return ui.SplitLimits{FirstMin: 220, SecondMin: bottomBarH, SecondMax: bottomBarH}
				}
				return ui.SplitLimits{FirstMin: 220, SecondMin: 100, SecondMax: 900}
			}).
			Reset(bottom)
		a.bottomSplit.Style(fill)
	})
}

func (a *app) termPane() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// 工具栏位置常驻预留：未连接时是空灰条，连接时标签直接填进来，
		// 下面内容不跳。子元素未连接时全藏。
		ui.Row().Style(bar).Children(func() {
			// 无页签时左上不显示（与底栏同一口径），入口在快速连接卡片
			// 标题行/空状态；连上后有标签缩成图标给标签让地方。
			ui.Dynamic(func() {
				if !a.bottomVisible() {
					return
				}
				if len(a.tabs.Get()) > 0 {
					a.iconBtnSized(iconFolder, "连接管理", 24, func() bool { return true }, a.openConnWindow, &a.toolbarEl)
				} else {
					ui.Button("连接管理").Style(btn).Ref(&a.toolbarEl).OnClick(a.openConnWindow)
				}
			})
			// 标签溢出指示：左边还有标签才出左箭头，右边同理，
			// 点箭头滚一截。没溢出时不占位。
			ui.Show(func() bool { return a.tabScroll.X() > 1 }, func() {
				a.iconBtn(iconChevL, "向左滚标签", func() bool { return true }, func() {
					a.tabScroll.ScrollTo(max(a.tabScroll.X()-240, 0), 0, tabScrollAnim)
				})
			})
			// 标签区横向滚动：开十几个也不挤左右按钮；滚动条隐藏，
			// 滚轮在标签区上直接横向滚（触控板横滑/Shift+滚轮框架自带）。
			ui.Row().Style(s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0),
				s.Gap(space3), s.Align(s.Center)).ScrollbarStyle(thinScrollbar).
				Scrollbars(false).TrackScroll(a.tabScroll).
				OnScroll(func(ev ui.ScrollEvent) bool {
					dx, dy := ev.Distance()
					if dx == 0 && dy != 0 {
						a.tabScroll.ScrollTo(a.tabScroll.X()+dy, 0)
						return true
					}
					return false
				}).Children(func() {
				ui.For(a.tabs, func(t *tab) string { return t.id }, func(t *tab) {
					ui.Row().Ref(&t.chip).Group().Style(s.Dynamic(func() s.Attr {
						if a.activeTab.Get() == t.id {
							// 激活标签不只靠颜色：强调色边框 + 底部加粗。
							return s.Of(tabChipOn, s.BorderWidth(1, 1, 2, 1), s.BorderColor(cAccent))
						}
						return tabChip
					}), s.NoShrink(true)).Focusable().Role(ui.RoleTab).Checked(a.activeTab.Get() == t.id).
						ContextMenu(func(m *ui.Menu) { a.tabMenu(m, t) }).
						Label(func() string {
							if t.exited.Get() {
								return t.title + "，已断开"
							}
							return t.title
						}).
						OnClick(func() { a.setActive(t.id) }).
						Children(func() {
							// 状态圆点：绿已连接、红已断开、蓝连接中，不占额外行。
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									switch {
									case t.reconnecting != nil && t.reconnecting.Get():
										return s.Background(cAccent)
									case t.exited.Get():
										return s.Background(cRed)
									default:
										return s.Background(cGreen)
									}
								}))
							// 激活标签图标上苹果蓝，非激活灰（macOS 27 激活态上色）。
							ui.Icon(iconSized(iconServer, 14)).Style(s.FontSize(textEmphasis), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									if a.activeTab.Get() == t.id {
										return s.TextColor(cAccent)
									}
									return s.TextColor(cMuted)
								}))
							ui.Text(func() string {
								if t.reconnecting != nil && t.reconnecting.Get() {
									return t.title + "（连接中…）"
								}
								if t.exited.Get() {
									return t.title + "（已断开）"
								}
								return t.title
							}).Style(s.MaxLines(1), s.NoShrink(true))
							ui.Row().Style(tabClose, s.Dynamic(func() s.Attr {
								if a.activeTab.Get() == t.id {
									return s.Opacity(1)
								}
								return s.Opacity(0)
							})).Focusable().Role(ui.RoleButton).Label("关闭标签 " + t.title).
								OnClick(func() { a.closeTabUI(t) }).
								Children(func() { ui.Icon(iconSized(iconClose, 12)).Style(s.FontSize(textCaption)) })
						})
				})
			})
			// 激活标签变了（或新开标签）滚入可见区；只在变化时滚，
			// 不和用户手动横滚打架。
			ui.AfterFrame(func() {
				id := a.activeTab.Peek()
				// 箭头显隐会挤窄标签区，算进 key 让下一帧再滚一次，
				// 激活标签不被裁掉右缘。
				key := id + "/" + strconv.Itoa(len(a.tabs.Peek())) +
					"/" + strconv.FormatBool(a.tabScroll.X() > 1) +
					"/" + strconv.FormatBool(a.tabScroll.MaxX()-a.tabScroll.X() > 1)
				if id == "" || key == a.tabRevealed {
					return
				}
				if t := a.tabByID(id); t != nil {
					a.tabRevealed = key
					t.chip.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true, Animation: &tabScrollAnim})
				}
			})
			ui.Show(func() bool { return a.tabScroll.MaxX()-a.tabScroll.X() > 1 }, func() {
				a.iconBtn(iconChevR, "向右滚标签", func() bool { return true }, func() {
					a.tabScroll.ScrollTo(min(a.tabScroll.X()+240, a.tabScroll.MaxX()), 0, tabScrollAnim)
				})
			})
			// 拨号在后台跑，成功才出标签；期间工具栏转圈报名字，
			// 不然点了连接像没反应。失败弹窗时一并消失。
			ui.Show(func() bool { return len(a.connecting.Get()) > 0 }, func() {
				ui.Row().Style(s.Gap(space3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					spinner("正在连接")
					ui.Text(func() string {
						names := a.connecting.Get()
						if len(names) == 0 {
							return ""
						}
						if len(names) > 1 {
							return fmt.Sprintf("正在连接 %s 等 %d 台…", names[0], len(names))
						}
						return "正在连接 " + names[0] + "…"
					}).Style(muted, s.FontSize(textCaption), s.MaxLines(1)).Role(ui.RoleStatus)
				})
			})
		})
		a.findBar()
		// 终端贴边填满右区，不留灰边；文字内边距在终端区里留。
		// 快速连接态仍是灰底白卡片，免得白面板被框一圈。
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Dynamic(func() s.Attr {
			if a.activeTab.Get() == "" {
				return s.Of(s.Padding(0), s.Background(cPanel))
			}
			return s.Of(s.Padding(0), s.Background(cWindow))
		})).Children(func() {
			ui.DynamicOn(func() string {
				ver := 0
				if a.termVer != nil {
					ver = a.termVer.Get()
				}
				return a.activeTab.Get() + "/" + strconv.Itoa(ver)
			}, func(key string) {
				id, _, _ := strings.Cut(key, "/")
				t := a.tabByID(id)
				if t == nil {
					a.connPicker()
					return
				}
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Gap(0)).Children(func() {
					// 重连中状态条：蓝底转圈，贴边整条。单纯断开不显示横幅，
					// 重连走命令栏「重新连接」按钮或页签右键。
					ui.Dynamic(func() {
						reconn := t.reconnecting != nil && t.reconnecting.Get()
						auto := 0
						if t.autoAttempt != nil {
							auto = t.autoAttempt.Get()
						}
						if !reconn && auto == 0 {
							return
						}
						msg := reconnectStatusText(reconn, auto, t.reconnectErrNow(), t.manualDiscNow())
						ui.Row().Style(s.Gap(space3), s.Align(s.Center), s.Padding(6, space4),
							s.Background(cInfoBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cInfoBorder)).Children(func() {
							spinner("正在重连")
							ui.Text(msg).Style(s.FontSize(textCaption), s.TextColor(cAccent), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).Role(ui.RoleStatus)
							if !reconn && a.canReconnect(t) {
								ui.Button("立即重连").Style(btn, s.Height(26), s.Padding(0, space4), s.FontSize(textCaption)).
									OnClick(func() { a.reconnectTab(t) })
							}
						})
					})
					// 下内边距 0：命令胶囊上下留白各 6，终端再垫 8 上边就明显宽一截。
					ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(space4, space4, 0, space4),
						s.Dynamic(func() s.Attr {
							a.setVer.Get() // 配色变了卡片底色跟着变
							return s.Background(s.Hex(termscheme.Lookup(a.effectiveScheme(a.getSettings())).Background))
						})).Children(func() {
						terminal.View(t.term).Style(fill).Ref(&a.termEl).Focus()
					})
				})
			})
		})
		// 命令框属于终端列、贴终端底部（照 FinalShell），宽度跟终端列走，
		// 不横跨监控栏和底部面板；补全/历史都向上弹，不被底部面板挡。
		// 没标签（快速连接）时隐藏，没终端可发，留着只占地方。
		ui.Show(func() bool { return a.activeTab.Get() != "" }, func() {
			a.commandBar()
		})
	})
}

// sendQuick 快捷命令，带 ⚠️ 的先确认。
