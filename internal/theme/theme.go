// 全应用统一设计规范：大体按 macOS 27 风格，颜色、字号、间距、圆角只在这里定义。
// 侧栏贴边、顶部统一实色工具栏、圆角三档、激活态图标上色；不做液态玻璃透明。
// 材质灰侧栏与白内容区靠底色分层；浅色为基准，深色逐项对应。
package theme

import (
	"time"

	"github.com/Abcd789JK/liteshell/internal/termscheme"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 颜色：唯一强调色蓝，只用在激活态/链接/主按钮；状态色压饱和。
var (
	CWindow       = s.LightDark(s.Hex("#ECEEF1"), s.Hex("#1C1C1E")) // 窗口底
	CMaterial     = s.LightDark(s.Hex("#EEF0F3"), s.Hex("#232326")) // 侧栏材质底
	CToolbar      = s.LightDark(s.Hex("#E8EAEE"), s.Hex("#26262A")) // 顶部工具栏实色底
	CTrack        = s.LightDark(s.Hex("#E6E8EC"), s.Hex("#1F1F22")) // 分段控件轨道
	CPanel        = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#2C2C2E")) // 内容面板
	CBorder       = s.LightDark(s.Hex("#DFE2E7"), s.Hex("#3A3A3C")) // 结构边框
	CBorderStrong = s.LightDark(s.Hex("#7A7F87"), s.Hex("#8A8F98")) // 输入框/按钮边界，非文本对比达 3:1
	CBorderHover  = s.LightDark(s.Hex("#5F646C"), s.Hex("#A6ABB4")) // 控件悬停边框
	CDivider      = s.LightDark(s.Hex("#E9EBEE"), s.Hex("#333336")) // 分隔线
	CHover        = s.LightDark(s.Hex("#E2E6EC"), s.Hex("#343438")) // 悬停底，浅色压一档材质底上也看得见
	CZebra        = s.LightDark(s.Hex("#F7F8FA"), s.Hex("#26262A")) // 斑马纹，极淡
	CPressed      = s.LightDark(s.Hex("#DFE3E9"), s.Hex("#3E3E42")) // 按下底
	CText         = s.LightDark(s.Hex("#1D1D1F"), s.Hex("#F5F5F7")) // 主文字
	CMuted        = s.LightDark(s.Hex("#5F5F66"), s.Hex("#B0B0B6")) // 次要文字，对比度优先别太淡
	CDisabled     = s.LightDark(s.Hex("#8E8E93"), s.Hex("#7A7A7E")) // 禁用，只变淡一层仍可读
	// 蓝分两套：文字/图标用 CAccent（选中底上也达 4.5:1），
	// 主按钮底用 CAccentBtn（白字达 4.5:1），悬停再深一档。
	CAccent           = s.LightDark(s.Hex("#005FC4"), s.Hex("#6CB4FF"))
	CAccentBtn        = s.LightDark(s.Hex("#0066D6"), s.Hex("#0A6CFF"))
	CAccentBtnHot     = s.LightDark(s.Hex("#0055B8"), s.Hex("#005FCC"))
	CAccentBtnPressed = s.LightDark(s.Hex("#004A9E"), s.Hex("#004FB0"))
	CSelection        = s.LightDark(s.Hex("#E3F0FF"), s.Hex("#173A5E")) // 选中底，更淡
	CSelectionHover   = s.LightDark(s.Hex("#D6E8FF"), s.Hex("#1A4066")) // 选中行悬停/按下，不被悬停色盖掉
	CBarTrack         = s.LightDark(s.Hex("#DDE1E7"), s.Hex("#3A3A3E")) // 占用条轨道，深一档看得清总长
	CNoticeBg         = s.LightDark(s.Hex("#E2E6EC"), s.Hex("#343438")) // 提示条底
	// 语义提示条：过期警告、断线失败、重连中，底与边框成对。
	CWarnBg     = s.LightDark(s.Hex("#FFFBEB"), s.Hex("#2B2112"))
	CWarnBorder = s.LightDark(s.Hex("#FDE68A"), s.Hex("#5C4318"))
	CErrBg      = s.LightDark(s.Hex("#FFF1F2"), s.Hex("#2D161B"))
	CErrBorder  = s.LightDark(s.Hex("#FECDD3"), s.Hex("#5E242E"))
	CInfoBg     = s.LightDark(s.Hex("#EFF6FF"), s.Hex("#15253D"))
	CInfoBorder = s.LightDark(s.Hex("#BFDBFE"), s.Hex("#274673"))
	// 状态色小字也要达 4.5:1：浅色压深、深色提亮。
	CGreen  = s.LightDark(s.Hex("#1F7A44"), s.Hex("#45B977"))
	COrange = s.LightDark(s.Hex("#9A5200"), s.Hex("#F0A13C"))
	CRed    = s.LightDark(s.Hex("#B42318"), s.Hex("#FF8A80"))
	// 危险按钮底单独一套：常态白字达标，悬停再深一档有变化。
	CRedBtn        = s.LightDark(s.Hex("#C22F2F"), s.Hex("#C93A3A"))
	CRedBtnHot     = s.LightDark(s.Hex("#A81F1F"), s.Hex("#A82A2A"))
	CRedBtnPressed = s.LightDark(s.Hex("#8F1A1A"), s.Hex("#8F2222"))
	CFolder        = s.LightDark(s.Hex("#A96F18"), s.Hex("#D9A94E"))
	// 占用条定版三色：CPU 蓝、内存绿、交换橙，≥90 红警告；磁盘 70 起橙。
	// 四色对轨道（浅 #DDE1E7 / 深 #3A3A3E）对比度均 ≥3:1。
	CBarCPU   = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	CBarMem   = s.LightDark(s.Hex("#178A4C"), s.Hex("#45B977"))
	CBarSwap  = s.LightDark(s.Hex("#C2610A"), s.Hex("#F0A13C"))
	CBarAlert = s.LightDark(s.Hex("#DC2626"), s.Hex("#F87171"))
	// 历史图曲线色：上行蓝、下行灰蓝、延迟灰，无面积填充。
	// 数值文字另用深一档 token 保 4.5:1。
	CChartTx      = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	CChartRx      = s.LightDark(s.Hex("#94A3B8"), s.Hex("#64748B"))
	CChartLat     = s.LightDark(s.Hex("#64748B"), s.Hex("#94A3B8"))
	CChartTxText  = s.LightDark(s.Hex("#2563C4"), s.Hex("#6FA8E8"))
	CChartRxText  = s.LightDark(s.Hex("#52677D"), s.Hex("#9DB2C8"))
	CChartLatText = s.LightDark(s.Hex("#4E6E8C"), s.Hex("#8FA9C4"))
	CWhite        = s.Hex("#FFFFFF")
)

// 圆角三档全应用统一：控件/按钮/输入框/卡片 6，弹窗/大面板 10，小元素 4。
// 26 高的控件用 10 会成胶囊，工具软件收一档；胶囊只留命令框、开关和角标。
const (
	RadiusControl = 6
	RadiusPanel   = 10
	RadiusSmall   = 4
)

// ScrollGutter 滚动条让位宽：轨道 6。内容溢出有滚动条时才留，
// 不满一屏没滚动条就不留（GutterRight）；表头在滚动区外同步保对齐。
const ScrollGutter = 6

// GutterRight 右侧内边距：溢出时在 base 上多留 ScrollGutter 给滚动条，
// 没溢出只留 base，内容贴边。st 为空按没溢出算。
func GutterRight(st *ui.ScrollState, base float32) s.Attr {
	return s.Dynamic(func() s.Attr {
		if st != nil && st.MaxY() > 0.5 {
			return s.PaddingRight(base + ScrollGutter)
		}
		return s.PaddingRight(base)
	})
}

// 字号/间距/尺寸 token：新代码只用这些，不再散写数值。
const (
	TextCaption  = 11
	TextBody     = 12
	TextEmphasis = 13
	TextTitle    = 14
	Space1       = 2
	Space2       = 4
	Space3       = 6
	Space4       = 8
	Space5       = 12
	Space6       = 16
	ControlH     = 26
	RowH         = 26
	TreeRowH     = 20  // 左紧：目录树行高（12px 字）
	FileRowH     = 22  // 文件表行高（12px 字，照 FinalShell 紧一档）
	DlgS         = 360 // 单字段弹窗
	DlgM         = 400 // 确认/权限弹窗
	DlgL         = 460 // 表单/指纹/系统信息弹窗
)

// ThinScrollbar 全应用细滚动条：轨道 6、滑块 4。规则：内容溢出
// 才出现、出现就常显（各滚动区 KeepScrollbars(true)），无溢出不画、
// 不占宽；常态淡、悬停/拖动才明显。标签条例外隐藏，靠溢出箭头。
// 主题里也要带上：终端/编辑器自绘滚动条只认主题样式，不带时轨道
// 默认滑块宽+6=12、滑块居中压进终端网格盖住末列文字。
var ThinScrollbar = ui.ScrollbarStyle{
	TrackWidth: 6, ThumbWidth: 4,
	Thumb:  s.RGBA(120, 120, 128, 0.35),
	Hover:  s.RGBA(120, 120, 128, 0.6),
	Active: s.RGBA(120, 120, 128, 0.75),
}

// WindowBG 窗口背景色（浅/深跟随外观）：所有窗口创建时都带，
// 主题切换时再刷一遍，二级窗口标题栏/边框才跟着变深色不留白。
const WindowBG = "light-dark(#ECEEF1, #1C1C1E)"

// BarColor 占用条填充：固定色打底，≥90 变红警告。
func BarColor(base s.Color, pct float64) s.Color {
	if pct >= 90 {
		return CBarAlert
	}
	return base
}

// FileIconColor 文件图标单色灰，文件夹保留一色。
func FileIconColor(cat string) s.Color {
	if cat == "folder" {
		return CFolder
	}
	return CMuted
}

// 字号梯度照 FinalShell：次要 11、正文 12、强调 13、标题 14；粗细全常规，数字路径等宽。
// 间距 2 的网格（常用 2/4/6/8/10/12），面板内边距 12，表格行高 26，圆角三档见 RadiusControl 等，控件高 26。
// 静态面板零阴影，阴影只给分段选中片、弹窗等浮层。
var (
	Fill      = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	Muted     = s.TextColor(CMuted)
	Mono      = s.Font("monospace")
	Pane      = s.Of(s.Padding(Space5), s.Gap(Space4), s.Background(CMaterial))
	PaneHead  = s.Of(s.FontSize(TextBody), s.TextColor(CText))
	BodyText  = s.Of(s.FontSize(TextBody), s.TextColor(CText))
	SmallText = s.Of(s.FontSize(TextCaption), s.TextColor(CMuted))

	// 按钮三级：主（蓝底白字）、次（白底细边）、幽灵（无边框）。
	// 按钮一律 NoShrink：MyGo 布局默认 flex-shrink 1，空间不够会把
	// 按钮压窄、文字折行；要让的空间由搜索框/地址框这类输入框让。
	Btn = s.Of(s.FontSize(TextBody), s.Height(26), s.Padding(0, Space5), s.Radius(RadiusControl), s.NoShrink(true),
		s.Background(CPanel), s.TextColor(CText),
		s.BorderWidth(1), s.BorderColor(CBorderStrong),
		s.Hover(s.Background(CHover), s.BorderColor(CBorderHover)),
		s.Pressed(s.Background(CPressed)),
		s.Disabled(s.TextColor(CDisabled), s.Background(CPanel)))
	BtnPrimary = s.Of(s.FontSize(TextBody), s.Height(26), s.Padding(0, 14), s.Radius(RadiusControl), s.NoShrink(true),
		s.Background(CAccentBtn), s.TextColor(CWhite),
		s.BorderWidth(1), s.BorderColor(CAccentBtn),
		s.Hover(s.Background(CAccentBtnHot), s.BorderColor(CAccentBtnHot)),
		s.Pressed(s.Background(CAccentBtnPressed), s.BorderColor(CAccentBtnPressed)),
		s.Disabled(s.Background(CDisabled), s.BorderColor(CDisabled)))
	BtnGhost = s.Of(s.FontSize(TextBody), s.Height(26), s.Padding(0, 10), s.Radius(RadiusControl), s.NoShrink(true),
		s.TextColor(CMuted), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(CHover), s.TextColor(CText)),
		s.Pressed(s.Background(CPressed), s.TextColor(CText)),
		s.Disabled(s.TextColor(CDisabled)))

	// 输入框：白底细边框，聚焦不画框，靠光标定位。
	InputStyle = s.Of(s.FontSize(TextBody), s.Height(ControlH), s.Padding(0, Space4), s.Radius(RadiusControl),
		s.Background(CPanel), s.TextColor(CText),
		s.BorderWidth(1), s.BorderColor(CBorderStrong),
	)

	// 列表行：标准行高、柔和选中、悬停反馈。
	// 表格行 26 高，底部分隔线。
	FileRow = s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, Space4), s.Gap(Space4),
		s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(CDivider),
		s.Hover(s.Background(CHover)), s.Pressed(s.Background(CPressed)))

	// 终端标签：激活白底描边，非激活透明灰字，关闭钮是文字。
	TabChip = s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, 2, 0, 10),
		s.Gap(Space2), s.Align(s.Center), s.Radius(RadiusControl), s.Cursor(s.CursorPointer),
		s.TextColor(CMuted), s.FontSize(TextBody), s.Hover(s.Background(CHover), s.TextColor(CText)),
		s.Pressed(s.Background(CPressed)), s.Focused(s.Background(CHover), s.TextColor(CText)),
		s.BorderWidth(1), s.BorderColor(s.Transparent))
	TabChipOn = s.Of(TabChip, s.Background(CPanel), s.TextColor(CAccent),
		s.Hover(s.Background(CSelectionHover), s.TextColor(CAccent)),
		s.Pressed(s.Background(CSelectionHover)),
		s.BorderWidth(1), s.BorderColor(CBorder),
		s.Shadow(s.BoxShadow{Blur: 4, Color: s.RGBA(0, 0, 0, 0.10)}))
	// 关闭钮点击区 24×24，× 只在悬停标签/激活标签/键盘聚焦时显
	// （GroupHover 靠标签行 Group()，激活态在 main.go 叠 Opacity(1)）。
	TabClose = s.Of(s.Direction(s.Horizontal), s.Width(24), s.Height(24),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(RadiusSmall),
		s.Cursor(s.CursorPointer), s.TextColor(CMuted), s.Opacity(0),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.GroupHover(s.Opacity(1)), s.Hover(s.Background(CPressed), s.TextColor(CText)),
		s.Pressed(s.Background(s.LightDark(s.Hex("#CDD3DC"), s.Hex("#4A4A4E")))),
		s.Focused(s.Opacity(1)))

	// 顶部工具栏：整行实色材质底 + 底部分隔线，按钮标签都在这一条里。
	// 整条定高 35（按钮 26 + 上下内边距 4 + 分隔线 1）：未连接时子元素
	// 全藏也留够连接后的高度，连接时下面内容不跳。
	Bar = s.Of(s.Height(35), s.Padding(4, 10), s.Gap(Space3), s.Align(s.Center), s.Background(CToolbar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(CBorder))

	// 底部页签：无外层胶囊，选中灰片、其余无底。页签高 27，
	// 页签条整条 32（上下内边距 2 + 页签 27 + 分隔线 1）。
	// Height 27 固定：页签高不随字体行高变，没中文字体的机器上也保持点击区。
	BottomTabItem = s.Of(s.Direction(s.Horizontal), s.Padding(1, 12, 1, 10), s.Gap(Space3), s.Align(s.Center), s.NoShrink(true),
		s.Height(27),
		s.Cursor(s.CursorPointer), s.TextColor(CMuted), s.FontSize(TextBody), s.Radius(RadiusControl),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.TextColor(CText)),
		s.Pressed(s.Background(CPressed)), s.Focused(s.Background(CHover), s.TextColor(CText)))
	BottomTabOn = s.Of(BottomTabItem, s.TextColor(CText),
		s.Background(CTrack),
		s.Hover(s.Background(CTrack)), s.Pressed(s.Background(CTrack)))

	// 目录树行。
	TreeRow = s.Of(s.Direction(s.Horizontal), s.Height(TreeRowH), s.Padding(0, Space3), s.Gap(Space2),
		s.Align(s.Center), s.Radius(RadiusSmall), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(CHover)), s.Pressed(s.Background(CPressed)))
	TreeRowOn = s.Of(TreeRow, s.Background(CSelection), s.TextColor(CText),
		s.Hover(s.Background(CSelectionHover)), s.Pressed(s.Background(CSelectionHover)))

	// 图标按钮：26 宽 26 高，悬停出底色，禁用变淡。
	ToolBtn = s.Of(s.Direction(s.Horizontal), s.Width(26), s.Height(26), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(RadiusControl), s.TextColor(CMuted),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(CHover), s.TextColor(CText)),
		s.Pressed(s.Background(CPressed), s.TextColor(CText)),
		s.Focused(s.Background(CHover), s.TextColor(CText)),
		s.Disabled(s.TextColor(CDisabled), s.Cursor(s.CursorDefault)))

	// 危险主按钮：弹窗里删除类确定按钮，红底白字。
	BtnDanger = s.Of(BtnPrimary, s.Background(CRedBtn), s.BorderColor(CRedBtn),
		s.Hover(s.Background(CRedBtnHot), s.BorderColor(CRedBtnHot)),
		s.Pressed(s.Background(CRedBtnPressed), s.BorderColor(CRedBtnPressed)))

	// 弹窗：圆角 14、柔和阴影，标题 14，内容区留白 18。
	DlgPanel = s.Of(s.Padding(18), s.Gap(Space5), s.Background(CPanel), s.Radius(RadiusPanel),
		s.BorderWidth(1), s.BorderColor(CBorder),
		s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(15, 23, 42, 0.16)}),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 150 * time.Millisecond}),
		s.Enter(s.Opacity(0), s.Scale(0.98)), s.Exit(s.Opacity(0), s.Scale(0.99)))
	DlgTitle = s.Of(s.FontSize(TextTitle), s.TextColor(CText))
	// 弹窗底部按钮：紧凑定宽，容器右对齐（取消左、确定右）。
	DlgBtn        = s.Of(Btn, s.MinWidth(88), s.Height(28), s.Padding(0, Space6), s.FontSize(TextEmphasis))
	DlgBtnPrimary = s.Of(BtnPrimary, s.MinWidth(88), s.Height(28), s.Padding(0, Space6), s.FontSize(TextEmphasis))
	DlgBtnDanger  = s.Of(BtnDanger, s.MinWidth(88), s.Height(28), s.Padding(0, Space6), s.FontSize(TextEmphasis))
	// 浮层（历史/下拉/菜单面板）统一：圆角 10、边框、阴影、150ms 进 100ms 出。
	PopoverPanel = s.Of(s.Background(CPanel), s.Radius(RadiusControl+2),
		s.BorderWidth(1), s.BorderColor(CBorder),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(15, 23, 42, 0.16)}),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 100 * time.Millisecond, Flip: true}),
		s.Enter(s.Opacity(0), s.Y(4)), s.Exit(s.Opacity(0), s.Y(4)))

	FadeIn150 = s.Of(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut}}), s.Enter(s.Opacity(0)))

	// 空状态：一行次要文字，留白一致。
	EmptyText = s.Of(s.FontSize(TextBody), s.TextColor(CMuted), s.Padding(Space6, Space4))
)

// SchemeTheme 按配色方案 ID 转框架终端主题，未知 ID 回默认深灰。
func SchemeTheme(id string) *terminal.Theme {
	sc := termscheme.Lookup(id)
	th := &terminal.Theme{
		Foreground: s.Hex(sc.Foreground),
		Background: s.Hex(sc.Background),
		Cursor:     s.Hex(sc.Cursor),
		CursorText: s.Hex(sc.Background),
		Selection:  s.Hex(sc.Selection),
	}
	for i, hex := range sc.Palette {
		th.Palette[i] = s.Hex(hex)
	}
	return th
}

// SearchRow 搜索框外层行：输入框无边框，外层行是框；不画焦点框。
var SearchRow = s.Of(InputStyle, s.Padding(0, Space4), s.Gap(Space3), s.Align(s.Center))

// Segmented 分段控件：与底栏页签同款，无外层轨道，选中灰片、其余无底，
// 选中一眼能认。label 是组名给读屏，选项文字就是可见标签。
func Segmented(selected *ui.Signal[int], label string, labels ...string) {
	parts := ui.SegmentedBase(selected)
	parts.Group.Style(s.Direction(s.Horizontal), s.Gap(Space1), s.NoShrink(true)).Label(label).Children(func() {
		for i, lb := range labels {
			parts.Segment().Style(BottomTabItem, s.Height(23), s.Padding(Space1, Space5, Space1, Space5),
				s.Dynamic(func() s.Attr {
					if selected.Get() == i {
						return s.Of(s.Background(CTrack), s.TextColor(CText),
							s.Hover(s.Background(CTrack)), s.Pressed(s.Background(CTrack)))
					}
					return s.Of()
				})).
				Children(func() { ui.Text(lb) })
		}
	})
}

// 框架控件主题：菜单/复选框/开关/Select/进度条/placeholder 不走
// MyGo 默认色板，映射到应用 token；SetThemes 同时关掉系统强调色跟随。
var (
	AppLightTheme = &ui.Theme{
		Background: s.Hex("#FFFFFF"), Surface: s.Hex("#FFFFFF"),
		SurfaceHover: s.Hex("#E2E6EC"), SurfacePressed: s.Hex("#DFE3E9"),
		Border: s.Hex("#DFE2E7"), BorderStrong: s.Hex("#7A7F87"),
		Text: s.Hex("#1D1D1F"), TextMuted: s.Hex("#5F5F66"),
		Accent: s.Hex("#005FC4"), AccentHover: s.Hex("#0055B8"), AccentPressed: s.Hex("#004A9E"),
		AccentText: s.Hex("#FFFFFF"), InactiveAccent: s.Hex("#8E8E93"),
		Danger: s.Hex("#B42318"), Warning: s.Hex("#9A5200"), Success: s.Hex("#1F7A44"),
		Selection: s.Hex("#E3F0FF"), Focus: s.Transparent, // 不显示焦点框：框架环（含复选框/开关局部环）一并关
		FocusRingWidth: 2, FocusRingOffset: 1,
		Scrollbar: s.RGBA(120, 120, 128, 0.5), ScrollbarWidth: 6,
		ScrollbarStyle: ThinScrollbar,
		Radius:         8, FontSize: TextBody, Spacing: 4,
	}
	AppDarkTheme = &ui.Theme{
		Dark:       true,
		Background: s.Hex("#2C2C2E"), Surface: s.Hex("#2C2C2E"),
		SurfaceHover: s.Hex("#343438"), SurfacePressed: s.Hex("#48484A"),
		Border: s.Hex("#3A3A3C"), BorderStrong: s.Hex("#8A8F98"),
		Text: s.Hex("#F5F5F7"), TextMuted: s.Hex("#B0B0B6"),
		Accent: s.Hex("#0A6CFF"), AccentHover: s.Hex("#005FCC"), AccentPressed: s.Hex("#004FB0"),
		AccentText: s.Hex("#FFFFFF"), InactiveAccent: s.Hex("#7A7A7E"),
		Danger: s.Hex("#FF8A80"), Warning: s.Hex("#F0A13C"), Success: s.Hex("#45B977"),
		Selection: s.Hex("#173A5E"), Focus: s.Transparent,
		FocusRingWidth: 2, FocusRingOffset: 1,
		Scrollbar: s.RGBA(160, 160, 168, 0.5), ScrollbarWidth: 6,
		ScrollbarStyle: ThinScrollbar,
		Radius:         8, FontSize: TextBody, Spacing: 4,
	}
)

// InstallThemes 每个窗口 view 开头调：框架控件跟应用 token 走。
func InstallThemes() {
	ui.Current().SetThemes(AppLightTheme, AppDarkTheme)
}

// MenuStyle 右键/弹出菜单面板与行样式统一到浮层体系；菜单瞬时开不做进出动效。
func MenuStyle(m *ui.Menu) *ui.Menu {
	m.Style(s.Background(CPanel), s.Radius(RadiusControl+2),
		s.BorderWidth(1), s.BorderColor(CBorder),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(15, 23, 42, 0.18)}))
	m.ItemStyle(s.Radius(RadiusSmall), s.MinHeight(ControlH), s.FontSize(TextBody))
	return m
}

// ProgressBar 传输进度：总量未知时框架是无限滑动条，
// reduced-motion 时改静态填充，状态文字照常显示百分比/说明。
func ProgressBar(frac float64, label string) {
	if frac < 0 && ui.Current().Preferences().ReduceMotion {
		ui.Box().Style(s.Height(6), s.Radius(3), s.Background(CBarTrack), s.MinWidth(40)).
			Label(label).Role(ui.RoleProgress).Children(func() {
			ui.Box().Style(s.Height(6), s.Width(s.Percent(30)), s.Radius(3), s.Background(CAccentBtn))
		})
		return
	}
	ui.ProgressBar(frac).Label(label).Style(s.Width(s.Fill))
}

// EmptyState 空状态：可选图标 + 标题 + 可选说明 + 可选入口。
func EmptyState(icon *ui.SVG, title, desc string, action func()) {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Gap(Space3), s.Padding(Space6)).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(28), s.TextColor(CMuted), s.NoShrink(true))
		}
		ui.Text(title).Style(s.FontSize(TextEmphasis), s.TextColor(CText))
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(TextCaption), s.TextColor(CMuted), s.TextAlign(s.Center), s.MaxWidth(360))
		}
		if action != nil {
			ui.Row().Style(s.Margin(Space3, 0, 0, 0)).Children(action)
		}
	})
}
