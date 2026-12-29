// 左上监控面板：版式参考 FinalShell/Finallyshell，每 2 秒采一次当前标签。
// 历史图每标签各自一份（网络/延迟各 60 点），切标签不串。
package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/shellcwd"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// monRowH 监控小表行高：20，照 FinalShell 表格行高。
const monRowH = 20

// diskRowH 磁盘行高：文字 17 + 间隔 1 + 用量细条 3 + 底边框 1。
const diskRowH = 22

// monView 是一次监控快照，界面只读它。
type monView struct {
	host    string // IP/主机，空为未连接
	status  string // 已断开/采集失败等说明，正常为空
	stale   bool   // status 是数据过期提示（次要色，不用红字）
	uptime  string
	load    [3]float64
	hasData bool

	cpuPct   float64
	cpuKnown bool
	memPct   float64
	memText  string
	swapPct  float64
	swapText string

	procs []monitor.Proc

	iface      string
	ifaces     []monitor.IfaceRate // 全部网卡速率，下拉每行显示
	rxRate     float64
	txRate     float64
	rateKnown  bool
	ratesKnown bool // 本轮有差值基线（hasPrev），切网卡时 rateKnown 跟它走
	netRx      []float64
	netTx      []float64
	netMax     float64
	netTimes   []time.Time          // 与 netRx/netTx 等长，悬停浮层显示时刻
	hists      map[string]ifaceHist // 各网卡自己的速率历史，切网卡立刻换图

	latencyMs float64
	latKnown  bool
	latHist   []float64
	latMax    float64
	latTimes  []time.Time

	disks    []monitor.Disk
	services []monitor.Service
	histCap  int
}

// monState 是每标签的采样状态，只在 monitorLoop 里访问。
// ifaceHist 一块网卡的速率历史快照（显示用）。
type ifaceHist struct {
	rx, tx []float64
	times  []time.Time
	max    float64
}

type ifaceHistState struct {
	rx, tx *monitor.History
	times  []time.Time
}

type monState struct {
	gen      int64 // 所属会话代数，变了整份重置，不拿旧机器数据算速率
	prev     monitor.Sample
	prevAt   time.Time
	hasPrev  bool
	hists    map[string]*ifaceHistState // 按网卡分开记，切换不混图
	latHist  *monitor.History
	latTimes []time.Time
	disks    []monitor.Disk    // 上次慢频采到的磁盘，快频轮沿用
	services []monitor.Service // 上次慢频采到的服务状态，快频轮沿用
	diskAt   time.Time         // 上次采磁盘的时间，零值为还没采过
	fails    int               // 连续采集失败次数，成功清零
	lastGood *monView          // 上次成功快照，失败时继续显示不闪断开态
}

// ensureGen 代数变了整份重置采样状态（prev/历史/磁盘/服务/上次快照），
// 重连后首轮不与旧会话算假尖峰，失败不显示旧机器数据。
func (st *monState) ensureGen(gen int64, histCap int) {
	if st.gen == gen && st.hists != nil && st.latHist != nil {
		return
	}
	*st = monState{
		gen:     gen,
		hists:   map[string]*ifaceHistState{},
		latHist: monitor.NewHistory(histCap),
	}
}

// diskInterval 磁盘慢频间隔：变化慢，30 秒采一轮够了。
const diskInterval = 30 * time.Second

func (a *app) mon() *monView {
	if v := a.monData.Get(); v != nil {
		return v
	}
	return &monView{}
}

// applyIfaceToView 把快照切到指定网卡：速率与历史都用已采到的数据，
// 立刻生效；原快照不改（缓存还要用）。
func applyIfaceToView(v *monView, sel string) *monView {
	out := *v
	out.iface = monitor.PickIface(v.ifaces, sel)
	out.rxRate, out.txRate, out.rateKnown = 0, 0, false
	for _, r := range v.ifaces {
		if r.Name == out.iface {
			// 没差值基线时速率是 0 占位，不冒充已知速率。
			out.rxRate, out.txRate, out.rateKnown = r.RxPerSec, r.TxPerSec, v.ratesKnown || v.rateKnown
		}
	}
	if h, ok := v.hists[out.iface]; ok {
		out.netRx, out.netTx, out.netTimes, out.netMax = h.rx, h.tx, h.times, h.max
	} else {
		out.netRx, out.netTx, out.netTimes, out.netMax = nil, nil, nil, 0
	}
	return &out
}

func (a *app) monitorPane() {
	a.setVer.Get()              // 密度变了重画行高
	a.monDraws = a.monDraws[:0] // 重建面板时清旧绘图引用，不只增不减
	ui.Column().Style(pane, s.Padding(5, 2, 4, 4), s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
		// 不设「监控」标题，IP 行直接顶上；状态说明有才出柔和圆角提示条。
		ui.Dynamic(func() {
			if st := a.mon().status; st != "" {
				bg, bdr, iconColor, textColor := cErrBg, cErrBorder, cRed, cRed
				if a.mon().stale {
					bg, bdr, iconColor, textColor = cWarnBg, cWarnBorder, cOrange, cOrange
				}
				ui.Row().Style(s.Gap(space3), s.Align(s.Center), s.Margin(0, 0, space2, 0),
					s.Padding(6, space4), s.Background(bg),
					s.BorderWidth(1), s.BorderColor(bdr), s.Radius(radiusControl)).Children(func() {
					ui.Icon(iconSized(iconInfo, 14)).Style(s.FontSize(textCaption), s.TextColor(iconColor), s.NoShrink(true))
					ui.Text(st).Style(s.FontSize(textCaption), s.TextColor(textColor), s.MaxLines(1),
						s.Grow(1), s.MinWidth(0)).Role(ui.RoleStatus)
				})
			}
		})
		// 未连接时呈现安静居中的空状态，避免满屏「— / 暂无数据 / 空图框」。
		ui.DynamicOn(func() bool { return a.mon().host != "" }, func(connected bool) {
			a.monDraws = a.monDraws[:0] // 切换连接态重建时清旧绘图引用
			if !connected {
				emptyState(iconActivity, "未连接", "", nil)
				return
			}
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.monScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				// Height Fill 让内容至少撑满视口，磁盘区 Grow 吃掉剩余高度；
				// 矮窗口内容超高时列自然变高、外层滚动，磁盘区保最小高。
				ui.Column().Style(s.Gap(5), gutterRight(a.monScroll, 0),
					s.Height(s.Fill)).Children(func() {
					a.monitorBody()
				})
			})
		})
	})
	// 网卡选择变了落盘，并立刻用已采到的速率与该网卡历史刷新显示，
	// 不等下一轮 SSH 采集（全采一轮要几秒）；程序同步同值不触发。
	ui.Effect(func() {
		sel := a.monIfaceSel.Get()
		if sel != a.getSettings().MonitorIface {
			a.updateSettings(func(st *settings.Settings) { st.MonitorIface = sel })
			if v := a.monData.Peek(); v != nil && v.hasData {
				a.monData.Set(applyIfaceToView(v, sel))
			}
			a.wakeMonitorLight()
		}
	})
	// 数据变了重画条和图（Draw 不订阅信号，靠 Effect 触发 Repaint）。
	ui.Effect(func() {
		a.monData.Get()
		for _, el := range a.monDraws {
			if el != nil {
				el.Repaint()
			}
		}
	})
}

func (a *app) monitorBody() {
	// IP - 地址 + 复制图标一排，「系统信息」单独整行在下面。
	ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
		ui.Text(func() string {
			if h := a.mon().host; h != "" {
				return "IP - " + h
			}
			return "IP - 未连接"
		}).Style(mono, s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated()
		a.iconBtn(iconCopy, "复制 IP", func() bool { return a.mon().host != "" }, func() {
			if h := a.monData.Peek(); h != nil && h.host != "" {
				mygo.Clipboard.WriteText(h.host)
			}
		})
	})
	ui.Row().Style(btn, s.Direction(s.Horizontal), s.Height(26), s.Width(s.Fill),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
		Ref(&a.monitorEl).Focusable().Role(ui.RoleButton).Label("系统信息详情").
		Disabled(func() bool { return !a.mon().hasData }).
		OnClick(func() {
			if a.mon().hasData {
				a.showSysInfo()
			}
		}).
		Children(func() {
			ui.Text("系统信息")
		})
	// 运行时间 · 负载一行次要字，窄列省略。
	ui.Text(func() string {
		if v := a.mon(); v.hasData {
			return fmt.Sprintf("运行 %s · 负载 %.2f / %.2f / %.2f", v.uptime, v.load[0], v.load[1], v.load[2])
		}
		return "运行 — · 负载 —"
	}).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated()
	// CPU / 内存 / 交换条
	a.usageBar("CPU", cBarCPU, func(v *monView) (float64, bool, string) {
		return v.cpuPct, v.cpuKnown, ""
	})
	a.usageBar("内存", cBarMem, func(v *monView) (float64, bool, string) {
		return v.memPct, v.hasData, v.memText
	})
	a.usageBar("交换", cBarSwap, func(v *monView) (float64, bool, string) {
		return v.swapPct, v.hasData, v.swapText
	})
	// 端口转发状态：有规则才占位，失败红字一行一条。
	ui.Dynamic(func() {
		tab := a.active()
		if tab == nil || len(tab.forwards) == 0 {
			return
		}
		a.monDivider()
		ui.Text("端口转发").Style(smallText, s.MaxLines(1))
		for _, st := range tab.forwards {
			st := st
			text, color := st.Rule.Short(), cMuted
			if st.Rule.Disabled {
				text += " · 未启用"
			} else if st.Active {
				text += " · 运行中"
				if !sshconn.IsLoopbackListen(st.Rule.ListenAddr) {
					text += " · 非本机监听，局域网可达"
					color = cRed
				}
			} else {
				text += " · 失败"
				color = cRed
			}
			ui.Text(text).Style(s.FontSize(textCaption), s.TextColor(color),
				s.MaxLines(1), s.Ellipsis("…")).Tooltip(st.Err)
		}
	})
	a.monDivider()
	// 进程表
	// 表头与数据列同宽：内存、CPU 固定宽，命令吃剩余，表头压在数据正上方。
	// 点内存/CPU 切排序，当前列带 ↓；命令列不可点。
	byCPU := a.procSortCPU.Get()
	a.tableHead([]tableCol{
		{label: "进程"},
		{label: "内存", width: procMemW, alignEnd: true, active: !byCPU, onClick: func() { a.setProcSort(false) }},
		{label: "CPU", width: procCPUW, alignEnd: true, active: byCPU, onClick: func() { a.setProcSort(true) }},
	}, nil)
	ui.Column().Style(s.Gap(0)).Children(func() {
		ui.Dynamic(func() {
			procs := a.mon().procs
			if len(procs) == 0 {
				ui.Text("暂无数据").Style(emptyText)
				return
			}
			for _, p := range procs {
				p := p
				cpu := "—"
				if p.CPU >= 0 {
					cpu = fmt.Sprintf("%.1f", p.CPU)
				}
				// 无斑马底，只靠细分隔线；进程名在左吃剩余，数值右对齐成列。
				ui.Row().Style(a.monRow(false)).Children(func() {
					ui.Text(p.Name).Style(bodyText, s.FontSize(textCaption), s.Basis(0), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(p.Name)
					ui.Text(monitor.Compact(float64(p.RSSKB)*1024)).
						Style(mono, s.FontSize(textCaption), s.TextColor(cText), s.Width(procMemW), s.NoShrink(true), s.MaxLines(1), s.TextAlign(s.End))
					ui.Text(cpu).Style(mono, s.FontSize(textCaption), s.TextColor(cText), s.Width(procCPUW), s.NoShrink(true), s.MaxLines(1), s.TextAlign(s.End))
				})
			}
		})
	})
	a.monDivider()
	// 网络速率 + 网卡选择 + 历史图
	ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
		ui.Text(func() string {
			if v := a.mon(); v.rateKnown {
				return "↑" + monitor.Compact(v.txRate)
			}
			return "↑—"
		}).Style(mono, s.FontSize(textEmphasis), s.TextColor(cChartTxText), s.MaxLines(1), s.NoShrink(true))
		ui.Text(func() string {
			if v := a.mon(); v.rateKnown {
				return "↓" + monitor.Compact(v.rxRate)
			}
			return "↓—"
		}).Style(mono, s.FontSize(textEmphasis), s.TextColor(cChartRxText), s.MaxLines(1), s.NoShrink(true))
		ui.Row().Style(s.Grow(1))
		a.ifaceSelect()
	})
	// 两图上方各一行说明，结构一致：左标签、右峰值，不再三处各说一遍。
	a.chartCaption(func() {
		chartDot(cChartTx)
		ui.Text("上行").Style(smallText, s.NoShrink(true), s.MaxLines(1))
		chartDot(cChartRx)
		ui.Text("下行").Style(smallText, s.NoShrink(true), s.MaxLines(1))
	}, func() string {
		if v := a.mon(); v.netMax > 0 {
			return "峰值 " + monitor.Compact(v.netMax) + "/s"
		}
		return ""
	})
	a.chartBox(42, a.drawNetChart, a.monHoverNet,
		func() int { return len(a.mon().netRx) },
		func(i int) []tipLine {
			v := a.mon()
			if i < 0 || i >= len(v.netRx) || i >= len(v.netTx) {
				return nil
			}
			lines := []tipLine{{cMuted, tipTime(v.netTimes, i)}}
			lines = append(lines,
				tipLine{cChartRx, "下行 " + monitor.Compact(v.netRx[i]) + "/s"},
				tipLine{cChartTx, "上行 " + monitor.Compact(v.netTx[i]) + "/s"})
			return lines
		})
	a.monDivider()
	a.chartCaption(func() {
		ui.Text("延迟").Style(smallText, s.NoShrink(true), s.MaxLines(1))
		ui.Text(func() string {
			if v := a.mon(); v.latKnown {
				return fmt.Sprintf("%.0fms", v.latencyMs)
			}
			return "—"
		}).Style(mono, s.FontSize(textEmphasis), s.NoShrink(true), s.MaxLines(1),
			s.Dynamic(func() s.Attr { return s.TextColor(latencyColor(a.mon())) }))
	}, func() string {
		if v := a.mon(); v.latMax > 0 {
			return fmt.Sprintf("峰值 %.0fms", v.latMax)
		}
		return ""
	})
	a.chartBox(32, a.drawLatChart, a.monHoverLat,
		func() int { return len(a.mon().latHist) },
		func(i int) []tipLine {
			v := a.mon()
			if i < 0 || i >= len(v.latHist) {
				return nil
			}
			return []tipLine{
				{cMuted, tipTime(v.latTimes, i)},
				{cChartLat, fmt.Sprintf("延迟 %.0fms", v.latHist[i])},
			}
		})
	a.monDivider()
	// 磁盘表：全部挂载都列，撑满监控列剩余高度；装不下才表内滚动。
	// 最小高留表头+6 行，矮窗口靠外层滚动看全，不挤没上面内容。
	ui.Column().Style(s.Grow(1), s.MinHeight(20+6*diskRowH), s.Gap(space2)).Children(func() {
		a.tableHead([]tableCol{{label: "挂载路径"}, {label: "已用/总量", width: 96, alignEnd: true}}, a.diskScroll)
		ui.Dynamic(func() {
			disks := a.mon().disks
			if len(disks) == 0 {
				ui.Text("暂无数据").Style(emptyText)
				return
			}
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.diskScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(6*diskRowH)).Children(func() {
				ui.Column().Style(s.Gap(0), gutterRight(a.diskScroll, 0)).Children(func() {
					for _, d := range disks {
						d := d
						pct := 0.0
						if d.TotalKB > 0 {
							pct = float64(d.UsedKB) / float64(d.TotalKB) * 100
						}
						color, warn := cText, ""
						if pct >= 95 {
							color, warn = cRed, " !"
						} else if pct >= 85 {
							color, warn = cOrange, " !"
						}
						// 每行底部一条 3px 用量细条（全行一致，不只根目录）。
						ui.Column().Style(s.Height(diskRowH), s.Gap(1),
							s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
							ui.Row().Style(s.Height(17), s.Gap(space2), s.Align(s.Center)).Children(func() {
								ui.Text(d.Mount).Style(mono, s.FontSize(textCaption), s.TextColor(cText),
									s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(d.Mount)
								ui.Text(monitor.DiskSize(float64(d.UsedKB)*1024)+"/"+
									monitor.DiskSize(float64(d.TotalKB)*1024)+warn).
									Style(mono, s.FontSize(textCaption), s.TextColor(color), s.Width(96), s.MaxLines(1),
										s.TextAlign(s.End))
							})
							// 磁盘行随数据重建自会重画，不登记 monDraws。
							ui.Box().Style(s.Width(s.Fill), s.Height(3)).Draw(func(p *ui.Painter, r ui.Rect) {
								p.Fill(r, cBarTrack, 1.5)
								if pct > 0 {
									w := r.W * float32(min(pct, 100)) / 100
									if w < 3 {
										w = 3
									}
									p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, diskBarColor(pct), 1.5)
								}
							})
						})
					}
				})
			})
		})
	})
}

// 进程表数值两列定宽，表头和数据共用，进程名列吃剩余。
const (
	procMemW = 52
	procCPUW = 40
)

type tableCol struct {
	label    string
	width    float32 // 0 为 Grow
	alignEnd bool    // 表头文字右对齐，压住右对齐的数字列
	active   bool    // 当前排序列，表头带 ↓
	onClick  func()  // 非空为可点表头（进程表排序）
}

// setProcSort 切进程排序并立即重排当前显示的进程；下一轮采集按新
// 排序取前 N（按 CPU 时不会漏内存小但 CPU 高的）。不落盘，重启回内存序。
func (a *app) setProcSort(byCPU bool) {
	if a.procSortCPU.Peek() == byCPU {
		return
	}
	a.procSortCPU.Set(byCPU)
	if v := a.monData.Peek(); v != nil && len(v.procs) > 0 {
		nv := *v
		nv.procs = append([]monitor.Proc(nil), v.procs...)
		sort.SliceStable(nv.procs, func(i, j int) bool {
			if byCPU && nv.procs[i].CPU != nv.procs[j].CPU {
				return nv.procs[i].CPU > nv.procs[j].CPU
			}
			return nv.procs[i].RSSKB > nv.procs[j].RSSKB
		})
		a.monData.Set(&nv)
		if t := a.active(); t != nil {
			t.monCache = &nv
		}
	}
}

// monDivider 监控各区块之间的细分隔线。
func (a *app) monDivider() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(cDivider))
}

// tableHead 监控小表表头；st 是表体内层滚动区，表头同步让位保末列对齐。
func (a *app) tableHead(cols []tableCol, st *ui.ScrollState) {
	ui.Row().Style(s.Height(20), gutterRight(st, 0), s.Gap(space2), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
		for _, c := range cols {
			label := c.label
			if c.active {
				label += " ↓"
			}
			style := s.Of(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
			if c.width > 0 {
				style = s.Of(style, s.Width(c.width))
			} else {
				style = s.Of(style, s.Basis(0), s.Grow(1), s.MinWidth(0))
			}
			if c.alignEnd {
				style = s.Of(style, s.TextAlign(s.End))
			}
			if c.onClick == nil {
				ui.Text(label).Style(style)
				continue
			}
			// 可点表头整格可点，悬停变底；宽度与数据列一致不挪位。
			ui.Row().Style(s.Width(c.width), s.Height(20), s.Align(s.Center),
				s.Radius(radiusSmall), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed))).
				Focusable().Role(ui.RoleButton).Label(func() string {
				if c.active {
					return "按" + c.label + "排序，当前降序"
				}
				return "按" + c.label + "排序"
			}()).Checked(c.active).
				Tooltip("按" + c.label + "排序").OnClick(c.onClick).
				Children(func() { ui.Text(label).Style(style) })
		}
	})
}

func (a *app) monRow(alt bool) s.Attr {
	row := s.Of(s.Direction(s.Horizontal), s.Height(monRowH), s.Gap(space2),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider))
	_ = alt
	return row
}

// usageBar 一条占用条：标签左、百分比和已用/总量右，条压成 6px 细条，
// 粉彩填充每项固定一色，≥90 变红并带「!」。
func (a *app) usageBar(label string, base s.Color, get func(*monView) (pct float64, known bool, right string)) {
	ui.Column().Style(s.Gap(space2)).Children(func() {
		// 百分比与已用/总量各定宽右对齐成列，三行数值右缘对齐；
		// CPU 无已用/总量，该列留空占位不挪位。
		ui.Row().Style(s.Align(s.Center), s.Gap(space2)).Children(func() {
			ui.Text(label).Style(smallText, s.MaxLines(1), s.Grow(1), s.MinWidth(0))
			ui.Text(func() string {
				pct, known, _ := get(a.mon())
				if !known {
					return "—"
				}
				text := fmt.Sprintf("%.0f%%", pct)
				if pct >= 90 {
					text += " !" // 告警不只靠变色，带标记
				}
				return text
			}).Style(mono, s.FontSize(textBody), s.TextColor(cText), s.Width(44),
				s.MaxLines(1), s.NoShrink(true), s.TextAlign(s.End))
			ui.Text(func() string {
				_, known, right := get(a.mon())
				if !known {
					return ""
				}
				return right
			}).Style(mono, s.FontSize(textBody), s.TextColor(cText), s.Width(84),
				s.MaxLines(1), s.NoShrink(true), s.TextAlign(s.End))
		})
		var box ui.Element
		ui.Box().Ref(&box).Style(s.Width(s.Fill), s.Height(6)).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, cBarTrack, 3)
			v := &monView{}
			if cur := a.monData.Peek(); cur != nil {
				v = cur
			}
			pct, known, _ := get(v)
			if known && pct > 0 {
				w := r.W * float32(min(pct, 100)) / 100
				if w < 6 {
					w = 6
				}
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, barColor(base, pct), 3)
			}
		})
		a.monDraws = append(a.monDraws, &box)
	})
}

// latencyColor 延迟状态色：<200 蓝灰，≥200 橙，≥500 红（小字对比度达标档）。
func latencyColor(v *monView) s.Color {
	if v == nil || !v.latKnown {
		return cChartLatText
	}
	switch {
	case v.latencyMs >= 500:
		return cRed
	case v.latencyMs >= 200:
		return cOrange
	default:
		return cChartLatText
	}
}

// diskBarColor 磁盘用量细条色：平时绿，70–90 橙、≥90 红警告。
func diskBarColor(pct float64) s.Color {
	switch {
	case pct >= 90:
		return cBarAlert
	case pct >= 70:
		return cBarSwap
	default:
		return cBarMem
	}
}

// ifaceSelect 网卡下拉：默认 eth0，可手动切换，每行带速率。
// 自绘触发框避开框架 Select 最小宽 140 把弹出层撑偏右的问题。
func (a *app) ifaceSelect() {
	sel := ui.SelectBaseOpen(a.monIfaceSel, a.monIfaceOpen)
	// 触发框给足长网卡名（veth100180i0 这类）的宽度，窄列时可收缩截断。
	sel.Trigger.Label("监控网卡").Style(s.Width(112), s.MinWidth(64), s.Shrink(1),
		s.Height(24), s.FontSize(textCaption), s.Padding(0, space1), s.Radius(radiusSmall),
		s.TextColor(cMuted), s.Hover(s.Background(cHover), s.TextColor(cText)),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Direction(s.Horizontal), s.Gap(space1), s.Align(s.Center),
		s.Justify(s.End), s.Cursor(s.CursorPointer)).Children(func() {
		ui.Text(func() string {
			// 显示实际在用的网卡（手动选的这台没有时是回退的那块）。
			if name := a.mon().iface; name != "" {
				return name
			}
			if v := a.monIfaceSel.Get(); v != "" {
				return v
			}
			return "eth0"
		}).Style(s.MaxLines(1), s.MinWidth(0))
		ui.Icon(iconSized(iconChevD, 12)).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.NoShrink(true))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(popoverPanel, s.Width(196), s.Padding(space2), s.Gap(space1))
		// Dynamic 订阅网卡列表：弹出期间采集到新网卡/切标签，
		// 列表随 monIfaces 更新，不停留在打开时的快照。
		ui.Dynamic(func() {
			for _, name := range a.monIfaces.Get() {
				name := name
				label := name
				sel.Item(name).Label(label).Checked(a.mon().iface == name).Style(s.Direction(s.Horizontal), s.Height(24),
					s.Padding(0, space4), s.Gap(space3), s.Align(s.Center), s.Radius(radiusSmall),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed))).Children(func() {
					ui.Row().Style(s.Width(12), s.NoShrink(true)).Children(func() {
						ui.Show(func() bool { return a.mon().iface == name }, func() {
							ui.Icon(iconSized(iconCheck, 12)).Style(s.FontSize(textCaption), s.TextColor(cAccent))
						})
					})
					ui.Text(label).Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MaxLines(1))
					ui.Text(func() string {
						for _, r := range a.mon().ifaces {
							if r.Name == name {
								return "↑" + monitor.Compact(r.TxPerSec) + " ↓" + monitor.Compact(r.RxPerSec)
							}
						}
						return ""
					}).Style(mono, s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1), s.NoShrink(true))
				})
			}
		})
	})
}

// chartCaption 图上方一行：左标签、右峰值。两图共用，同高、基线对齐，
// 标签和峰值同为 11px 次要字，左右缘和占用条、表头同一条线。
func (a *app) chartCaption(left func(), right func() string) {
	ui.Row().Style(s.Height(20), s.Gap(space3), s.Align(s.Baseline)).Children(func() {
		left()
		ui.Row().Style(s.Grow(1))
		ui.Text(right).Style(smallText, s.NoShrink(true), s.MaxLines(1), s.TextAlign(s.End))
	})
}

// tipLine 悬停浮层一行：色点色 + 文字。
type tipLine struct {
	color s.Color
	text  string
}

// tipTime 浮层时刻行；没采样时刻（旧缓存）时只写「采样点」。
func tipTime(times []time.Time, i int) string {
	if i >= 0 && i < len(times) && !times[i].IsZero() {
		return times[i].Format("15:04:05")
	}
	return "采样点"
}

// nearestChartIdx 鼠标 x 对应的最近采样点下标；x 为图内坐标，w 为图宽。
func nearestChartIdx(x, w float32, n int) int {
	if n <= 1 || w <= 1 {
		return 0
	}
	i := int(x/(w-1)*float32(n-1) + 0.5)
	if i < 0 {
		i = 0
	}
	if i > n-1 {
		i = n - 1
	}
	return i
}

// chartBox 历史图绘图区：悬停时最近采样点出标记（draw 里画）+ 数值浮层，
// 移开消失。浮层贴采样点上方，靠右半区时改贴右缘防溢出监控列。
func (a *app) chartBox(height float32, draw func(p *ui.Painter, r ui.Rect),
	hover *ui.Signal[int], count func() int, tip func(int) []tipLine) {
	var box ui.Element
	ui.Box().Style(s.Width(s.Fill), s.Padding(6, 6, 4, 6), s.Background(cWindow),
		s.Radius(radiusControl), s.BorderWidth(1), s.BorderColor(cDivider)).Children(func() {
		ui.Box().Ref(&box).Style(s.Width(s.Fill), s.Height(height)).Draw(draw).
			OnPointerMove(func(x, y float32) {
				n := count()
				if n == 0 {
					return
				}
				i := nearestChartIdx(x, box.Bounds().W, n)
				if hover.Peek() != i {
					hover.Set(i)
					box.Repaint()
				}
			}).
			OnHover(func(in bool) {
				if !in && hover.Peek() != -1 {
					hover.Set(-1)
					box.Repaint()
				}
			}).
			Children(func() {
				ui.Dynamic(func() {
					i, n := hover.Get(), count()
					lines := tip(i)
					if i < 0 || n == 0 || len(lines) == 0 {
						return
					}
					frac := float32(0)
					if n > 1 {
						frac = float32(i) / float32(n-1) * 100
					}
					style := s.Of(s.Position(s.Absolute), s.Top(float32(-(len(lines)*17 + 20))), s.Width(124),
						s.Padding(space3, space4), s.Gap(1), s.Background(cPanel),
						s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusSmall),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.16)}))
					if frac > 55 {
						style = s.Of(style, s.Right(s.Percent(100-frac)))
					} else {
						style = s.Of(style, s.Left(s.Percent(frac)))
					}
					ui.Column().Style(style).Children(func() {
						for _, ln := range lines {
							ln := ln
							ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
								chartDot(ln.color)
								ui.Text(ln.text).Style(mono, s.FontSize(textCaption),
									s.TextColor(cText), s.MaxLines(1), s.NoShrink(true))
							})
						}
					})
				})
			})
	})
	a.monDraws = append(a.monDraws, &box)
}

// drawHoverMark 悬停标记：竖线 + 曲线上圆点（白环衬底）。
func drawHoverMark(p *ui.Painter, r ui.Rect, pt [2]float32, c s.Color) {
	p.Line(pt[0], r.Y, pt[0], r.Y+r.H-1, 1, cMuted.Alpha(0.45))
	p.Fill(ui.Rect{X: pt[0] - 4, Y: pt[1] - 4, W: 8, H: 8}, cPanel, 4)
	p.Fill(ui.Rect{X: pt[0] - 3, Y: pt[1] - 3, W: 6, H: 6}, c, 3)
}

// chartDot 说明行里的小色点，和图线同色当图例。
func chartDot(c s.Color) {
	ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(c), s.NoShrink(true))
}

// chartPoints 历史点换算成图内坐标：铺满列宽、最新在右缘，
// 顶部留 2px 给线宽，底部压在基线上方 1px。
func chartPoints(r ui.Rect, vals []float64, scale float64) [][2]float32 {
	n := len(vals)
	pts := make([][2]float32, n)
	for i, v := range vals {
		x := r.X + r.W - 1
		if n > 1 {
			x = r.X + float32(i)*(r.W-1)/float32(n-1)
		}
		y := r.Y + r.H - 1 - float32(v/scale)*(r.H-3)
		pts[i] = [2]float32{x, y}
	}
	return pts
}

// drawArea 只画细线，不做面积填充。
func drawArea(p *ui.Painter, r ui.Rect, pts [][2]float32, c s.Color) {
	drawAreaLine(p, r, pts, c)
}

// drawChartGrid 极淡两条水平参考线 + 底基线。
func drawChartGrid(p *ui.Painter, r ui.Rect) {
	for _, frac := range []float32{0.33, 0.66} {
		y := r.Y + r.H*frac
		p.Line(r.X, y, r.X+r.W, y, 1, cBorder.Alpha(0.5))
	}
	p.Line(r.X, r.Y+r.H-0.5, r.X+r.W, r.Y+r.H-0.5, 1, cBorder)
}

// drawEndDot 最新点高光圆点：柔光晕 + 实心点，钳制在绘图区内不溢出边缘。
func drawEndDot(p *ui.Painter, r ui.Rect, pts [][2]float32, c s.Color) {
	if len(pts) == 0 {
		return
	}
	cx, cy := clampEndDot(r, pts[len(pts)-1])
	p.Fill(ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}, c.Alpha(0.22), 4)
	p.Fill(ui.Rect{X: cx - 2, Y: cy - 2, W: 4, H: 4}, c, 2)
}

// clampEndDot 把端点圆心钳进绘图区内缩 4 的范围，光晕不出界。
func clampEndDot(r ui.Rect, pt [2]float32) (float32, float32) {
	cx, cy := pt[0], pt[1]
	if r.W > 8 {
		cx = min(max(cx, r.X+4), r.X+r.W-4)
	}
	if r.H > 8 {
		cy = min(max(cy, r.Y+4), r.Y+r.H-4)
	}
	return cx, cy
}

// drawAreaLine 1.75 线宽折线 + 最新点圆点；单点画横线。
func drawAreaLine(p *ui.Painter, r ui.Rect, pts [][2]float32, c s.Color) {
	if len(pts) == 1 {
		p.Line(r.X, pts[0][1], r.X+r.W-1, pts[0][1], 1.75, c)
		drawEndDot(p, r, pts, c)
		return
	}
	p.StrokePolyline(pts, 1.75, c)
	drawEndDot(p, r, pts, c)
}

// drawNetChart 网络历史双线：上行蓝、下行绿，最新在右。
// 先铺两层填充再画两条线，线不被对方填充盖住。
func (a *app) drawNetChart(p *ui.Painter, r ui.Rect) {
	drawChartGrid(p, r)
	v := a.monData.Peek()
	if v == nil || len(v.netRx) == 0 {
		return
	}
	scale := max(v.netMax, 1024)
	rx := chartPoints(r, v.netRx, scale)
	tx := chartPoints(r, v.netTx, scale)
	drawAreaLine(p, r, rx, cChartRx)
	drawAreaLine(p, r, tx, cChartTx)
	if i := a.monHoverNet.Peek(); i >= 0 && i < len(rx) && i < len(tx) {
		drawHoverMark(p, r, rx[i], cChartRx)
		drawHoverMark(p, r, tx[i], cChartTx)
	}
}

// drawLatChart 延迟历史灰色细线面积图。
func (a *app) drawLatChart(p *ui.Painter, r ui.Rect) {
	drawChartGrid(p, r)
	v := a.monData.Peek()
	if v == nil || len(v.latHist) == 0 {
		return
	}
	pts := chartPoints(r, v.latHist, max(v.latMax, 10))
	drawArea(p, r, pts, cChartLat)
	if i := a.monHoverLat.Peek(); i >= 0 && i < len(pts) {
		drawHoverMark(p, r, pts[i], cChartLat)
	}
}

// showSysInfo 点「系统信息」：exec 一次拉取，弹窗两列键值显示。
func (a *app) showSysInfo() {
	t := a.active()
	if t == nil {
		return
	}
	snap := t.snapshot()
	if snap.sess == nil || !a.sysInfoBusy.CompareAndSwap(false, true) {
		return // 已有一次在拉，不重复起
	}
	seq := a.sysInfoSeq.Add(1)
	go func() {
		defer recoverPanic("系统信息")
		defer a.sysInfoBusy.Store(false)
		out, runErr := snap.sess.Run(monitor.SysInfoCommand)
		// 某个探针失败不全盘失败：有输出就先解析，拿到多少显示多少。
		info, err := monitor.ParseSysInfo(out)
		if err != nil {
			msg := "没能从服务器拿到系统信息。确认连接正常后，再点一次「系统信息」重试。"
			a.onMainIfCurrent(t, snap, func() {
				if a.sysInfoSeq.Load() != seq || a.active() != t {
					return // 已切标签/重连换会话，旧结果不弹窗
				}
				if runErr != nil {
					errorDialogRaw("系统信息拉取失败", msg, runErr.Error())
				} else {
					errorDialog("系统信息拉取失败", msg)
				}
			})
			return
		}
		a.onMainIfCurrent(t, snap, func() {
			if a.sysInfoSeq.Load() != seq || a.active() != t {
				return
			}
			a.sysInfoData.Set(&info)
			a.sysInfoScroll.ScrollTo(0, 0)
			a.sysInfoOpen.Set(true)
		})
	}()
}

func (a *app) sysInfoDialog() {
	ui.Dialog(a.sysInfoOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgL))
		ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
			ui.Text("系统信息").Style(dlgTitle, s.Grow(1))
			ui.Dynamic(func() {
				if info := a.sysInfoData.Get(); info != nil {
					copyBtn(info.Format())
				}
			})
		})
		// 行多时弹窗内滚动，有滚动条才让位不压值。
		ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.sysInfoScroll).Style(s.Width(s.Fill), s.MaxHeight(420)).Children(func() {
			ui.Column().Style(s.Gap(space4), gutterRight(a.sysInfoScroll, 0)).Children(func() {
				ui.Dynamic(func() {
					info := a.sysInfoData.Get()
					if info == nil {
						return
					}
					for _, r := range info.Rows() {
						r := r
						ui.Row().Style(s.Gap(space6)).Children(func() {
							ui.Text(r[0]).Style(s.Width(72), s.FontSize(textBody), s.TextColor(cMuted))
							ui.Text(r[1]).Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1))
						})
					}
				})
			})
		})
		ui.Row().Style(s.Gap(space4)).Children(func() {
			ui.Spacer()
			ui.Button("关闭").Style(dlgBtn).AutoFocus().
				OnClick(func() { a.sysInfoOpen.Set(false) })
		})
	})
}

// prevStale 上次采样是否过期：切走太久不算期间平均速率。
func prevStale(dt time.Duration, intervalSec int) bool {
	limit := 3 * time.Duration(intervalSec) * time.Second
	if limit < 10*time.Second {
		limit = 10 * time.Second
	}
	return dt > limit
}

// monStaleAfter 连续失败几次才提示数据过期：偶发一两次静默保留上次
// 数据（终端没断，监控闪断开态只会吓人），连败才小字标注。
const monStaleAfter = 3

// failView 采集失败时显示什么：有上次数据就继续显示它，连败到阈值
// 才带过期标注；从没成功过才出采集失败占位。恢复成功由调用方清零。
func (st *monState) failView(host string) *monView {
	st.fails++
	if st.lastGood == nil {
		return &monView{host: host, status: "采集失败，检查连接后会自动重试"}
	}
	v := *st.lastGood
	if st.fails >= monStaleAfter {
		v.status = "数据更新失败，显示上次数据"
		v.stale = true
	} else {
		v.status, v.stale = "", false
	}
	return &v
}

// clampUsedKB 已用 = 总量-可用，钳到 [0,总量]：采样字段异常
// （可用>总量）不显示负数/超 100%。
func clampUsedKB(total, free uint64) uint64 {
	if free >= total {
		return 0
	}
	return total - free
}

// monBoostDelay 连接/切标签首轮后补采的延迟：CPU/网速要两次采样差值，
// 补采一轮让它们约 1 秒内有数，不等满设置间隔；磁盘/服务也在这轮补。
const monBoostDelay = 600 * time.Millisecond

// monCommand 一轮采样的 exec 命令：跟随 cd 时把 shell 目录查询合并进来，
// 一轮只开一个通道（SELF 仍是 exec shell 本身，找兄弟 shell 语义不变）。
func monCommand(withDisk, followCd bool) string {
	cmd := monitor.CommandFor(withDisk)
	if followCd {
		cmd += "; echo ===CWD===; " + shellcwd.Command
	}
	return cmd
}

// splitMonCwd 把合并输出拆回监控段与 CWD 段。
func splitMonCwd(out string) (mon, cwd string) {
	if i := strings.Index(out, "\n===CWD===\n"); i >= 0 {
		return out[:i], out[i+len("\n===CWD===\n"):]
	}
	return out, ""
}

// monNextWait 下一轮等待多久：周期锚定，采样耗时从等待里扣除；
// boost 为真表示下一轮是首轮后的补采轮，按 monBoostDelay 锚定。
// wakeOnly 为真表示间隔关闭、只等唤醒（补采轮除外）。
func monNextWait(intervalSec int, elapsed time.Duration, boost bool) (wait time.Duration, wakeOnly bool) {
	if boost {
		return max(monBoostDelay-elapsed, 0), false
	}
	if intervalSec <= 0 {
		return 0, true
	}
	return max(time.Duration(intervalSec)*time.Second-elapsed, 0), false
}

// monitorLoop 按设置间隔采当前标签的监控，并查终端 shell 的当前目录跟随 SFTP。
// 界面更新一律回主线程；延迟用监控 exec 的往返耗时。
// 连接/切标签首轮只采快频段立即上屏，600ms 后补采一轮带磁盘/服务
// 并补齐 CPU/网速；之后按设置间隔锚定周期（采样耗时算进周期）。
func (a *app) monitorLoop() {
	// 常驻循环 panic 不拖垮应用：记日志后重启循环。
	defer func() {
		if r := recover(); r != nil {
			recoverPanicValue("监控", r)
			go a.monitorLoop()
		}
	}()
	states := map[string]*monState{}
	show := func(t *tab, snap sessSnap, v *monView) {
		if t == nil {
			runOnMain(func() {
				if a.active() == nil {
					a.monData.Set(v)
				}
			})
			return
		}
		// 存活+代数检查与显示更新同闭包：旧会话采集结果不回写。
		a.onMainIfCurrent(t, snap, func() {
			t.monCache = v
			// 采集期间用户可能已切走：只更新缓存，不抢当前显示
			if a.active() == t {
				a.monData.Set(v)
			}
		})
	}
	// wait/wakeOnly/boost 是下一轮的调度：首轮立即采；连接/切标签的
	// 全唤醒轮只采快频段，之后 boost 补采轮带磁盘/服务补齐差值类数据；
	// 切网卡的轻唤醒不带 df、不查 shell 目录，只补一个速率点。
	wait, wakeOnly, boost := time.Duration(0), false, false
	for first := true; ; first = false {
		full, light := first, false
		if !first {
			if wakeOnly {
				<-a.monWake
				full = a.monFull.Swap(false)
				light = !full
			} else {
				timer := time.NewTimer(wait)
				select {
				case <-timer.C:
				case <-a.monWake:
					timer.Stop()
					full = a.monFull.Swap(false)
					light = !full
				}
			}
		}
		if a.closed.Load() {
			return
		}
		roundStart := time.Now()
		lightNoPrev := false
		// finish 定下一轮调度：全唤醒采过一轮就排补采，补采轮过后
		// 回设置间隔；轻唤醒插队不取消待补采。
		finish := func(attempted bool) {
			switch {
			case full && attempted:
				boost = true
			case light && attempted && lightNoPrev:
				boost = true // 轻采没差值基线，补采一轮补齐速率/磁盘/服务
			case boost && !light:
				boost = false
			}
			wait, wakeOnly = monNextWait(a.getSettings().MonitorIntervalSec,
				time.Since(roundStart), boost)
		}
		// 主线程一次取齐本轮要读的界面状态：Signal 与标签字段只在
		// 主线程碰，监控 goroutine 只用快照。
		var t *tab
		var monCache *monView
		var host string
		var exited, followCd, procSortCPU bool
		var shellPID int
		alive := map[string]bool{}
		runOnMain(func() {
			t = a.active()
			for _, x := range a.tabs.Peek() {
				alive[x.id] = true
			}
			followCd = a.followCd.Peek()
			procSortCPU = a.procSortCPU.Peek()
			if t != nil {
				monCache = t.monCache
				host = t.host
				exited = t.exited.Peek()
				shellPID = t.shellPID
			}
		})
		// 清理已关标签的历史
		for id := range states {
			if !alive[id] {
				delete(states, id)
			}
		}
		snap := t.snapshot()
		switch {
		case t == nil:
			show(nil, sessSnap{}, &monView{})
			finish(false)
			continue
		case exited:
			show(t, snap, disconnectedMonView(host, monCache))
			finish(false)
			continue
		}
		histCap := a.getSettings().HistoryPoints
		st := states[t.id]
		if st == nil {
			st = &monState{}
			states[t.id] = st
		}
		st.ensureGen(snap.gen, histCap)
		// 磁盘慢频：补采轮带 df+服务，之后 30 秒一轮；全唤醒首轮
		// 只采快频段先上屏，不被 df/systemctl 挡住。
		withDisk := boost || (!full && !light &&
			(st.diskAt.IsZero() || time.Since(st.diskAt) >= diskInterval))
		start := time.Now()
		if snap.sess == nil {
			show(t, snap, disconnectedMonView(host, monCache))
			finish(false)
			continue
		}
		out, err := snap.sess.Run(monCommand(withDisk, followCd && !light))
		latency := time.Since(start)
		if err != nil {
			// 偶发失败/超时保留上次数据，不打回未连接占位闪 1-2 秒。
			show(t, snap, st.failView(host))
			finish(true)
			continue
		}
		monOut, cwdOut := splitMonCwd(out)
		if cwdOut != "" {
			a.applyShellDir(t, snap, shellPID, cwdOut)
		}
		cur, err := monitor.Parse(monOut)
		if err != nil {
			show(t, snap, st.failView(host))
			finish(true)
			continue
		}
		for _, h := range st.hists {
			h.rx.Resize(histCap)
			h.tx.Resize(histCap)
		}
		st.latHist.Resize(histCap)
		now := time.Now()
		v := &monView{host: host, hasData: true, uptime: monitor.UptimeShort(cur.Uptime),
			load: cur.Load}
		memUsed := clampUsedKB(cur.MemTotalKB, cur.MemAvailKB)
		if cur.MemTotalKB > 0 {
			v.memPct = float64(memUsed) / float64(cur.MemTotalKB) * 100
		}
		v.memText = monitor.Compact(float64(memUsed)*1024) + "/" +
			monitor.Compact(float64(cur.MemTotalKB)*1024)
		if cur.SwapTotalKB > 0 {
			swapUsed := clampUsedKB(cur.SwapTotalKB, cur.SwapFreeKB)
			v.swapPct = float64(swapUsed) / float64(cur.SwapTotalKB) * 100
			v.swapText = monitor.Compact(float64(swapUsed)*1024) + "/" +
				monitor.Compact(float64(cur.SwapTotalKB)*1024)
		} else {
			v.swapText = "0/0"
		}
		var rates []monitor.IfaceRate
		// 切走太久的上次采样过期：速率/CPU 先空一轮，不算期间平均。
		hasPrev := st.hasPrev && !prevStale(now.Sub(st.prevAt), a.getSettings().MonitorIntervalSec)
		lightNoPrev = !hasPrev
		if hasPrev {
			dt := now.Sub(st.prevAt)
			r := monitor.Rates(st.prev, cur, dt)
			v.cpuPct, v.cpuKnown = r.CPUPercent, true
			rates = monitor.IfaceRates(st.prev, cur, dt)
			v.procs = monitor.TopProcsBy(st.prev, cur, dt, a.getSettings().MonitorProcRows, procSortCPU)
		} else {
			// 首轮没有差值，速率类先空着，进程 CPU 显示 —
			for _, i := range cur.Ifaces {
				rates = append(rates, monitor.IfaceRate{Name: i.Name})
			}
			v.procs = monitor.TopProcsBy(monitor.Sample{}, cur, 0, a.getSettings().MonitorProcRows, procSortCPU)
		}
		v.iface = monitor.PickIface(rates, a.getSettings().MonitorIface)
		v.ifaces = rates
		v.ratesKnown = hasPrev
		for _, r := range rates {
			if r.Name == v.iface && hasPrev {
				v.rxRate, v.txRate, v.rateKnown = r.RxPerSec, r.TxPerSec, true
			}
		}
		if hasPrev {
			// 全部网卡都记历史：切网卡立刻有完整曲线，
			// 不只记当前选中那块。
			for _, r := range rates {
				h := st.hists[r.Name]
				if h == nil {
					h = &ifaceHistState{rx: monitor.NewHistory(histCap), tx: monitor.NewHistory(histCap)}
					st.hists[r.Name] = h
				}
				h.rx.Push(r.RxPerSec)
				h.tx.Push(r.TxPerSec)
				h.times = append(h.times, now)
				if len(h.times) > histCap {
					h.times = h.times[len(h.times)-histCap:]
				}
			}
		}
		st.latHist.Push(float64(latency) / float64(time.Millisecond))
		st.latTimes = append(st.latTimes, now)
		if len(st.latTimes) > histCap {
			st.latTimes = st.latTimes[len(st.latTimes)-histCap:]
		}
		v.hists = make(map[string]ifaceHist, len(st.hists))
		for name, h := range st.hists {
			v.hists[name] = ifaceHist{
				rx: h.rx.Values(), tx: h.tx.Values(),
				times: append([]time.Time(nil), h.times...),
				max:   max(h.rx.Max(), h.tx.Max()),
			}
		}
		if h, ok := v.hists[v.iface]; ok {
			v.netRx, v.netTx, v.netMax, v.netTimes = h.rx, h.tx, h.max, h.times
		}
		v.latencyMs = float64(latency) / float64(time.Millisecond)
		v.latKnown = true
		v.latHist, v.latMax = st.latHist.Values(), st.latHist.Max()
		v.latTimes = append([]time.Time(nil), st.latTimes...)
		if cur.HasDisk {
			st.diskAt = now
			if len(cur.Disks) > 0 {
				st.disks = cur.Disks
			}
		}
		v.disks = st.disks // 快频轮沿用上次磁盘，不闪烁不清空
		if cur.HasServices {
			st.services = cur.Services
		}
		v.services = st.services
		v.histCap = histCap
		st.fails, st.lastGood = 0, v // 成功清连败计数，过期标注随之消失
		st.prev, st.prevAt, st.hasPrev = cur, now, true
		ifaces := make([]string, 0, len(cur.Ifaces))
		for _, i := range cur.Ifaces {
			ifaces = append(ifaces, i.Name)
		}
		a.onMainIfCurrent(t, snap, func() {
			t.monCache, t.monIfaces = v, ifaces
			if a.active() != t {
				return // 已切走，只留缓存
			}
			a.monData.Set(v)
			if strings.Join(a.monIfaces.Peek(), ",") != strings.Join(ifaces, ",") {
				a.monIfaces.Set(ifaces)
			}
		})
		finish(true)
	}
}
