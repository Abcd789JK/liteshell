// Package settings 存应用设置与窗口状态，JSON 落程序目录（便携版）。
package settings

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"

	"github.com/Abcd789JK/liteshell/internal/configfile"
)

// 主题取值。
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// 终端光标样式取值。
const (
	CursorBlock     = "block"
	CursorBar       = "bar"
	CursorUnderline = "underline"
)

// WindowState 是主窗口大小、位置与各分隔条位置。
type WindowState struct {
	X         int              `json:"x,omitempty"`
	Y         int              `json:"y,omitempty"`
	HasPos    bool             `json:"hasPos,omitempty"`
	Width     int              `json:"width"`
	Height    int              `json:"height"`
	Maximized bool             `json:"maximized,omitempty"`
	LeftW     float32          `json:"leftW"`   // 左侧监控列宽
	BottomH   float32          `json:"bottomH"` // 底部面板高
	TreeW     float32          `json:"treeW"`   // 目录树宽
	extra     configfile.Extra // 未知字段原文，写回时带上
}

// RecentLimit 最近连接最多记几条。
const RecentLimit = 20

// Settings 是全部设置项。
type Settings struct {
	Theme                  string      `json:"theme"`
	TerminalFontSize       float64     `json:"terminalFontSize"`
	MonitorIntervalSec     int         `json:"monitorIntervalSec"`
	FollowCd               bool        `json:"followCd"`
	ConfirmCloseWindow     bool        `json:"confirmCloseWindow"`     // 关窗口（退出）先确认，默认开
	ConfirmCloseSession    bool        `json:"confirmCloseSession"`    // 关 SSH 会话标签先确认
	SchemeFollowAppearance bool        `json:"schemeFollowAppearance"` // 终端配色跟随外观浅/深
	AutoSelectTab          bool        `json:"autoSelectTab"`          // 新标签自动选中，默认开
	DangerConfirm          bool        `json:"dangerConfirm"`
	TerminalFontFamily     string      `json:"terminalFontFamily"` // 空为框架默认字体
	CursorStyle            string      `json:"cursorStyle"`
	TerminalScheme         string      `json:"terminalScheme"` // termscheme 方案 ID，未知值由 Lookup 兜底
	ScrollbackLines        int         `json:"scrollbackLines"`
	CopyOnSelect           bool        `json:"copyOnSelect"`
	RightClickPaste        bool        `json:"rightClickPaste"`
	ConnectTimeoutSec      int         `json:"connectTimeoutSec"`
	KeepaliveSec           int         `json:"keepaliveSec"` // 0 为关
	AutoReconnect          bool        `json:"autoReconnect"`
	MonitorProcRows        int         `json:"monitorProcRows"`
	MonitorIface           string      `json:"monitorIface"` // 监控网卡，默认 eth0
	HistoryPoints          int         `json:"historyPoints"`
	ShowHiddenFiles        bool        `json:"showHiddenFiles"`
	DownloadDir            string      `json:"downloadDir"` // 默认桌面 LiteShell 文件夹，空为每次弹窗选
	TransferNotify         bool        `json:"transferNotify"`
	TransferConcurrency    int         `json:"transferConcurrency"` // 传输并发数，1..8
	BottomHidden           bool        `json:"bottomHidden"`        // 底部面板收起，只留页签条
	Window                 WindowState `json:"window"`
	// EditorWidth/EditorHeight 内置编辑器上次关闭的窗口大小，0 为默认 900×640。
	EditorWidth  int `json:"editorWidth,omitempty"`
	EditorHeight int `json:"editorHeight,omitempty"`
	// RecentConnections 最近连接过的连接 ID，最新在前（快速连接列表）。
	RecentConnections []string `json:"recentConnections,omitempty"`
	// RecentCleared 用户点过「清空」：列表保持空，不兜底列全部连接，
	// 直到下一次连接成功重新登记。区分「清空过」和「从未连过」。
	RecentCleared bool `json:"recentCleared,omitempty"`
	// CloseConnWindow 连接成功后关掉连接管理窗口；nil（旧设置没这项）算勾选。
	CloseConnWindow *bool `json:"closeConnWindow,omitempty"`
	// FileColumnWidths 用户拖拽调过的文件表列宽，空为默认布局。
	FileColumnWidths map[string]float32 `json:"fileColumnWidths,omitempty"`
	extra            configfile.Extra
}

func (w *WindowState) UnmarshalJSON(data []byte) error {
	type alias WindowState
	extra, err := configfile.Decode(data, (*alias)(w))
	w.extra = extra
	return err
}

func (w WindowState) MarshalJSON() ([]byte, error) {
	type alias WindowState
	return configfile.Encode((*alias)(&w), w.extra)
}

func (s *Settings) UnmarshalJSON(data []byte) error {
	type alias Settings
	extra, err := configfile.Decode(data, (*alias)(s))
	// density 是已去掉的旧设置（行高固定标准档），读到直接丢、不再写回；
	// 其他未知字段照常保留。
	s.extra = extra.Strip("density", "confirmClose").StripContains("password", "passwd", "passphrase", "secret", "token", "proxyPassword", "privateKey", "credential", "apiKey", "cookie", "jwt", "bearer")
	if err == nil {
		// 旧版只有一个 confirmClose：新字段没写时两项同值迁移，
		// 写了哪项哪项以新值为准。
		var probe struct {
			Legacy  *bool `json:"confirmClose"`
			Window  *bool `json:"confirmCloseWindow"`
			Session *bool `json:"confirmCloseSession"`
		}
		if json.Unmarshal(data, &probe) == nil && probe.Legacy != nil {
			if probe.Window == nil {
				s.ConfirmCloseWindow = *probe.Legacy
			}
			if probe.Session == nil {
				s.ConfirmCloseSession = *probe.Legacy
			}
		}
	}
	return err
}

// MarshalJSON 只写与 Default() 不同的设置项；指针影子结构体保证
// 默认 true 的项写 false 时不被 omitempty 吞掉。
func (s Settings) MarshalJSON() ([]byte, error) {
	d := Default()
	shadow := struct {
		Theme                  *string            `json:"theme,omitempty"`
		TerminalFontSize       *float64           `json:"terminalFontSize,omitempty"`
		MonitorIntervalSec     *int               `json:"monitorIntervalSec,omitempty"`
		FollowCd               *bool              `json:"followCd,omitempty"`
		ConfirmCloseWindow     *bool              `json:"confirmCloseWindow,omitempty"`
		ConfirmCloseSession    *bool              `json:"confirmCloseSession,omitempty"`
		SchemeFollowAppearance *bool              `json:"schemeFollowAppearance,omitempty"`
		AutoSelectTab          *bool              `json:"autoSelectTab,omitempty"`
		DangerConfirm          *bool              `json:"dangerConfirm,omitempty"`
		TerminalFontFamily     *string            `json:"terminalFontFamily,omitempty"`
		CursorStyle            *string            `json:"cursorStyle,omitempty"`
		TerminalScheme         *string            `json:"terminalScheme,omitempty"`
		ScrollbackLines        *int               `json:"scrollbackLines,omitempty"`
		CopyOnSelect           *bool              `json:"copyOnSelect,omitempty"`
		RightClickPaste        *bool              `json:"rightClickPaste,omitempty"`
		ConnectTimeoutSec      *int               `json:"connectTimeoutSec,omitempty"`
		KeepaliveSec           *int               `json:"keepaliveSec,omitempty"`
		AutoReconnect          *bool              `json:"autoReconnect,omitempty"`
		MonitorProcRows        *int               `json:"monitorProcRows,omitempty"`
		MonitorIface           *string            `json:"monitorIface,omitempty"`
		HistoryPoints          *int               `json:"historyPoints,omitempty"`
		ShowHiddenFiles        *bool              `json:"showHiddenFiles,omitempty"`
		DownloadDir            *string            `json:"downloadDir,omitempty"`
		TransferNotify         *bool              `json:"transferNotify,omitempty"`
		TransferConcurrency    *int               `json:"transferConcurrency,omitempty"`
		BottomHidden           *bool              `json:"bottomHidden,omitempty"`
		Window                 WindowState        `json:"window"`
		EditorWidth            *int               `json:"editorWidth,omitempty"`
		EditorHeight           *int               `json:"editorHeight,omitempty"`
		RecentConnections      []string           `json:"recentConnections,omitempty"`
		RecentCleared          bool               `json:"recentCleared,omitempty"`
		CloseConnWindow        *bool              `json:"closeConnWindow,omitempty"`
		FileColumnWidths       map[string]float32 `json:"fileColumnWidths,omitempty"`
	}{
		Theme:                  nonDefault(s.Theme, d.Theme),
		TerminalFontSize:       nonDefault(s.TerminalFontSize, d.TerminalFontSize),
		MonitorIntervalSec:     nonDefault(s.MonitorIntervalSec, d.MonitorIntervalSec),
		FollowCd:               nonDefault(s.FollowCd, d.FollowCd),
		ConfirmCloseWindow:     nonDefault(s.ConfirmCloseWindow, d.ConfirmCloseWindow),
		ConfirmCloseSession:    nonDefault(s.ConfirmCloseSession, d.ConfirmCloseSession),
		SchemeFollowAppearance: nonDefault(s.SchemeFollowAppearance, d.SchemeFollowAppearance),
		AutoSelectTab:          nonDefault(s.AutoSelectTab, d.AutoSelectTab),
		DangerConfirm:          nonDefault(s.DangerConfirm, d.DangerConfirm),
		TerminalFontFamily:     nonDefault(s.TerminalFontFamily, d.TerminalFontFamily),
		CursorStyle:            nonDefault(s.CursorStyle, d.CursorStyle),
		TerminalScheme:         nonDefault(s.TerminalScheme, d.TerminalScheme),
		ScrollbackLines:        nonDefault(s.ScrollbackLines, d.ScrollbackLines),
		CopyOnSelect:           nonDefault(s.CopyOnSelect, d.CopyOnSelect),
		RightClickPaste:        nonDefault(s.RightClickPaste, d.RightClickPaste),
		ConnectTimeoutSec:      nonDefault(s.ConnectTimeoutSec, d.ConnectTimeoutSec),
		KeepaliveSec:           nonDefault(s.KeepaliveSec, d.KeepaliveSec),
		AutoReconnect:          nonDefault(s.AutoReconnect, d.AutoReconnect),
		MonitorProcRows:        nonDefault(s.MonitorProcRows, d.MonitorProcRows),
		MonitorIface:           nonDefault(s.MonitorIface, d.MonitorIface),
		HistoryPoints:          nonDefault(s.HistoryPoints, d.HistoryPoints),
		ShowHiddenFiles:        nonDefault(s.ShowHiddenFiles, d.ShowHiddenFiles),
		DownloadDir:            nonDefault(s.DownloadDir, d.DownloadDir),
		TransferNotify:         nonDefault(s.TransferNotify, d.TransferNotify),
		TransferConcurrency:    nonDefault(s.TransferConcurrency, d.TransferConcurrency),
		BottomHidden:           nonDefault(s.BottomHidden, d.BottomHidden),
		Window:                 s.Window,
		EditorWidth:            nonDefault(s.EditorWidth, 0),
		EditorHeight:           nonDefault(s.EditorHeight, 0),
		RecentConnections:      s.RecentConnections,
		RecentCleared:          s.RecentCleared,
		CloseConnWindow:        s.CloseConnWindow,
		FileColumnWidths:       s.FileColumnWidths,
	}
	return configfile.Encode(&shadow, s.extra)
}

// nonDefault 值与默认相同返回 nil（Marshal 时省略），不同返回指向副本的指针。
func nonDefault[T comparable](v, def T) *T {
	if v == def {
		return nil
	}
	return &v
}

// CloseConnAfterConnect 连接成功后是否关连接管理窗口，默认关。
func (s Settings) CloseConnAfterConnect() bool {
	return s.CloseConnWindow == nil || *s.CloseConnWindow
}

// Clone 深拷贝：切片、map、指针都复制，改副本不影响原件
// （Save 前净化副本、后台读设置快照用）。
func (s Settings) Clone() Settings {
	out := s
	out.RecentConnections = append([]string(nil), s.RecentConnections...)
	if s.FileColumnWidths != nil {
		out.FileColumnWidths = make(map[string]float32, len(s.FileColumnWidths))
		for k, v := range s.FileColumnWidths {
			out.FileColumnWidths[k] = v
		}
	}
	if s.CloseConnWindow != nil {
		v := *s.CloseConnWindow
		out.CloseConnWindow = &v
	}
	return out
}

// TouchRecent 把连接记到最近列表最前：去重、上限 RecentLimit。
func (s *Settings) TouchRecent(id string) {
	if id == "" {
		return
	}
	s.RecentCleared = false
	out := []string{id}
	for _, old := range s.RecentConnections {
		if old != "" && old != id && len(out) < RecentLimit {
			out = append(out, old)
		}
	}
	s.RecentConnections = out
}

// RemoveRecent 从最近列表去掉一条（连接被删除时）。
func (s *Settings) RemoveRecent(id string) {
	out := make([]string, 0, len(s.RecentConnections))
	for _, old := range s.RecentConnections {
		if old != id {
			out = append(out, old)
		}
	}
	s.RecentConnections = out
}

// ClearRecent 清空最近记录并记住清空过，快速连接列表保持空。
func (s *Settings) ClearRecent() {
	s.RecentConnections = nil
	s.RecentCleared = true
}

// QuickIDs 快速连接列表要显示的连接 ID：有最近记录列最近的（过滤已删）；
// 从未连过（无记录且没清空过）列全部方便首连；清空过就真的空。
func QuickIDs(recent []string, cleared bool, valid map[string]bool, all []string) []string {
	if ids := ValidRecent(recent, valid); len(ids) > 0 {
		return ids
	}
	if len(recent) == 0 && !cleared {
		return append([]string(nil), all...) // 副本，调用方改不影响原表
	}
	return nil
}

// ValidRecent 过滤掉已不存在的连接 ID，顺序不变。
func ValidRecent(ids []string, valid map[string]bool) []string {
	var out []string
	for _, id := range ids {
		if valid[id] {
			out = append(out, id)
		}
	}
	return out
}

// Default 是出厂设置。
func Default() Settings {
	return Settings{
		Theme:               ThemeSystem,
		TerminalFontSize:    12,
		MonitorIntervalSec:  2,
		FollowCd:            true,
		ConfirmCloseWindow:  true,
		AutoSelectTab:       true,
		DangerConfirm:       true,
		CursorStyle:         CursorBlock,
		TerminalScheme:      "default",
		ScrollbackLines:     5000,
		ConnectTimeoutSec:   15,
		KeepaliveSec:        30,
		MonitorProcRows:     5,
		MonitorIface:        "eth0",
		HistoryPoints:       60,
		ShowHiddenFiles:     true,
		DownloadDir:         DefaultDownloadDir(),
		TransferConcurrency: 3,
		Window: WindowState{
			Width: 1680, Height: 1020, LeftW: 210, BottomH: 250, TreeW: 180,
		},
	}
}

// DefaultDownloadDir 下载默认目录：桌面下的 LiteShell 文件夹，
// 首次下载时自动创建。拿不到 home 返回空（每次弹窗选）。
func DefaultDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Desktop", "LiteShell")
}

// Load 读设置；文件不存在返回默认，坏 JSON 返回默认加错误（不覆盖原文件）。
// 只写了一部分字段时其余取默认。
func Load(path string) (Settings, error) {
	s := Default()
	data, err := configfile.ReadLimited(path, 4<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	// 先探有没有 window.x/y，决定 HasPos（0,0 也是合法位置）
	var probe struct {
		Window map[string]json.RawMessage `json:"window"`
	}
	_ = json.Unmarshal(data, &probe)
	if err := json.Unmarshal(data, &s); err != nil {
		return Default(), configfile.WithBrokenBackup(path, data, err)
	}
	if probe.Window != nil {
		_, hasX := probe.Window["x"]
		_, hasY := probe.Window["y"]
		_, hasPosField := probe.Window["hasPos"]
		if hasX && hasY && !hasPosField {
			s.Window.HasPos = true
		}
	}
	s.Sanitize()
	return s, nil
}

// Save 原子写设置，权限 0600，未知字段一并带上。
// 写前对深拷贝副本 Sanitize：落盘值合法，又不改调用方手里的设置
// （值接收者的切片/map 本与原件共享，必须先 Clone）。
func (s Settings) Save(path string) error {
	cp := s.Clone()
	cp.Sanitize()
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	return configfile.WriteAtomic(path, append(data, '\n'))
}

// Sanitize 把越界/非法值拉回合理范围。
func (s *Settings) Sanitize() {
	switch s.Theme {
	case ThemeSystem, ThemeLight, ThemeDark:
	default:
		s.Theme = ThemeSystem
	}
	s.TerminalFontSize = clamp(s.TerminalFontSize, 10, 24)
	// 刷新间隔只认 0/1/2/3/5（0 为关闭），取不大于它的最大档
	interval := 0
	for _, v := range []int{0, 1, 2, 3, 5} {
		if s.MonitorIntervalSec >= v {
			interval = v
		}
	}
	s.MonitorIntervalSec = interval
	switch s.CursorStyle {
	case CursorBlock, CursorBar, CursorUnderline:
	default:
		s.CursorStyle = CursorBlock
	}
	if s.MonitorIface == "" {
		s.MonitorIface = "eth0" // 旧版自动选择的空值按默认 eth0
	}
	if s.TerminalScheme == "" {
		s.TerminalScheme = "default" // 具体值不校验，termscheme.Lookup 兜底
	}
	s.TransferConcurrency = clampInt(s.TransferConcurrency, 1, 8)
	s.ScrollbackLines = clampInt(s.ScrollbackLines, 500, 50000)
	s.ConnectTimeoutSec = clampInt(s.ConnectTimeoutSec, 3, 120)
	s.KeepaliveSec = clampInt(s.KeepaliveSec, 0, 600)
	s.MonitorProcRows = clampInt(s.MonitorProcRows, 3, 15)
	s.HistoryPoints = clampInt(s.HistoryPoints, 30, 240)
	seen := map[string]bool{}
	recent := make([]string, 0, min(len(s.RecentConnections), RecentLimit))
	for _, id := range s.RecentConnections {
		if id != "" && !seen[id] && len(recent) < RecentLimit {
			seen[id] = true
			recent = append(recent, id)
		}
	}
	if len(recent) == 0 {
		recent = nil
	}
	s.RecentConnections = recent
	if len(recent) > 0 {
		s.RecentCleared = false // 有记录就不算清空状态
	}
	if len(s.FileColumnWidths) > 0 {
		limits := map[string][2]float32{"name": {72, 1200}, "size": {68, 400}, "type": {44, 400}, "time": {132, 400}, "mode": {72, 400}, "owner": {64, 400}}
		widths := make(map[string]float32, len(s.FileColumnWidths)) // 新 map，不改共享原件
		for id, width := range s.FileColumnWidths {
			lim, ok := limits[id]
			if !ok || width != width {
				continue
			}
			widths[id] = float32(clamp(float64(width), float64(lim[0]), float64(lim[1])))
		}
		if len(widths) == 0 {
			s.FileColumnWidths = nil
		} else {
			s.FileColumnWidths = widths
		}
	}
	if s.EditorWidth < 0 {
		s.EditorWidth = 0
	} else if s.EditorWidth > 10000 {
		s.EditorWidth = 10000
	}
	if s.EditorHeight < 0 {
		s.EditorHeight = 0
	} else if s.EditorHeight > 10000 {
		s.EditorHeight = 10000
	}
	w := &s.Window
	w.Width = int(clamp(float64(w.Width), 900, 10000))
	w.Height = int(clamp(float64(w.Height), 560, 10000))
	w.LeftW = float32(clamp(float64(w.LeftW), 170, 600))
	w.BottomH = float32(clamp(float64(w.BottomH), 100, 900))
	w.TreeW = float32(clamp(float64(w.TreeW), 110, 420))
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// DefaultLayout 三栏默认尺寸照 FinalShell 固定像素：监控列 210、
// 底部面板 250、目录树 180，不随窗口比例涨，多出来的全给终端。
// 小窗口按比例钳小保终端区：左列不超窗宽 28%、底部不超窗高 40%、
// 目录树不超右侧宽 30%，且各有下限。
func DefaultLayout(winW, winH int) (leftW, bottomH, treeW float32) {
	leftW = float32(math.Round(min(210, clamp(float64(winW)*0.28, 180, 210))))
	bottomH = float32(math.Round(min(250, clamp(float64(winH)*0.40, 180, 250))))
	treeW = float32(math.Round(min(180, clamp((float64(winW)-float64(leftW))*0.30, 140, 180))))
	return leftW, bottomH, treeW
}

// EditorSize 编辑器开窗大小：没存过（0）用默认 900×640，存过按存的，
// 太小钳到 480×320 下限；上限由开窗时按工作区钳。
func EditorSize(w, h int) (int, int) {
	if w <= 0 {
		w = 900
	}
	if h <= 0 {
		h = 640
	}
	return min(max(w, 480), 10000), min(max(h, 320), 10000)
}

// FitToWorkArea 把窗口大小钳进工作区，小屏幕上默认 1680×1020 不会超出。
// 有保存位置时按与窗口重叠最多的那块屏算，没有就按主屏（primary 下标）算；
// 位置也拉回工作区内。areas 为空原样返回。
func FitToWorkArea(state WindowState, areas []Rect, primary int) WindowState {
	if len(areas) == 0 {
		return state
	}
	area := areas[0]
	if primary >= 0 && primary < len(areas) {
		area = areas[primary]
	}
	if state.HasPos {
		var best int64
		for _, a := range areas {
			ow := int64(min(state.X+state.Width, a.X+a.Width) - max(state.X, a.X))
			oh := int64(min(state.Y+state.Height, a.Y+a.Height) - max(state.Y, a.Y))
			if ow > 0 && oh > 0 && ow*oh > best {
				best, area = ow*oh, a
			}
		}
	}
	if area.Width > 0 {
		state.Width = min(state.Width, area.Width)
	}
	if area.Height > 0 {
		state.Height = min(state.Height, area.Height)
	}
	if state.HasPos {
		state.X = clampInt(state.X, area.X, area.X+max(area.Width-state.Width, 0))
		state.Y = clampInt(state.Y, area.Y, area.Y+max(area.Height-state.Height, 0))
	}
	return state
}

// Rect 是屏幕坐标矩形（恢复位置校验用）。
type Rect struct{ X, Y, Width, Height int }

// VisibleEnough 窗口在任一屏幕工作区里露得够多（标题栏可达）才恢复位置。
func VisibleEnough(r Rect, areas []Rect) bool {
	for _, a := range areas {
		overlapW := min(r.X+r.Width, a.X+a.Width) - max(r.X, a.X)
		// 标题栏在顶部：窗口顶边要在工作区内，且至少露 120 宽、40 高
		if overlapW >= 120 && r.Y >= a.Y-8 && r.Y < a.Y+a.Height-40 {
			return true
		}
	}
	return false
}
