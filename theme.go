// 全应用统一设计规范：大体按 macOS 27 风格，颜色、字号、间距、圆角只在这里定义。
// 侧栏贴边、顶部统一实色工具栏、圆角三档、激活态图标上色；不做液态玻璃透明。
// 材质灰侧栏与白内容区靠底色分层；浅色为基准，深色逐项对应。
package main

import (
	"time"

	"github.com/Abcd789JK/liteshell/internal/termscheme"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 颜色：唯一强调色蓝，只用在激活态/链接/主按钮；状态色压饱和。
var (
	cWindow       = s.LightDark(s.Hex("#ECEEF1"), s.Hex("#1C1C1E")) // 窗口底
	cMaterial     = s.LightDark(s.Hex("#EEF0F3"), s.Hex("#232326")) // 侧栏材质底
	cToolbar      = s.LightDark(s.Hex("#E8EAEE"), s.Hex("#26262A")) // 顶部工具栏实色底
	cTrack        = s.LightDark(s.Hex("#E6E8EC"), s.Hex("#1F1F22")) // 分段控件轨道
	cSegSel       = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#48484A")) // 分段选中片，深色提亮不和轨道同色
	cPanel        = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#2C2C2E")) // 内容面板
	cBorder       = s.LightDark(s.Hex("#DFE2E7"), s.Hex("#3A3A3C")) // 结构边框
	cBorderStrong = s.LightDark(s.Hex("#7A7F87"), s.Hex("#8A8F98")) // 输入框/按钮边界，非文本对比达 3:1
	cBorderHover  = s.LightDark(s.Hex("#5F646C"), s.Hex("#A6ABB4")) // 控件悬停边框
	cDivider      = s.LightDark(s.Hex("#E9EBEE"), s.Hex("#333336")) // 分隔线
	cHover        = s.LightDark(s.Hex("#E2E6EC"), s.Hex("#343438")) // 悬停底，浅色压一档材质底上也看得见
	cZebra        = s.LightDark(s.Hex("#F7F8FA"), s.Hex("#26262A")) // 斑马纹，极淡
	cPressed      = s.LightDark(s.Hex("#DFE3E9"), s.Hex("#3E3E42")) // 按下底
	cText         = s.LightDark(s.Hex("#1D1D1F"), s.Hex("#F5F5F7")) // 主文字
	cMuted        = s.LightDark(s.Hex("#5F5F66"), s.Hex("#B0B0B6")) // 次要文字，对比度优先别太淡
	cDisabled     = s.LightDark(s.Hex("#8E8E93"), s.Hex("#7A7A7E")) // 禁用，只变淡一层仍可读
	// 蓝分两套：文字/图标用 cAccent（选中底上也达 4.5:1），
	// 主按钮底用 cAccentBtn（白字达 4.5:1），悬停再深一档。
	cAccent           = s.LightDark(s.Hex("#005FC4"), s.Hex("#6CB4FF"))
	cAccentBtn        = s.LightDark(s.Hex("#0066D6"), s.Hex("#0A6CFF"))
	cAccentBtnHot     = s.LightDark(s.Hex("#0055B8"), s.Hex("#005FCC"))
	cAccentBtnPressed = s.LightDark(s.Hex("#004A9E"), s.Hex("#004FB0"))
	cSelection        = s.LightDark(s.Hex("#E3F0FF"), s.Hex("#173A5E")) // 选中底，更淡
	cSelectionHover   = s.LightDark(s.Hex("#D6E8FF"), s.Hex("#1A4066")) // 选中行悬停/按下，不被悬停色盖掉
	cBarTrack         = s.LightDark(s.Hex("#DDE1E7"), s.Hex("#3A3A3E")) // 占用条轨道，深一档看得清总长
	cNoticeBg         = s.LightDark(s.Hex("#E2E6EC"), s.Hex("#343438")) // 提示条底
	// 语义提示条：过期警告、断线失败、重连中，底与边框成对。
	cWarnBg     = s.LightDark(s.Hex("#FFFBEB"), s.Hex("#2B2112"))
	cWarnBorder = s.LightDark(s.Hex("#FDE68A"), s.Hex("#5C4318"))
	cErrBg      = s.LightDark(s.Hex("#FFF1F2"), s.Hex("#2D161B"))
	cErrBorder  = s.LightDark(s.Hex("#FECDD3"), s.Hex("#5E242E"))
	cInfoBg     = s.LightDark(s.Hex("#EFF6FF"), s.Hex("#15253D"))
	cInfoBorder = s.LightDark(s.Hex("#BFDBFE"), s.Hex("#274673"))
	// 状态色小字也要达 4.5:1：浅色压深、深色提亮。
	cGreen  = s.LightDark(s.Hex("#1F7A44"), s.Hex("#45B977"))
	cOrange = s.LightDark(s.Hex("#9A5200"), s.Hex("#F0A13C"))
	cRed    = s.LightDark(s.Hex("#B42318"), s.Hex("#FF8A80"))
	// 危险按钮底单独一套：常态白字达标，悬停再深一档有变化。
	cRedBtn        = s.LightDark(s.Hex("#C22F2F"), s.Hex("#C93A3A"))
	cRedBtnHot     = s.LightDark(s.Hex("#A81F1F"), s.Hex("#A82A2A"))
	cRedBtnPressed = s.LightDark(s.Hex("#8F1A1A"), s.Hex("#8F2222"))
	// 表头和文件表统一：次要灰字 + 浅灰底，不再满宽蓝条。
	cTableHead = s.LightDark(s.Hex("#E6E8EC"), s.Hex("#2C2C2E"))
	cFolder    = s.LightDark(s.Hex("#A96F18"), s.Hex("#D9A94E"))
	// 占用条粉彩填充：每项固定一色（CPU 蓝、内存绿、交换橙），≥90 红警告。
	cBarCPU   = s.LightDark(s.Hex("#93C5FD"), s.Hex("#2B4C7E"))
	cBarMem   = s.LightDark(s.Hex("#86EFAC"), s.Hex("#2F6B45"))
	cBarSwap  = s.LightDark(s.Hex("#FDBA74"), s.Hex("#8A5A2B"))
	cBarAlert = s.LightDark(s.Hex("#FCA5A5"), s.Hex("#8A3D3D"))
	// 历史图曲线色：上行蓝、下行绿、延迟灰；图例圆点与面积填充同色，
	// 填充取曲线色 14% 透明。数值文字另用深一档 token 保 4.5:1。
	cChartTx      = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	cChartRx      = s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
	cChartLat     = s.LightDark(s.Hex("#64748B"), s.Hex("#94A3B8"))
	cChartTxText  = s.LightDark(s.Hex("#2563C4"), s.Hex("#6FA8E8"))
	cChartRxText  = s.LightDark(s.Hex("#3E6B4F"), s.Hex("#7FB08D"))
	cChartLatText = s.LightDark(s.Hex("#4E6E8C"), s.Hex("#8FA9C4"))
	// 文件图标分类色：配置蓝、脚本绿、代码紫、压缩棕、图片粉、文档灰蓝、日志灰、密钥橙、可执行青。
	cFileConfig  = s.LightDark(s.Hex("#2563EB"), s.Hex("#7FA8F0"))
	cFileScript  = s.LightDark(s.Hex("#278A4E"), s.Hex("#5CC48A"))
	cFileCode    = s.LightDark(s.Hex("#7C5CD6"), s.Hex("#A98FE8"))
	cFileArchive = s.LightDark(s.Hex("#9A6B3F"), s.Hex("#C49A6B"))
	cFileImage   = s.LightDark(s.Hex("#D6578B"), s.Hex("#E88AB0"))
	cFileDoc     = s.LightDark(s.Hex("#5B7A99"), s.Hex("#8FACC4"))
	cFileKey     = s.LightDark(s.Hex("#C2610A"), s.Hex("#F0A13C"))
	cFileExec    = s.LightDark(s.Hex("#0E8A8A"), s.Hex("#4FB8B8"))
	cWhite       = s.Hex("#FFFFFF")
)

// 圆角三档全应用统一：控件/按钮/输入框/卡片 10，弹窗/大面板 14，小元素 6。
const (
	radiusControl = 10
	radiusPanel   = 14
	radiusSmall   = 6
)

// scrollGutter 滚动条让位宽：轨道 6。内容溢出有滚动条时才留，
// 不满一屏没滚动条就不留（gutterRight）；表头在滚动区外同步保对齐。
const scrollGutter = 6

// gutterRight 右侧内边距：溢出时在 base 上多留 scrollGutter 给滚动条，
// 没溢出只留 base，内容贴边。st 为空按没溢出算。
func gutterRight(st *ui.ScrollState, base float32) s.Attr {
	return s.Dynamic(func() s.Attr {
		if st != nil && st.MaxY() > 0.5 {
			return s.PaddingRight(base + scrollGutter)
		}
		return s.PaddingRight(base)
	})
}

// 字号/间距/尺寸 token：新代码只用这些，不再散写数值。
const (
	textCaption  = 11
	textBody     = 12
	textEmphasis = 13
	textTitle    = 14
	space1       = 2
	space2       = 4
	space3       = 6
	space4       = 8
	space5       = 12
	space6       = 16
	controlH     = 26
	rowH         = 26
	treeRowH     = 20  // 左紧：目录树行高（12px 字）
	fileRowH     = 22  // 文件表行高（12px 字，照 FinalShell 紧一档）
	dlgS         = 360 // 单字段弹窗
	dlgM         = 400 // 确认/权限弹窗
	dlgL         = 460 // 表单/指纹/系统信息弹窗
)

// thinScrollbar 全应用细滚动条：轨道 6、滑块 4。规则：内容溢出
// 才出现、出现就常显（各滚动区 KeepScrollbars(true)），无溢出不画、
// 不占宽；常态淡、悬停/拖动才明显。标签条例外隐藏，靠溢出箭头。
// 主题里也要带上：终端/编辑器自绘滚动条只认主题样式，不带时轨道
// 默认滑块宽+6=12、滑块居中压进终端网格盖住末列文字。
var thinScrollbar = ui.ScrollbarStyle{
	TrackWidth: 6, ThumbWidth: 4,
	Thumb:  s.RGBA(120, 120, 128, 0.35),
	Hover:  s.RGBA(120, 120, 128, 0.6),
	Active: s.RGBA(120, 120, 128, 0.75),
}

// windowBG 窗口背景色（浅/深跟随外观）：所有窗口创建时都带，
// 主题切换时再刷一遍，二级窗口标题栏/边框才跟着变深色不留白。
const windowBG = "light-dark(#ECEEF1, #1C1C1E)"

// barColor 占用条填充：固定色打底，≥90 变红警告。
func barColor(base s.Color, pct float64) s.Color {
	if pct >= 90 {
		return cBarAlert
	}
	return base
}

// fileIconColor 文件图标按类别着色，未知类别用次要灰。
func fileIconColor(cat string) s.Color {
	switch cat {
	case "folder":
		return cFolder
	case "config":
		return cFileConfig
	case "script":
		return cFileScript
	case "code":
		return cFileCode
	case "archive":
		return cFileArchive
	case "image":
		return cFileImage
	case "doc":
		return cFileDoc
	case "key":
		return cFileKey
	case "exec":
		return cFileExec
	default:
		return cMuted
	}
}

// 字号梯度照 FinalShell：次要 11、正文 12、强调 13、标题 14；粗细全常规，数字路径等宽。
// 间距 2 的网格（常用 2/4/6/8/10/12），面板内边距 12，表格行高 26，圆角三档见 radiusControl 等，控件高 26。
// 静态面板零阴影，阴影只给分段选中片、弹窗等浮层。
var (
	fill      = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	muted     = s.TextColor(cMuted)
	mono      = s.Font("monospace")
	pane      = s.Of(s.Padding(space5), s.Gap(space4), s.Background(cMaterial))
	paneHead  = s.Of(s.FontSize(textBody), s.TextColor(cText))
	bodyText  = s.Of(s.FontSize(textBody), s.TextColor(cText))
	smallText = s.Of(s.FontSize(textCaption), s.TextColor(cMuted))

	// 按钮三级：主（蓝底白字）、次（白底细边）、幽灵（无边框）。
	// 按钮一律 NoShrink：MyGo 布局默认 flex-shrink 1，空间不够会把
	// 按钮压窄、文字折行；要让的空间由搜索框/地址框这类输入框让。
	btn = s.Of(s.FontSize(textBody), s.Height(26), s.Padding(0, space5), s.Radius(radiusControl), s.NoShrink(true),
		s.Background(cPanel), s.TextColor(cText),
		s.BorderWidth(1), s.BorderColor(cBorderStrong),
		s.Hover(s.Background(cHover), s.BorderColor(cBorderHover)),
		s.Pressed(s.Background(cPressed)),
		s.Disabled(s.TextColor(cDisabled), s.Background(cPanel)))
	btnPrimary = s.Of(s.FontSize(textBody), s.Height(26), s.Padding(0, 14), s.Radius(radiusControl), s.NoShrink(true),
		s.Background(cAccentBtn), s.TextColor(cWhite),
		s.BorderWidth(1), s.BorderColor(cAccentBtn),
		s.Hover(s.Background(cAccentBtnHot), s.BorderColor(cAccentBtnHot)),
		s.Pressed(s.Background(cAccentBtnPressed), s.BorderColor(cAccentBtnPressed)),
		s.Disabled(s.Background(cDisabled), s.BorderColor(cDisabled)))
	btnGhost = s.Of(s.FontSize(textBody), s.Height(26), s.Padding(0, 10), s.Radius(radiusControl), s.NoShrink(true),
		s.TextColor(cMuted), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cHover), s.TextColor(cText)),
		s.Pressed(s.Background(cPressed), s.TextColor(cText)),
		s.Disabled(s.TextColor(cDisabled)))

	// 输入框：白底细边框，聚焦不画框，靠光标定位。
	inputStyle = s.Of(s.FontSize(textBody), s.Height(controlH), s.Padding(0, space4), s.Radius(radiusControl),
		s.Background(cPanel), s.TextColor(cText),
		s.BorderWidth(1), s.BorderColor(cBorderStrong),
	)

	// 列表行：标准行高、柔和选中、悬停反馈。
	rowItem = s.Of(s.Direction(s.Horizontal), s.Padding(space3, space4), s.Gap(space4), s.Align(s.Center),
		s.Radius(radiusControl), s.Cursor(s.CursorPointer), s.Hover(s.Background(cHover)),
		s.Pressed(s.Background(cPressed)),
		s.BorderWidth(1), s.BorderColor(s.Transparent))
	// 表格行 26 高，底部分隔线。
	fileRow = s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, space4), s.Gap(space4),
		s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider),
		s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))

	// 终端标签：激活白底描边，非激活透明灰字，关闭钮是文字。
	tabChip = s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, 2, 0, 10),
		s.Gap(space2), s.Align(s.Center), s.Radius(radiusControl), s.Cursor(s.CursorPointer),
		s.TextColor(cMuted), s.FontSize(textBody), s.Hover(s.Background(cHover), s.TextColor(cText)),
		s.Pressed(s.Background(cPressed)), s.Focused(s.Background(cHover), s.TextColor(cText)),
		s.BorderWidth(1), s.BorderColor(s.Transparent))
	tabChipOn = s.Of(tabChip, s.Background(cPanel), s.TextColor(cAccent),
		s.Hover(s.Background(cSelectionHover), s.TextColor(cAccent)),
		s.Pressed(s.Background(cSelectionHover)),
		s.BorderWidth(1), s.BorderColor(cBorder),
		s.Shadow(s.BoxShadow{Blur: 4, Color: s.RGBA(0, 0, 0, 0.10)}))
	// 关闭钮点击区 24×24，× 只在悬停标签/激活标签/键盘聚焦时显
	// （GroupHover 靠标签行 Group()，激活态在 main.go 叠 Opacity(1)）。
	tabClose = s.Of(s.Direction(s.Horizontal), s.Width(24), s.Height(24),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(radiusSmall),
		s.Cursor(s.CursorPointer), s.TextColor(cMuted), s.Opacity(0),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.GroupHover(s.Opacity(1)), s.Hover(s.Background(cPressed), s.TextColor(cText)),
		s.Pressed(s.Background(s.LightDark(s.Hex("#CDD3DC"), s.Hex("#4A4A4E")))),
		s.Focused(s.Opacity(1)))

	// 顶部工具栏：整行实色材质底 + 底部分隔线，按钮标签都在这一条里。
	// 整条高 35（按钮 26 + 上下内边距 4 + 分隔线 1）。
	bar = s.Of(s.Padding(4, 10), s.Gap(space3), s.Align(s.Center), s.Background(cToolbar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(cBorder))

	// 底部页签：分段胶囊，灰轨道 + 选中白片微阴影。页签高 24（点击区下限），
	// 轨道 28，页签条整条 37（轨道 28 + 外层上下内边距 4 + 分隔线 1）。
	bottomTabTrack = s.Of(s.Direction(s.Horizontal), s.Padding(space1), s.Gap(space1),
		s.Radius(radiusControl+2), s.Background(cTrack), s.NoShrink(true))
	// Height 23 固定：页签高不随字体行高变，没中文字体的机器上也保持点击区。
	bottomTabItem = s.Of(s.Direction(s.Horizontal), s.Padding(1, 12, 1, 10), s.Gap(space3), s.Align(s.Center), s.NoShrink(true),
		s.Height(23),
		s.Cursor(s.CursorPointer), s.TextColor(cMuted), s.FontSize(textBody), s.Radius(radiusControl),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.TextColor(cText)),
		s.Pressed(s.Background(cPressed)), s.Focused(s.Background(cHover), s.TextColor(cText)))
	bottomTabOn = s.Of(bottomTabItem, s.TextColor(cText),
		s.Background(cSegSel), s.Shadow(s.BoxShadow{Blur: 4, Color: s.RGBA(0, 0, 0, 0.12)}),
		s.Hover(s.Background(cSegSel)), s.Pressed(s.Background(cSegSel)))

	// 目录树行。
	treeRow = s.Of(s.Direction(s.Horizontal), s.Height(treeRowH), s.Padding(0, space3), s.Gap(space2),
		s.Align(s.Center), s.Radius(radiusSmall), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
	treeRowOn = s.Of(treeRow, s.Background(cSelection), s.TextColor(cText),
		s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))

	// 图标按钮：26 宽 26 高，悬停出底色，禁用变淡。
	toolBtn = s.Of(s.Direction(s.Horizontal), s.Width(26), s.Height(26), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Radius(radiusControl), s.TextColor(cMuted),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cHover), s.TextColor(cText)),
		s.Pressed(s.Background(cPressed), s.TextColor(cText)),
		s.Focused(s.Background(cHover), s.TextColor(cText)),
		s.Disabled(s.TextColor(cDisabled), s.Cursor(s.CursorDefault)))

	// 危险主按钮：弹窗里删除类确定按钮，红底白字。
	btnDanger = s.Of(btnPrimary, s.Background(cRedBtn), s.BorderColor(cRedBtn),
		s.Hover(s.Background(cRedBtnHot), s.BorderColor(cRedBtnHot)),
		s.Pressed(s.Background(cRedBtnPressed), s.BorderColor(cRedBtnPressed)))

	// 弹窗：圆角 14、柔和阴影，标题 14，内容区留白 18。
	dlgPanel = s.Of(s.Padding(18), s.Gap(space5), s.Background(cPanel), s.Radius(radiusPanel),
		s.BorderWidth(1), s.BorderColor(cBorder),
		s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(15, 23, 42, 0.16)}),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 150 * time.Millisecond}),
		s.Enter(s.Opacity(0), s.Scale(0.98)), s.Exit(s.Opacity(0), s.Scale(0.99)))
	dlgTitle = s.Of(s.FontSize(textTitle), s.TextColor(cText))
	// 弹窗底部按钮：紧凑定宽，容器右对齐（取消左、确定右）。
	dlgBtn        = s.Of(btn, s.MinWidth(88), s.Height(28), s.Padding(0, space6), s.FontSize(textEmphasis))
	dlgBtnPrimary = s.Of(btnPrimary, s.MinWidth(88), s.Height(28), s.Padding(0, space6), s.FontSize(textEmphasis))
	dlgBtnDanger  = s.Of(btnDanger, s.MinWidth(88), s.Height(28), s.Padding(0, space6), s.FontSize(textEmphasis))
	// 浮层（历史/下拉/菜单面板）统一：圆角 10、边框、阴影、150ms 进 100ms 出。
	popoverPanel = s.Of(s.Background(cPanel), s.Radius(radiusControl+2),
		s.BorderWidth(1), s.BorderColor(cBorder),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(15, 23, 42, 0.16)}),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
			ExitDuration: 100 * time.Millisecond, Flip: true}),
		s.Enter(s.Opacity(0), s.Y(4)), s.Exit(s.Opacity(0), s.Y(4)))

	fadeIn150 = s.Of(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut}}), s.Enter(s.Opacity(0)))

	// 空状态：一行次要文字，留白一致。
	emptyText = s.Of(s.FontSize(textBody), s.TextColor(cMuted), s.Padding(space6, space4))
)

// schemeTheme 按配色方案 ID 转框架终端主题，未知 ID 回默认深灰。
func schemeTheme(id string) *terminal.Theme {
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

// searchRow 搜索框外层行：输入框无边框，外层行是框；不画焦点框。
var searchRow = s.Of(inputStyle, s.Padding(0, space4), s.Gap(space3), s.Align(s.Center))

// segmented 分段控件：自绘成底栏页签同款（轨道 12/片 10），
// label 是组名给读屏，选项文字就是可见标签。
func segmented(selected *ui.Signal[int], label string, labels ...string) {
	parts := ui.SegmentedBase(selected)
	parts.Group.Style(bottomTabTrack).Label(label).Children(func() {
		for i, lb := range labels {
			parts.Segment().Style(bottomTabItem, s.Padding(space1, space5, space1, space5),
				s.Dynamic(func() s.Attr {
					if selected.Get() == i {
						return s.Of(s.Background(cSegSel), s.TextColor(cText),
							s.Shadow(s.BoxShadow{Blur: 4, Color: s.RGBA(0, 0, 0, 0.12)}),
							s.Hover(s.Background(cSegSel)), s.Pressed(s.Background(cSegSel)))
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
	appLightTheme = &ui.Theme{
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
		ScrollbarStyle: thinScrollbar,
		Radius:         8, FontSize: textBody, Spacing: 4,
	}
	appDarkTheme = &ui.Theme{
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
		ScrollbarStyle: thinScrollbar,
		Radius:         8, FontSize: textBody, Spacing: 4,
	}
)

// installThemes 每个窗口 view 开头调：框架控件跟应用 token 走。
func installThemes() {
	ui.Current().SetThemes(appLightTheme, appDarkTheme)
}

// menuStyle 右键/弹出菜单面板与行样式统一到浮层体系；菜单瞬时开不做进出动效。
func menuStyle(m *ui.Menu) *ui.Menu {
	m.Style(s.Background(cPanel), s.Radius(radiusControl+2),
		s.BorderWidth(1), s.BorderColor(cBorder),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(15, 23, 42, 0.18)}))
	m.ItemStyle(s.Radius(radiusSmall), s.MinHeight(controlH), s.FontSize(textBody))
	return m
}

// spinner 转圈：reduced-motion 时换静态图标，文字说明照常在旁边。
func spinner(label string) {
	if ui.Current().Preferences().ReduceMotion {
		ui.Icon(iconSized(iconClock, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cMuted)).Label(label).Role(ui.RoleStatus)
		return
	}
	ui.Spinner().Label(label)
}

// progressBar 传输进度：总量未知时框架是无限滑动条，
// reduced-motion 时改静态填充，状态文字照常显示百分比/说明。
func progressBar(frac float64, label string) {
	if frac < 0 && ui.Current().Preferences().ReduceMotion {
		ui.Box().Style(s.Height(6), s.Radius(3), s.Background(cBarTrack), s.MinWidth(40)).
			Label(label).Role(ui.RoleProgress).Children(func() {
			ui.Box().Style(s.Height(6), s.Width(s.Percent(30)), s.Radius(3), s.Background(cAccentBtn))
		})
		return
	}
	ui.ProgressBar(frac).Label(label).Style(s.Width(s.Fill))
}

// emptyState 空状态统一结构：柔和圆角图标槽 + 标题 + 说明 + 可选入口。
func emptyState(icon *ui.SVG, title, desc string, action func()) {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Gap(space3), s.Padding(space6)).Children(func() {
		if icon != nil {
			ui.Row().Style(s.Width(48), s.Height(48), s.Align(s.Center), s.Justify(s.Center),
				s.Margin(0, 0, space2, 0), s.Background(cPanel),
				s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusPanel),
				s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(15, 23, 42, 0.05)})).Children(func() {
				ui.Icon(iconSized(icon, 22)).Style(s.FontSize(22), s.TextColor(cMuted))
			})
		}
		ui.Text(title).Style(s.FontSize(textEmphasis), s.TextColor(cText))
		if desc != "" {
			ui.Text(desc).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.TextAlign(s.Center), s.MaxWidth(360))
		}
		if action != nil {
			ui.Row().Style(s.Margin(space3, 0, 0, 0)).Children(action)
		}
	})
}
