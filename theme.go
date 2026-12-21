// 主题 token 与通用组件在 internal/theme，这里留同名别名，调用点不变。
package main

import (
	"github.com/Abcd789JK/liteshell/internal/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var appDarkTheme = theme.AppDarkTheme
var appLightTheme = theme.AppLightTheme
var bar = theme.Bar
var barColor = theme.BarColor
var bodyText = theme.BodyText
var bottomTabItem = theme.BottomTabItem
var bottomTabOn = theme.BottomTabOn
var btn = theme.Btn
var btnGhost = theme.BtnGhost
var btnPrimary = theme.BtnPrimary
var cAccent = theme.CAccent
var cAccentBtn = theme.CAccentBtn
var cBarAlert = theme.CBarAlert
var cBarCPU = theme.CBarCPU
var cBarSwap = theme.CBarSwap
var cBarTrack = theme.CBarTrack
var cBorder = theme.CBorder
var cBorderStrong = theme.CBorderStrong
var cChartLat = theme.CChartLat
var cChartLatText = theme.CChartLatText
var cChartRx = theme.CChartRx
var cChartRxText = theme.CChartRxText
var cChartTx = theme.CChartTx
var cChartTxText = theme.CChartTxText
var cDisabled = theme.CDisabled
var cDivider = theme.CDivider
var cErrBg = theme.CErrBg
var cErrBorder = theme.CErrBorder
var cFolder = theme.CFolder
var cGreen = theme.CGreen
var cHover = theme.CHover
var cInfoBg = theme.CInfoBg
var cInfoBorder = theme.CInfoBorder
var cMaterial = theme.CMaterial
var cMuted = theme.CMuted
var cNoticeBg = theme.CNoticeBg
var cOrange = theme.COrange
var cPanel = theme.CPanel
var cPressed = theme.CPressed
var cRed = theme.CRed
var cSelection = theme.CSelection
var cSelectionHover = theme.CSelectionHover
var cText = theme.CText
var cToolbar = theme.CToolbar
var cWarnBg = theme.CWarnBg
var cWarnBorder = theme.CWarnBorder
var cWhite = theme.CWhite
var cWindow = theme.CWindow
var cZebra = theme.CZebra

var dlgBtn = theme.DlgBtn
var dlgBtnDanger = theme.DlgBtnDanger
var dlgBtnPrimary = theme.DlgBtnPrimary

const dlgL = theme.DlgL
const dlgM = theme.DlgM

var dlgPanel = theme.DlgPanel

const dlgS = theme.DlgS

var dlgTitle = theme.DlgTitle
var emptyState = theme.EmptyState
var emptyText = theme.EmptyText
var fadeIn150 = theme.FadeIn150
var fileIconColor = theme.FileIconColor
var fileRow = theme.FileRow

const fileRowH = theme.FileRowH

var fill = theme.Fill
var gutterRight = theme.GutterRight
var inputStyle = theme.InputStyle
var installThemes = theme.InstallThemes
var menuStyle = theme.MenuStyle
var mono = theme.Mono
var muted = theme.Muted
var pane = theme.Pane
var paneHead = theme.PaneHead
var popoverPanel = theme.PopoverPanel
var progressBar = theme.ProgressBar

const radiusControl = theme.RadiusControl
const radiusPanel = theme.RadiusPanel
const radiusSmall = theme.RadiusSmall

var schemeTheme = theme.SchemeTheme

const scrollGutter = theme.ScrollGutter

var searchRow = theme.SearchRow
var segmented = theme.Segmented
var smallText = theme.SmallText

const space1 = theme.Space1
const space2 = theme.Space2
const space3 = theme.Space3
const space4 = theme.Space4
const space5 = theme.Space5
const space6 = theme.Space6

var tabChip = theme.TabChip
var tabChipOn = theme.TabChipOn
var tabClose = theme.TabClose

const textBody = theme.TextBody
const textCaption = theme.TextCaption
const textEmphasis = theme.TextEmphasis
const textTitle = theme.TextTitle

var thinScrollbar = theme.ThinScrollbar
var toolBtn = theme.ToolBtn
var treeRow = theme.TreeRow

const treeRowH = theme.TreeRowH

var treeRowOn = theme.TreeRowOn

const windowBG = theme.WindowBG

// spinner 转圈：reduced-motion 时换静态图标，文字说明照常在旁边。
func spinner(label string) {
	if ui.Current().Preferences().ReduceMotion {
		ui.Icon(iconSized(iconClock, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cMuted)).Label(label).Role(ui.RoleStatus)
		return
	}
	ui.Spinner().Label(label)
}
