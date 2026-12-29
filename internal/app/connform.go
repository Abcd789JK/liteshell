// 连接编辑表单与转发规则编辑。
package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const formGroupNew = "\x00new"

func (a *app) formJumpLabel(v string) string {
	if v == "" {
		return "不用跳板（直连）"
	}
	if c := a.cfg.Find(v); c != nil {
		return c.Name
	}
	return "（已删除的连接）"
}

// credEntryMissing 凭据库里没有可用条目（没存或端点对不上）。
// 其他错误（凭据库不可用）不算缺失，占位不误报、保存/连接时另报。
func credEntryMissing(err error) bool {
	return errors.Is(err, credstore.ErrNotFound) ||
		errors.Is(err, credstore.ErrEndpointMismatch)
}

// formPasswordPlaceholder 密码框占位：没保存密码时明说要填，
// 不拿「留空不改」误导副本取消补填后回来编辑的用户。
func formPasswordPlaceholder(needs, editing bool) string {
	switch {
	case needs:
		return "还没有保存的密码，填一下保存；留空则每次连接手输"
	case editing:
		return "留空不改已保存的密码"
	default:
		return "登录密码"
	}
}

func formProxyPasswordPlaceholder(needs, editing bool) string {
	switch {
	case needs:
		return "还没有保存的代理密码，需要就填一下"
	case editing:
		return "留空不改已保存的代理密码"
	default:
		return "代理密码"
	}
}

// openForm 打开新建（c 为 nil，可预选文件夹）或编辑连接的表单。
func (a *app) openForm(c *store.Connection, presetGroup string) {
	a.fwdWarnAck, a.hostWarnAck, a.proxyWarnAck = "", "", "" // 警告确认不跨表单复用
	a.editingID = ""
	a.formNeedsPassword, a.formNeedsProxyPassword = false, false
	a.formPage.Set(0)
	a.formErr.Set("")
	a.fName.Set("")
	a.fGroupSel.Set(presetGroup)
	a.fGroupNew.Set("")
	a.fHost.Set("")
	a.fPort.Set("22")
	a.fUser.Set("root")
	a.fNote.Set("")
	a.fAuth.Set(0)
	a.fPassword.Set("")
	a.fKeySel.Set("")
	a.fKeyPath.Set("")
	a.fJumpSel.Set("")
	a.fProxyType.Set("")
	a.fProxyHost.Set("")
	a.fProxyPort.Set("")
	a.fProxyUser.Set("")
	a.fProxyPassword.Set("")
	a.fwdRules = nil
	a.fwdSel.Set(-1)
	a.fwdEditOpen.Set(false)
	a.fwdVer.Set(a.fwdVer.Peek() + 1)
	if c != nil {
		a.editingID = c.ID
		a.fName.Set(c.Name)
		a.fGroupSel.Set(c.Group)
		a.fHost.Set(c.Host)
		a.fPort.Set(strconv.Itoa(c.Port))
		a.fUser.Set(c.User)
		a.fNote.Set(c.Note)
		a.fKeyPath.Set(c.KeyPath)
		if c.KeyID != "" {
			a.fKeySel.Set(c.KeyID)
			if a.cfg.FindKey(c.KeyID) == nil {
				// 登记已被删：下拉里留个占位，保存前必须重选。
				opts := append([]string(nil), a.formKeyOptions.Peek()...)
				a.formKeyOptions.Set(append(opts, c.KeyID))
			}
		}
		if c.Auth == store.AuthKey {
			a.fAuth.Set(1)
		}
		a.fJumpSel.Set(c.JumpID)
		a.fProxyType.Set(c.ProxyType)
		a.fProxyHost.Set(c.ProxyHost)
		if c.ProxyPort > 0 {
			a.fProxyPort.Set(strconv.Itoa(c.ProxyPort))
		}
		a.fProxyUser.Set(c.ProxyUser)
		a.fwdRules = append(a.fwdRules, c.Forwards...)
		a.fwdVer.Set(a.fwdVer.Peek() + 1)
		// 占位按凭据库实际条目判断：复制后取消补填、再回来编辑，
		// 没保存密码/代理密码就明说，不误报「留空不改已保存的」。
		if c.Auth == store.AuthPassword {
			_, err := credstore.GetBound(c.ID, connEndpoint(*c))
			a.formNeedsPassword = credEntryMissing(err)
		}
		if c.ProxyType != "" && c.ProxyUser != "" {
			_, err := credstore.GetProxyBound(c.ID, proxyEndpoint(*c))
			a.formNeedsProxyPassword = credEntryMissing(err)
		}
	}
	// 跳板候选：排除自己、已删除、自身带跳板的；当前跳板不在候选里
	// （后来被删/带跳板）留占位，保存时校验会拦。
	jumpOpts := []string{""}
	for _, cand := range a.cfg.JumpCandidates(a.editingID) {
		jumpOpts = append(jumpOpts, cand.ID)
	}
	if cur := a.fJumpSel.Peek(); cur != "" {
		found := false
		for _, o := range jumpOpts {
			if o == cur {
				found = true
			}
		}
		if !found {
			jumpOpts = append(jumpOpts, cur)
		}
	}
	a.formJumpOptions.Set(jumpOpts)
	a.formScroll.ScrollTo(0, 0)
	a.formOpen.Set(true)
}

// formGroupLabel 表单文件夹下拉的显示名。
func formGroupLabel(v string) string {
	switch v {
	case "":
		return "未分组"
	case formGroupNew:
		return "＋ 新建文件夹"
	default:
		return v
	}
}

// formKeyLabel 表单密钥下拉的显示名。
func (a *app) formKeyLabel(v string) string {
	if v == "" {
		// 空值即用下面路径行的密钥文件。
		return "密钥文件"
	}
	if e := a.cfg.FindKey(v); e != nil {
		return e.Name
	}
	return "（已删除的密钥）"
}

// proxyTypeLabel 代理类型下拉显示名。
func proxyTypeLabel(v string) string {
	switch v {
	case store.ProxySocks5:
		return "SOCKS5"
	case store.ProxyHTTP:
		return "HTTP"
	default:
		return "不使用"
	}
}

// formDialog 新建/编辑连接：左导航三页（连接/代理/隧道），底部按钮固定。
// 外壳照设置窗口：灰侧栏贴边、右侧白内容区，标题和底部按钮带分隔线。
func (a *app) formDialog() {
	ui.Dialog(a.formOpen, func(panel ui.Element) {
		// 面板限高限宽，小窗口时右页滚动、保存不被裁掉。
		// 内边距清零，侧栏才能贴边；留白由左右两列各自管。
		// 高 640：跳板机移代理页后连接页整页放得下，不出滚动条。
		panel.Style(dlgPanel, s.Width(660), s.MaxWidth(s.Percent(94)),
			s.Height(640), s.MaxHeight(s.Percent(96)), s.Padding(0), s.Gap(0))

		section := func(title string, build func()) {
			ui.Column().Style(s.Gap(space4)).Children(func() {
				ui.Text(title).Style(s.FontSize(textEmphasis), s.TextColor(cText))
				build()
			})
		}
		// 两列字段：标签在字段上方小字，列宽由调用方给（Grow 或定宽）。
		fieldCol := func(label string, col s.Attr, build func()) {
			ui.Column().Style(s.Gap(space2), s.MinWidth(0), col).Children(func() {
				ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
				build()
			})
		}
		colInput := func(label, key string, sig *ui.Signal[string], ph string) {
			fieldCol(label, s.Grow(1), func() {
				el := ui.TextInput(sig).Placeholder(ph).Label(key).
					Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
				if key == "名称" { // 表单第一个输入框，打开就能打字
					el.AutoFocus()
				}
				a.formEls[key] = el
			})
		}
		pair := func(build func()) {
			ui.Row().Style(s.Gap(space4), s.Align(s.Start)).Children(build)
		}

		pageConn := func() {
			ui.Column().Style(s.Gap(space5)).Children(func() {
				section("常规", func() {
					pair(func() {
						colInput("名称", "名称", a.fName, "可选")
						fieldCol("文件夹", s.Of(s.Width(160), s.NoShrink(true)), func() {
							a.formEls["文件夹"] = ui.SelectNamed(a.fGroupSel, a.formGroupOptions, formGroupLabel).Label("文件夹").
								Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
						})
					})
					ui.Show(func() bool { return a.fGroupSel.Get() == formGroupNew }, func() {
						pair(func() {
							ui.Box().Style(s.Grow(1), s.MinWidth(0))
							// 新文件夹名放右列，贴着上面的文件夹下拉，左右边缘对齐。
							fieldCol("新文件夹", s.Of(s.Width(160), s.NoShrink(true)), func() {
								a.formEls["新文件夹"] = ui.TextInput(a.fGroupNew).Placeholder("文件夹名").Label("新文件夹").
									Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
							})
						})
					})
					pair(func() {
						colInput("主机", "主机", a.fHost, "IP 或域名")
						// 端口定宽靠右，左边缘和上面文件夹对齐。
						fieldCol("端口", s.Of(s.Width(160), s.NoShrink(true)), func() {
							a.formEls["端口"] = ui.TextInput(a.fPort).Placeholder("22").Label("端口").
								Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
						})
					})
					fieldCol("备注", s.Width(s.Fill), func() {
						a.formEls["备注"] = ui.TextArea(a.fNote).Placeholder("可选").
							Lines(2, 2).Label("备注").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), s.Height(58), s.Padding(8, 10))
					})
				})
				section("认证", func() {
					pair(func() {
						fieldCol("认证方法", s.Grow(1), func() {
							ui.Row().Children(func() {
								segmented(a.fAuth, "认证方式", "密码", "密钥")
							})
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0))
					})
					ui.Show(func() bool { return a.fAuth.Get() == 0 }, func() {
						ph := formPasswordPlaceholder(a.formNeedsPassword, a.editingID != "")
						// 用户名、密码上下排左列宽（与名称/主机同宽）：和密钥模式
						// （用户名行 + 路径行）同高，切换不跳；满宽没必要，内容都短。
						ui.Column().Style(s.Gap(space4)).Children(func() {
							pair(func() {
								colInput("用户名", "用户名", a.fUser, "root")
								ui.Box().Style(s.Width(160), s.NoShrink(true))
							})
							pair(func() {
								fieldCol("密码", s.Grow(1), func() {
									a.formEls["密码"] = ui.TextInput(a.fPassword).Password(true).Placeholder(ph).Label("密码").
										Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
								})
								ui.Box().Style(s.Width(160), s.NoShrink(true))
							})
						})
						ui.Text("保存在系统凭据库。").Style(smallText)
					}, func() {
						pair(func() {
							colInput("用户名", "用户名", a.fUser, "root")
							fieldCol("私钥", s.Of(s.Width(160), s.NoShrink(true)), func() {
								ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
									// 定宽 86 装「密钥文件」：弹性宽会被下拉的固有最小宽撑破 160 列。
									a.formEls["私钥"] = ui.SelectNamed(a.fKeySel, a.formKeyOptions, a.formKeyLabel).Label("私钥").
										Style(inputStyle, s.Width(86), s.MinWidth(0), s.NoShrink(true))
									ui.Button("密钥管理").Style(btn, s.Width(68), s.Padding(0), s.NoShrink(true)).OnClick(a.openKeyWindow)
								})
							})
						})
						ui.Show(func() bool { return a.fKeySel.Get() == "" }, func() {
							fieldCol("路径", s.Width(s.Fill), func() {
								ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
									a.formEls["路径"] = ui.TextInput(a.fKeyPath).Placeholder("私钥文件路径").Label("私钥路径").
										Style(inputStyle, s.Grow(1), s.MinWidth(0), mono)
									// 与「密钥管理」同宽 68，上下两按钮左边缘对齐。
									ui.Button("选择…").Style(btn, s.Width(68), s.Padding(0), s.NoShrink(true)).OnClick(a.pickKey)
								})
							})
						})
					})
				})
			})
		}

		pageProxy := func() {
			ui.Column().Style(s.Gap(space5)).Children(func() {
				section("代理", func() {
					pair(func() {
						fieldCol("类型", s.Grow(1), func() {
							a.formEls["代理类型"] = ui.SelectNamed(a.fProxyType, a.formProxyOptions, proxyTypeLabel).Label("代理类型").
								Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0))
					})
					ui.Text("和跳板机同时用时，代理在最外层。").Style(smallText)
					ui.Show(func() bool { return a.fProxyType.Get() != "" }, func() {
						ui.Column().Style(s.Gap(space4)).Children(func() {
							pair(func() {
								colInput("地址", "代理地址", a.fProxyHost, "127.0.0.1")
								// 端口定宽靠右，和连接页端口同规格。
								fieldCol("端口", s.Of(s.Width(160), s.NoShrink(true)), func() {
									a.formEls["代理端口"] = ui.TextInput(a.fProxyPort).Placeholder("7890").Label("代理端口").
										Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
								})
							})
							ph := formProxyPasswordPlaceholder(a.formNeedsProxyPassword, a.editingID != "")
							pair(func() {
								colInput("用户名", "代理用户", a.fProxyUser, "可选")
								// 密码定宽靠右，和连接页密码列同规格。
								fieldCol("密码", s.Of(s.Width(160), s.NoShrink(true)), func() {
									a.formEls["代理密码"] = ui.TextInput(a.fProxyPassword).Password(true).Placeholder(ph).Label("代理密码").
										Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
								})
							})
							ui.Text("保存在系统凭据库。").Style(smallText)
						})
					})
				})
				section("跳板机", func() {
					// 跳板机占左半列，与代理类型同宽同左缘，右半留空。
					// 节标题已是「跳板机」，下拉不再带同名小标签。
					pair(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							a.formEls["跳板机"] = ui.SelectNamed(a.fJumpSel, a.formJumpOptions, a.formJumpLabel).Label("跳板机").
								Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0))
					})
				})
			})
		}

		pageTunnel := func() {
			ui.Column().Style(s.Gap(space4)).Children(func() {
				ui.Text("隧道").Style(s.FontSize(textEmphasis), s.TextColor(cText))
				ui.Text("连接时启动，断开时停止。").Style(smallText)
				// 表格：边框圆角，空白点击取消选中，行点击选中、双击编辑。
				ui.Column().Style(s.Background(cPanel), s.BorderWidth(1), s.BorderColor(cBorder),
					s.Radius(radiusControl), s.MinHeight(220)).OnClick(func() { a.fwdSel.Set(-1) }).Children(func() {
					ui.Row().Style(s.Height(28), s.Padding(0, space5), s.Gap(space4), s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider),
						s.Radius(radiusControl, radiusControl, 0, 0)).Children(func() {
						head := s.Of(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1), s.NoShrink(true))
						ui.Text("类型").Style(head, s.Width(64))
						ui.Text("监听").Style(head, s.Grow(1), s.MinWidth(0))
						ui.Text("转发到").Style(head, s.Grow(1), s.MinWidth(0))
						ui.Text("启用").Style(head, s.Width(40), s.TextAlign(s.Center))
					})
					ui.Dynamic(func() {
						a.fwdVer.Get()
						if len(a.fwdRules) == 0 {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center),
								s.Padding(space6)).Children(func() {
								ui.Text("还没有隧道。").Style(smallText)
							})
							return
						}
						for i, r := range a.fwdRules {
							i, r := i, r
							ui.Row().Style(s.Dynamic(func() s.Attr {
								base := s.Of(s.Direction(s.Horizontal), s.Height(32), s.Padding(0, space5),
									s.Gap(space4), s.Align(s.Center), s.Cursor(s.CursorPointer),
									s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider),
									s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
								if a.fwdSel.Get() == i {
									return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
								}
								return base
							})).Focusable().Role(ui.RoleButton).Label(fwdTypeLabel(r.Type) + "隧道 " + fwdListenText(r)).
								Checked(a.fwdSel.Get() == i).
								OnClick(func() { a.clickFwdRow(i) }).
								Children(func() {
									cell := s.Of(s.FontSize(textBody), s.TextColor(cText), s.MaxLines(1))
									ui.Text(fwdTypeLabel(r.Type)).Style(cell, s.Width(64), s.NoShrink(true))
									ui.Text(fwdListenText(r)).Style(cell, mono, s.FontSize(textCaption), s.Grow(1), s.MinWidth(0)).TooltipTruncated()
									ui.Text(fwdTargetText(r)).Style(cell, mono, s.FontSize(textCaption), s.Grow(1), s.MinWidth(0)).TooltipTruncated()
									ui.Row().Style(s.Width(40), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
										a.fwdCheck(i, r)
									})
								})
						}
					})
				})
				ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
					ui.Button("添加...").Style(btn).OnClick(func() { a.openFwdEdit(-1) })
					ui.Dynamic(func() {
						a.fwdVer.Get()
						sel := a.fwdSel.Get()
						has := sel >= 0 && sel < len(a.fwdRules)
						ui.Button("编辑...").Style(btn).Disabled(!has).OnClick(func() {
							if has {
								a.openFwdEdit(sel)
							}
						})
						ui.Button("移除").Style(btn).Disabled(!has).OnClick(func() {
							if has {
								a.fwdRules = append(a.fwdRules[:sel], a.fwdRules[sel+1:]...)
								a.fwdSel.Set(-1)
								a.fwdVer.Set(a.fwdVer.Peek() + 1)
							}
						})
					})
				})
				ui.Text("修改在下次连接时生效。").Style(smallText)
			})
		}

		pages := []struct {
			name string
			icon *ui.SVG
		}{{"连接", iconServer}, {"代理", iconForward}, {"隧道", iconTransfer}}
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			// 左导航照设置窗口：156 宽灰侧栏贴边、行高 26；已配置的页带提示。
			// 顶部内边距 15，让首行中心和右侧标题中心对齐；左圆角跟弹窗。
			ui.Column().Style(s.Width(156), s.NoShrink(true), s.Height(s.Fill),
				s.Padding(15, space4, space5), s.Gap(space1),
				s.Background(cMaterial), s.BorderWidth(0, 1, 0, 0), s.BorderColor(cBorder),
				s.Radius(radiusPanel, 0, 0, radiusPanel)).Children(func() {
				for i, pg := range pages {
					i, pg := i, pg
					ui.Row().Style(s.Dynamic(func() s.Attr {
						base := s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, 12, 0, 10), s.Gap(space4),
							s.Align(s.Center), s.Radius(radiusSmall), s.Cursor(s.CursorPointer),
							s.FontSize(textBody), s.TextColor(cText), s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)),
							s.BorderWidth(1), s.BorderColor(s.Transparent))
						if a.formPage.Get() == i {
							return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)), s.TextColor(cAccent))
						}
						return base
					})).Focusable().Role(ui.RoleButton).Label(pg.name).
						OnClick(func() { a.formPage.Set(i) }).
						Children(func() {
							ui.Box().Style(s.Width(2), s.Height(16), s.Radius(1), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									if a.formPage.Get() == i {
										return s.Background(cAccent)
									}
									return s.Background(s.Transparent)
								}))
							ui.Icon(iconSized(pg.icon, 15)).Style(s.FontSize(textTitle), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									if a.formPage.Get() == i {
										return s.TextColor(cAccent)
									}
									return s.TextColor(cMuted)
								}))
							ui.Text(pg.name).Style(s.MaxLines(1), s.NoShrink(true))
							ui.Spacer()
							// 已配置提示：代理用圆点，隧道用条数。
							ui.Show(func() bool { return i == 1 && (a.fProxyType.Get() != "" || a.fJumpSel.Get() != "") }, func() {
								ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true),
									s.Background(cAccent))
							})
							ui.Show(func() bool { a.fwdVer.Get(); return i == 2 && len(a.fwdRules) > 0 }, func() {
								ui.Text(func() string {
									a.fwdVer.Get()
									return strconv.Itoa(len(a.fwdRules))
								}).Style(smallText, s.NoShrink(true))
							})
						})
				}
			})
			// 右内容区：标题行带分隔线，右页滚动，错误和底部按钮在滚动区外固定。
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
				s.Padding(18, 18, 14), s.Gap(space5)).Children(func() {
				ui.Row().Style(s.Padding(0, 0, space4, 0),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
					ui.Text(func() string {
						if a.editingID == "" {
							return "新建连接"
						}
						return "编辑连接"
					}).Style(dlgTitle)
				})
				ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.formScroll).
					Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
					ui.Column().Style(gutterRight(a.formScroll, 0), s.Justify(s.Start)).Children(func() {
						ui.DynamicOn(a.formPage.Get, func(page int) {
							switch page {
							case 1:
								pageProxy()
							case 2:
								pageTunnel()
							default:
								pageConn()
							}
						})
					})
				})
				ui.Show(func() bool { return a.formErr.Get() != "" }, func() {
					ui.Text(func() string { return a.formErr.Get() }).
						Style(s.FontSize(textBody), s.TextColor(cRed))
				})
				dlgFooter(func() {
					ui.Button("取消").Style(dlgBtn).OnClick(func() { a.formOpen.Set(false) })
					ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveForm)
				})
			})
		})
	})
	a.fwdEditDialog()
}

// clickFwdRow 单击选中隧道行，400ms 内第二次点击打开编辑。
func (a *app) pickKey() {
	parent := a.connWin
	if parent == nil {
		parent = a.win
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: "选私钥文件"})
	if err == nil && len(paths) > 0 {
		a.fKeyPath.Set(paths[0])
	}
}

// connErrorRaw 同 connError，带原始错误块。
func (a *app) connErrorRaw(title, body, raw string) {
	if a.connWin != nil && !a.connWin.IsDestroyed() {
		a.alertsConn.errorRaw(title, body, raw)
		return
	}
	errorDialogRaw(title, body, raw)
}

// formFail 表单校验失败：内联红字 + 切到出错字段所在页并聚焦，不弹窗打断。
func (a *app) formFail(field, msg string) {
	a.formErr.Set(msg)
	page := 0
	if strings.HasPrefix(field, "代理") {
		page = 1
	} else if field == "转发" || strings.Contains(msg, "转发") {
		page = 2
	}
	a.formFocusPage(page, func() ui.Element { return a.formEls[field] })
}

// formFocusPage 切到表单页并聚焦字段；换页后字段要下一帧才建好，延一帧聚焦。
func (a *app) formFocusPage(page int, getEl func() ui.Element) {
	focus := func() {
		if getEl == nil {
			return
		}
		if el := getEl(); el.Valid() { // 字段没登记/已销毁（零值）不聚焦
			el.Focus()
		}
	}
	if a.formPage.Peek() == page {
		focus()
		return
	}
	a.formPage.Set(page)
	ui.AfterFrame(focus)
}

// saveForm 校验并保存连接，密码进系统凭据库，配置文件不存密码。
// 凭据库不可用时连接照存、密码不存，连接时手输（Linux 无
// Secret Service 的降级路径）；配置保存失败则凭据和内存一起回滚。
func (a *app) saveForm() {
	a.formErr.Set("")
	port, err := strconv.Atoi(strings.TrimSpace(a.fPort.Peek()))
	if err != nil {
		a.formFail("端口", "端口要填数字。")
		return
	}
	group := a.fGroupSel.Peek()
	if group == formGroupNew {
		group = strings.TrimSpace(a.fGroupNew.Peek())
		if group == "" {
			a.formFail("新文件夹", "文件夹名不能为空，填个名字或选已有文件夹。")
			return
		}
	}
	c := store.Connection{
		ID: a.editingID, Name: strings.TrimSpace(a.fName.Peek()),
		Group: group, Host: strings.TrimSpace(a.fHost.Peek()),
		Port: port, User: strings.TrimSpace(a.fUser.Peek()),
		Note: normalizeNote(a.fNote.Peek()), Auth: store.AuthPassword,
	}
	if old := a.cfg.Find(a.editingID); old != nil {
		c.Deleted = old.Deleted
	}
	if c.Name == "" {
		c.Name = c.Host
	}
	c.JumpID = a.fJumpSel.Peek()
	c.ProxyType = a.fProxyType.Peek()
	if c.ProxyType != "" {
		c.ProxyHost = strings.TrimSpace(a.fProxyHost.Peek())
		c.ProxyUser = strings.TrimSpace(a.fProxyUser.Peek())
		pp, err := strconv.Atoi(strings.TrimSpace(a.fProxyPort.Peek()))
		if err != nil {
			a.formFail("代理端口", "代理端口要填数字。")
			return
		}
		c.ProxyPort = pp
	}
	// 隧道规则弹窗里已校验，保存时再兜底校验一遍（含监听端口冲突在 Validate 里）。
	for i, r := range a.fwdRules {
		if err := r.Validate(); err != nil {
			a.formErr.Set("第 " + strconv.Itoa(i+1) + " 条隧道：" + err.Error() + "，点编辑改好再保存。")
			a.fwdSel.Set(i)
			a.formPage.Set(2)
			return
		}
	}
	// 非回环监听警告：局域网可达，动态 SOCKS 无认证更危险。
	// 第一次点保存只警告，再点一次才真保存。
	var warnSig string
	for _, r := range a.fwdRules {
		if !r.Disabled && !sshconn.IsLoopbackListen(r.ListenAddr) {
			warnSig += fmt.Sprintf("%q|%q|%q|%d;", a.editingID, r.Type, r.ListenAddr, r.ListenPort)
		}
	}
	if warnSig != "" && a.fwdWarnAck != warnSig {
		a.fwdWarnAck = warnSig
		a.formErr.Set("有转发监听在非本机地址上，局域网里其他设备能连进来（动态 SOCKS 无认证，能经服务器访问其内网）。确认要这样保存，再点一次保存。")
		a.formPage.Set(2)
		return
	}
	// 主机/用户/端口变了但密码框留空 = 旧密码会发给新主机，先警告。
	if old := a.cfg.Find(a.editingID); old != nil && a.fAuth.Peek() != 1 &&
		a.fPassword.Peek() == "" &&
		(old.Host != c.Host || old.Port != c.Port || old.User != c.User) {
		sig := fmt.Sprintf("%q|%q|%d|%q>%q|%d|%q", a.editingID, old.Host, old.Port, old.User, c.Host, c.Port, c.User)
		if a.hostWarnAck != sig {
			a.hostWarnAck = sig
			a.formErr.Set("主机地址改了，密码框留空会把原来保存的密码发给新主机。确认是同一台机器，再点一次保存；要换密码就填新密码。")
			a.formPage.Set(0)
			return
		}
	}
	// 代理地址变了但密码框留空 = 旧密码会发给新代理，先警告。
	if old := a.cfg.Find(a.editingID); old != nil && c.ProxyType != "" &&
		a.fProxyPassword.Peek() == "" && c.ProxyUser != "" &&
		(old.ProxyType != c.ProxyType || old.ProxyHost != c.ProxyHost ||
			old.ProxyPort != c.ProxyPort || old.ProxyUser != c.ProxyUser) {
		sig := fmt.Sprintf("%q|%q|%q|%d|%q>%q|%q|%d|%q", a.editingID, old.ProxyType, old.ProxyHost, old.ProxyPort, old.ProxyUser, c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser)
		if a.proxyWarnAck != sig {
			a.proxyWarnAck = sig
			a.formErr.Set("代理地址改了，密码框留空会把原来保存的代理密码发给新代理。确认是同一个代理的密码，再点一次保存；要换密码就填新密码。")
			a.formPage.Set(1)
			return
		}
	}
	c.Forwards = append(c.Forwards, a.fwdRules...)
	if a.fAuth.Peek() == 1 {
		c.Auth = store.AuthKey
		if sel := a.fKeySel.Peek(); sel != "" {
			if a.cfg.FindKey(sel) == nil {
				a.formFail("私钥", "选的登记密钥已被删除，重新选一把或手动填路径。")
				return
			}
			c.KeyID = sel
		} else {
			c.KeyPath = strings.TrimSpace(a.fKeyPath.Peek())
		}
	}
	if c.ID == "" {
		id, err := store.NewID()
		if err != nil {
			a.connErrorRaw("生成 ID 失败", errHuman, err.Error())
			return
		}
		c.ID = id
	}
	if err := c.Validate(); err != nil {
		a.formFail(formFieldFor(err.Error()), err.Error()+"，改好再保存。")
		return
	}
	if err := a.cfg.ValidateJump(c.ID, c.JumpID); err != nil {
		a.formFail("跳板机", err.Error()+"。")
		return
	}
	snap := a.cfgSnapshot()
	password := a.fPassword.Peek()
	var txn credTxn
	credWritten, credDegraded := false, false
	var credErr error
	// 降级删除旧条目延到配置保存成功后：保存失败时旧配置+旧密码仍一致，
	// 不会先删旧密码再回滚配置把旧密码弄丢。
	var degradedDeletes []func()
	if a.fAuth.Peek() != 1 && password != "" {
		var terr error
		txn, terr = beginCredTxn(c.ID)
		if terr != nil {
			a.connErrorRaw("读不到旧密码", "系统凭据库读失败，为防覆盖旧密码本次没保存。", terr.Error())
			return
		}
		if err := credstore.SetBound(c.ID, connEndpoint(c), password); err != nil {
			credDegraded, credErr = true, err
			degradedDeletes = append(degradedDeletes, func() {
				if derr := credstore.Delete(c.ID); derr != nil {
					a.connErrorRaw("旧密码可能还留着", "新密码没存上、旧密码也没删掉，下次连接可能把旧密码发给新主机。去系统凭据库手动删掉这条。", derr.Error())
				}
			})
		} else {
			credWritten = true
		}
	}
	proxyPassword := a.fProxyPassword.Peek()
	var proxyTxn credTxn
	proxyWritten := false
	if c.ProxyType != "" && c.ProxyUser != "" && proxyPassword != "" {
		var terr error
		proxyTxn, terr = beginProxyCredTxn(c.ID)
		if terr != nil {
			if credWritten {
				if rerr := txn.rollback(); rerr != nil {
					a.connErrorRaw("旧密码恢复失败", "去系统凭据库手动核对这条连接的密码。", rerr.Error())
				}
			}
			a.connErrorRaw("读不到旧代理密码", "系统凭据库读失败，为防覆盖旧代理密码本次没保存。", terr.Error())
			return
		}
		if err := credstore.SetProxyBound(c.ID, proxyEndpoint(c), proxyPassword); err != nil {
			credDegraded, credErr = true, err
			degradedDeletes = append(degradedDeletes, func() {
				if derr := credstore.DeleteProxyPassword(c.ID); derr != nil {
					a.connErrorRaw("旧代理密码可能还留着", "新代理密码没存上、旧的也没删掉，下次连接可能把旧代理密码发给新代理。去系统凭据库手动删掉这条。", derr.Error())
				}
			})
		} else {
			proxyWritten = true
		}
	}
	if group != "" {
		_ = a.cfg.AddGroup(group)
	}
	a.cfg.Upsert(c)
	if err := a.saveCfgErr(); err != nil {
		a.restoreCfg(snap)
		if credWritten {
			if rerr := txn.rollback(); rerr != nil {
				a.connErrorRaw("旧密码恢复失败", "配置没保存、旧密码也没恢复，去系统凭据库手动核对这条连接的密码。", rerr.Error())
			}
		}
		if proxyWritten {
			if rerr := proxyTxn.rollback(); rerr != nil {
				a.connErrorRaw("旧代理密码恢复失败", "配置没保存、旧代理密码也没恢复，去系统凭据库手动核对。", rerr.Error())
			}
		}
		errorDialogRaw("保存配置失败", errHuman, err.Error())
		return
	}
	for _, del := range degradedDeletes {
		del()
	}
	if c.Auth == store.AuthKey {
		// 切到密钥登录就清掉旧密码条目，失败只提醒不挡保存。
		if err := credstore.Delete(c.ID); err != nil {
			a.connErrorRaw("旧密码没删掉", errHuman, err.Error())
		}
	}
	if (c.ProxyType == "" || c.ProxyUser == "") && snap.Find(c.ID) != nil {
		// 保存后不用代理/代理无用户名才清旧代理密码（打开表单取消不删、新连接不删）。
		if err := credstore.DeleteProxyPassword(c.ID); err != nil {
			a.connErrorRaw("旧代理密码没删掉", errHuman, err.Error())
		}
	}
	a.selected.Set(c.ID)
	a.connSelGroup.Set("")
	a.formNeedsPassword, a.formNeedsProxyPassword = false, false
	a.fPassword.Set("")
	a.fProxyPassword.Set("")
	a.formOpen.Set(false)
	if credDegraded {
		a.connErrorRaw("密码没存进系统凭据库",
			"连接已保存。系统凭据库不可用（Linux 需要 gnome-keyring 或 kwallet 这类 Secret Service），密码没有保存、也不会写进文件；每次连接时会让你手输。",
			credErr.Error())
	}
}

// normalizeNote 备注两行输入存回单行：换行等空白压成一个空格，列表显示不乱。
func normalizeNote(v string) string { return strings.Join(strings.Fields(v), " ") }

// formFieldFor 按校验错误文案猜出错字段，给聚焦用。
func formFieldFor(msg string) string {
	switch {
	case strings.Contains(msg, "转发"):
		return "转发"
	case strings.Contains(msg, "名称"):
		return "名称"
	case strings.Contains(msg, "代理地址"):
		return "代理地址"
	case strings.Contains(msg, "代理端口"):
		return "代理端口"
	case strings.Contains(msg, "代理"):
		return "代理地址"
	case strings.Contains(msg, "主机"):
		return "主机"
	case strings.Contains(msg, "端口"):
		return "端口"
	case strings.Contains(msg, "用户名"):
		return "用户名"
	case strings.Contains(msg, "密钥"), strings.Contains(msg, "私钥"):
		return "私钥"
	}
	return ""
}

// doSoftDelete 软删除：标记隐藏，密码和最近记录保留，可恢复。
