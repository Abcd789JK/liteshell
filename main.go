// LiteShell：四分屏布局、连接管理、多标签终端、监控、命令框、快捷命令与 SFTP。
package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/keyfile"
	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/shellcwd"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/termscheme"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans" // 框架自带文案（终端/编辑器右键菜单等）显示中文
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tab 是一个打开的 SSH 终端标签。
type tab struct {
	id        string
	connID    string
	title     string
	detail    string   // 连接信息 user@host:port
	host      string   // 监控区显示的 IP/主机
	monCache  *monView // 上次监控快照，切回标签先显示它不等采集
	monIfaces []string
	term      *terminal.Terminal
	sess      *sshconn.Session
	exited    *ui.Signal[bool]
	chip      ui.Element // 工具栏标签元素，激活时滚入可见区

	// SFTP 状态，每标签一份，懒创建。filesMu 保护 files 指针的
	// 创建/关闭/读取，后台与主线程并发访问不重复建、不读到已关的。
	filesMu       sync.Mutex
	files         *files.Client
	fileDir       string
	fileHome      string
	fileEntries   []files.Entry
	fileSel       string
	fileErr       string // 目录打开失败的人话提示，空为无
	fileErrDetail string // 原始错误，只进提示条 tooltip
	fileLoading   bool
	fileHist      files.History
	fileSeq       atomic.Int64
	tree          *dirtree.Tree           // 左侧目录树，懒创建
	termDir       string                  // 终端 OSC 7 报告的当前目录
	shellDir      string                  // /proc 查到的终端 shell 当前目录
	shellPID      int                     // 认准的终端 shell 进程号
	reconnects    int                     // 自动重连已试次数
	forwards      []sshconn.ForwardStatus // 转发启动状态，监控列显示
	reconnecting  *ui.Signal[bool]        // 正在重连（切换按钮禁用）
	autoAttempt   *ui.Signal[int]         // 自动重连第几次，0 为无
	reconnectErr  *ui.Signal[string]      // 上次重连失败原因，弹窗与标签提示用
	manualDisc    *ui.Signal[bool]        // 主动断开，不触发自动重连
	autoGen       int                     // 自动重连计时作废计数
	sessionGen    int                     // 会话代数，旧终端退出回调不误报
}

type app struct {
	win        *mygo.Window
	alertsMain *alertCenter
	alertsConn *alertCenter
	alertsKey  *alertCenter
	alertsSet  *alertCenter
	editors    []*editorWin
	cfgPath    string
	cfgStamp   fileStamp // 配置文件落盘戳，多实例改过就拒绝覆盖（审核 15）
	cfg        *store.Config
	known      *knownhosts.Store
	conns      *ui.Signal[[]store.Connection]
	selected   *ui.Signal[string]
	tabs       *ui.Signal[[]*tab]
	activeTab  *ui.Signal[string]
	tabSeq     atomic.Int64

	leftW *ui.Signal[float32]
	sftpH *ui.Signal[float32]
	treeW *ui.Signal[float32]
	// 三个分隔条元素，双击恢复值随窗口大小重算（refreshSplitResets）。
	leftSplit, bottomSplit, treeSplit *ui.SplitElement

	// 设置与窗口状态
	setMu             sync.Mutex
	settings          settings.Settings
	settingsPath      string
	setStamp          fileStamp
	settingsBroken    bool
	setWin            *mygo.Window
	setPage           *ui.Signal[int]
	setVer            *ui.Signal[int] // 设置变化计数，样式靠它重画
	setTheme          *ui.Signal[int]
	setFont           *ui.Signal[float64]
	setFontFamily     *ui.Signal[string]
	setCursor         *ui.Signal[int]
	setScrollback     *ui.Signal[int]
	setCopyOnSelect   *ui.Signal[bool]
	setRightPaste     *ui.Signal[bool]
	setTimeout        *ui.Signal[int]
	setKeepalive      *ui.Signal[int]
	setAutoRecon      *ui.Signal[bool]
	setInterval       *ui.Signal[int]
	setProcRows       *ui.Signal[int]
	setHistPoints     *ui.Signal[int]
	setFollow         *ui.Signal[bool]
	setShowHidden     *ui.Signal[bool]
	setDownloadDir    *ui.Signal[string]
	setTransferNote   *ui.Signal[bool]
	setConfirmWindow  *ui.Signal[bool]
	setConfirmSession *ui.Signal[bool]
	setSchemeFollow   *ui.Signal[bool]
	setAutoSelect     *ui.Signal[bool]
	setDanger         *ui.Signal[bool]
	setScheme         *ui.Signal[string]
	setSchemeOpts     *ui.Signal[[]string]
	setConcurrency    *ui.Signal[int]
	lastNormal        mygo.Rectangle
	forceClose        bool

	connWin    *mygo.Window
	connSearch *ui.Signal[string]
	recent     *ui.Signal[[]string] // 最近连接 ID，最新在前（快速连接列表）
	recentOff  *ui.Signal[bool]     // 点过清空：快速连接保持空，不列全部
	connecting *ui.Signal[[]string] // 正在拨号的连接名，工具栏转圈提示用

	// 连接管理
	connShowDeleted  *ui.Signal[bool]
	connGroupFilter  *ui.Signal[string] // all / none / g:文件夹名
	connGroupOptions *ui.Signal[[]string]
	connCloseAfter   *ui.Signal[bool]
	connSelGroup     *ui.Signal[string] // 选中的文件夹，空为没选
	expandedGroups   map[string]bool
	expandedVer      *ui.Signal[int]
	folderFormOpen   *ui.Signal[bool]
	folderEditOld    string // 空为新建文件夹
	fFolderName      *ui.Signal[string]
	folderDelOpen    *ui.Signal[bool]
	folderDelName    string
	purgeOpen        *ui.Signal[bool]
	purgeID          string
	keyWin           *mygo.Window
	keySel           *ui.Signal[string]
	keyVer           *ui.Signal[int]
	keyFormOpen      *ui.Signal[bool]
	fKeyName         *ui.Signal[string]
	fKeyFile         *ui.Signal[string]
	fKeyPass         *ui.Signal[string]
	keyDelOpen       *ui.Signal[bool]
	keyDelID         string

	closeTabOpen   *ui.Signal[bool]
	closeTabTarget *tab

	sysInfoOpen *ui.Signal[bool]
	sysInfoData *ui.Signal[*monitor.SysInfo]

	// 底部面板三页签与传输记录
	bottomTab         *ui.Signal[int]
	bottomHidden      *ui.Signal[bool] // 底栏收起，只留页签条
	bottomHPrev       float32          // 收起前的底栏高度，展开时恢复
	treeVer           *ui.Signal[int]
	treeSel           string // 目录树右键选中的目录，空为跟随当前目录高亮
	transfers         *transfers.Registry
	transferQueue     *transfers.Queue
	dropOver          *ui.Signal[bool] // 文件拖到文件面板上方时高亮
	transferList      *ui.Signal[[]transfers.Record]
	finishedTransfers *ui.Signal[int]
	transferUndo      *ui.Signal[[]transfers.Record] // 刚清空的已完成传输，可撤销
	transferJobsMu    sync.Mutex
	transferJobs      map[int64]*transferJob // 取消/重试入口，按记录 id
	transferGate      *targetGate            // 同一本地目标下载串行门
	treeLoading       map[string]bool        // 目录树在飞的层，主线程访问

	// 连接表单
	formOpen          *ui.Signal[bool]
	formPage          *ui.Signal[int] // 表单左导航页：0 连接，1 代理，2 隧道
	editingID         string
	formNeedsPassword bool // 复制出来的连接没带密码，保存前必须填
	fName             *ui.Signal[string]
	fGroupSel         *ui.Signal[string] // 文件夹名，空为未分组，formGroupNew 为新建
	fGroupNew         *ui.Signal[string]
	formGroupOptions  *ui.Signal[[]string]
	fHost             *ui.Signal[string]
	fPort             *ui.Signal[string]
	fUser             *ui.Signal[string]
	fNote             *ui.Signal[string]
	fAuth             *ui.Signal[int] // 0 密码，1 密钥
	fPassword         *ui.Signal[string]
	fKeySel           *ui.Signal[string] // 登记密钥 ID，空为手动填路径
	formKeyOptions    *ui.Signal[[]string]
	fKeyPath          *ui.Signal[string]
	fJumpSel          *ui.Signal[string] // 跳板机连接 ID，空为直连
	formJumpOptions   *ui.Signal[[]string]
	fProxyType        *ui.Signal[string] // 空不使用，socks5 / http
	formProxyOptions  *ui.Signal[[]string]
	fProxyHost        *ui.Signal[string]
	fProxyPort        *ui.Signal[string]
	fProxyUser        *ui.Signal[string]
	fProxyPassword    *ui.Signal[string]
	fwdRules          []store.ForwardRule // 表单里的隧道规则，保存时随连接落盘
	fwdWarnAck        string              // 非回环转发警告已确认的规则签名
	fwdVer            *ui.Signal[int]     // 规则变了重画表格/导航条数
	fwdSel            *ui.Signal[int]     // 表格选中行，-1 无
	fwdEditOpen       *ui.Signal[bool]    // 添加/编辑隧道弹窗
	fwdEditIdx        int                 // 编辑的行，-1 为添加
	fwdEditErr        *ui.Signal[string]  // 弹窗内校验红字
	eFwdType          *ui.Signal[string]
	eFwdListenAddr    *ui.Signal[string]
	eFwdListenPort    *ui.Signal[string]
	eFwdTargetAddr    *ui.Signal[string]
	eFwdTargetPort    *ui.Signal[string]
	eFwdEnabled       *ui.Signal[bool]
	fwdEditEls        map[string]ui.Element // 弹窗字段，校验失败聚焦
	formErr           *ui.Signal[string]    // 表单校验错误，内联红字显示
	formEls           map[string]ui.Element // 表单字段元素，校验失败聚焦出错字段
	pwPromptOpen      *ui.Signal[bool]      // 连接时手输密码弹窗（没存密码/凭据库不可用）
	pwPromptText      *ui.Signal[string]    // 手输的密码
	pwPromptTitle     string                // 弹窗标题，主线程写
	pwPromptBody      string                // 弹窗说明，主线程写
	pwPromptResult    chan string           // 手输结果，空为取消
	pwPromptMu        sync.Mutex            // 同时只弹一个手输框

	deleteOpen *ui.Signal[bool]
	deleteID   string

	// SFTP 面板（显示当前标签的那份）
	filePath         *ui.Signal[string]
	fileList         *ui.Signal[[]files.Entry]
	fileSel          *ui.Signal[string]
	fileMsg          *ui.Signal[string]
	fileNotice       *ui.Signal[string] // 目录打开失败提示条文案，空为不显示
	fileNoticeDetail *ui.Signal[string]
	fileReady        *ui.Signal[bool]
	fileFilter       *ui.Signal[string]
	fileSearch       *ui.Signal[bool] // 搜索框展开（点搜索图标切换）
	// 文件表过滤+排序缓存：键不变不重算（表数据函数每帧都可能被叫）
	fileCacheKey    string
	fileCacheList   []files.Entry
	fileCacheResult []files.Entry
	fileSort        *ui.Signal[int] // 排序字段*2+降序，见 files.SortKey
	fileOrder       *ui.Signal[ui.SortOrder]
	fileColLayout   *ui.Signal[ui.TableLayout] // 文件表列宽（拖拽调过才有值）
	fileNav         *ui.Signal[int]            // 历史栈变化计数，刷新后退/前进可用态
	followCd        *ui.Signal[bool]
	nameOpen        *ui.Signal[bool]
	nameInput       *ui.Signal[string]
	nameMode        string // mkdir 或 rename
	nameTarget      string
	nameDir         string // 操作所在目录，空为当前目录（目录树右键用）
	delFileOpen     *ui.Signal[bool]
	delTarget       files.Entry
	delDir          string // 删除目标所在目录，空为当前目录
	rmOpen          *ui.Signal[bool]
	rmPath          string // 快速删除目标完整路径
	fileClipTab     *tab   // 复制来源标签，跨标签不粘贴
	fileClipPath    string // 复制的远程完整路径，空为没复制
	fileClipName    string
	fileClipIsDir   bool
	chmodOpen       *ui.Signal[bool]
	chmodTarget     files.Entry
	chmodDir        string              // 改权限目标所在目录，空为当前目录
	chmodBits       [9]*ui.Signal[bool] // rwxrwxrwx，特殊位不显示、保存时保留原值
	chmodCount      *ui.Signal[int]     // 递归项数，-1 未知/统计中
	chmodConfirm    *ui.Signal[bool]
	cmdPath         string
	cmdBroken       bool // commands.json 读不懂时不覆盖
	cmdGroupsSig    *ui.Signal[[]commands.Group]
	cmdGroupNames   *ui.Signal[[]string]
	cmdFormOpen     *ui.Signal[bool]
	cmdEditGroup    string
	cmdEditName     string
	fCmdName        *ui.Signal[string]
	fCmdBody        *ui.Signal[string]
	fCmdGroup       *ui.Signal[string]
	fCmdNewGroup    *ui.Signal[string]
	fCmdConfirm     *ui.Signal[bool]
	groupFormOpen   *ui.Signal[bool]
	groupEditOld    string
	fGroupName      *ui.Signal[string]
	cmdDelOpen      *ui.Signal[bool]
	cmdDelGroup     string
	cmdDelName      string
	groupDelOpen    *ui.Signal[bool]
	groupDelName    string
	cmdInput        *ui.Signal[string]
	cmdSelGroup     *ui.Signal[string] // 命令页签选中的分类，空为全部

	// 命令栏历史与补全
	cmdHist       *cmdhist.Store
	cmdNav        *cmdhist.Navigator
	cmdSuggest    *ui.Signal[[]string]
	cmdSuggestOff bool // Esc 关掉或翻历史时暂时不弹，输入变化后恢复
	cmdHistOpen   *ui.Signal[bool]
	cmdHistSel    *ui.Signal[int] // 历史列表键盘选中行
	cmdInputEl    ui.Element      // 命令输入框，历史选中后把焦点还回去
	termEl        ui.Element      // 当前终端元素，F6 轮换焦点用
	bottomTabEl   ui.Element      // 底栏文件页签，F6 轮换焦点用
	filePaneEl    ui.Element      // 文件面板，量宽算文件名列封顶
	toolbarEl     ui.Element      // 工具栏连接管理按钮，F6 轮换焦点用
	fileAddrEl    ui.Element      // 文件工具栏地址框，F6 轮换焦点用
	monitorEl     ui.Element      // 监控列详情按钮，F6 轮换焦点用
	focusZone     int             // F6 当前区：0 终端 1 命令框 2 底栏 3 文件工具栏 4 监控列 5 工具栏

	// 终端查找条（Ctrl+F）
	findOpen       *ui.Signal[bool]
	findQuery      *ui.Signal[string]
	findStatus     *ui.Signal[string]
	findTabID      string // 查找作用的标签，切标签时迁移
	confirmOpen    *ui.Signal[bool]
	pendingCmd     string
	monData        *ui.Signal[*monView]
	monIfaceSel    *ui.Signal[string]
	monIfaceOpen   *ui.Signal[bool]
	monIfaces      *ui.Signal[[]string]
	monDraws       []*ui.Element    // 占用条与历史图，数据变时 Repaint
	monWake        chan bool        // 唤醒监控立即采集：true 全采（切标签），false 轻采（切网卡）
	procSortCPU    *ui.Signal[bool] // 进程表按 CPU 排（默认按内存），不落盘
	monHoverNet    *ui.Signal[int]  // 网络图悬停采样点下标，-1 为无
	monHoverLat    *ui.Signal[int]  // 延迟图悬停采样点下标，-1 为无
	tabScroll      *ui.ScrollState  // 标签区横向滚动位置
	monScroll      *ui.ScrollState  // 以下各滚动区：判溢出给滚动条让位
	diskScroll     *ui.ScrollState
	sysInfoScroll  *ui.ScrollState
	setScroll      *ui.ScrollState
	treeScroll     *ui.ScrollState
	fileScroll     *ui.ScrollState
	transferScroll *ui.ScrollState
	cmdCatScroll   *ui.ScrollState
	cmdListScroll  *ui.ScrollState
	keyScroll      *ui.ScrollState
	connScroll     *ui.ScrollState
	quickScroll    *ui.ScrollState
	formScroll     *ui.ScrollState
	updScroll      *ui.ScrollState
	tabRevealed    string                                                           // 上次滚入可见区的激活标签，避免每帧拉回
	termVer        *ui.Signal[int]                                                  // 重连换终端后递增，终端视图重建
	reconnectDial  func(store.Connection) (*sshconn.Session, sshconn.Config, error) // 单测注入，空为真拨号

	upd *updateState

	lastClickID string
	lastClickAt time.Time
}

func newApp(cfgPath string, cfg *store.Config, known *knownhosts.Store,
	set settings.Settings, setPath string, setBroken bool) *app {
	a := &app{
		alertsMain: newAlertCenter(), alertsConn: newAlertCenter(),
		alertsKey: newAlertCenter(), alertsSet: newAlertCenter(),
		cfgPath: cfgPath, cfg: cfg, known: known,
		settings: set, settingsPath: setPath, settingsBroken: setBroken,
		setPage: ui.NewSignal(0), setVer: ui.NewSignal(0),
		setTheme: ui.NewSignal(0),
		setFont:  ui.NewSignal(set.TerminalFontSize), setFontFamily: ui.NewSignal(""),
		setCursor: ui.NewSignal(0), setScrollback: ui.NewSignal(5000),
		setCopyOnSelect: ui.NewSignal(false), setRightPaste: ui.NewSignal(false),
		setTimeout: ui.NewSignal(15), setKeepalive: ui.NewSignal(30),
		setAutoRecon: ui.NewSignal(false),
		setInterval:  ui.NewSignal(1), setProcRows: ui.NewSignal(5),
		setHistPoints: ui.NewSignal(60),
		setFollow:     ui.NewSignal(set.FollowCd), setShowHidden: ui.NewSignal(true),
		setDownloadDir: ui.NewSignal(""), setTransferNote: ui.NewSignal(false),
		setConfirmWindow:  ui.NewSignal(set.ConfirmCloseWindow),
		setConfirmSession: ui.NewSignal(set.ConfirmCloseSession),
		setSchemeFollow:   ui.NewSignal(set.SchemeFollowAppearance),
		setAutoSelect:     ui.NewSignal(set.AutoSelectTab),
		setDanger:         ui.NewSignal(set.DangerConfirm),
		setScheme:         ui.NewSignal(set.TerminalScheme),
		setSchemeOpts:     ui.NewSignalFunc[[]string](nil, nil),
		setConcurrency:    ui.NewSignal(set.TransferConcurrency),
		upd:               newUpdateState(),
		termVer:           ui.NewSignal(0),
		connSearch:        ui.NewSignal(""),
		recent:            ui.NewSignalFunc(set.RecentConnections, nil),
		recentOff:         ui.NewSignal(set.RecentCleared),
		connecting:        ui.NewSignalFunc[[]string](nil, nil),
		connShowDeleted:   ui.NewSignal(false),
		connGroupFilter:   ui.NewSignal("all"),
		connGroupOptions:  ui.NewSignalFunc[[]string](nil, nil),
		connCloseAfter:    ui.NewSignal(set.CloseConnAfterConnect()),
		connSelGroup:      ui.NewSignal(""),
		expandedGroups:    map[string]bool{},
		expandedVer:       ui.NewSignal(0),
		folderFormOpen:    ui.NewSignal(false),
		fFolderName:       ui.NewSignal(""),
		folderDelOpen:     ui.NewSignal(false),
		purgeOpen:         ui.NewSignal(false),
		keySel:            ui.NewSignal(""),
		keyVer:            ui.NewSignal(0),
		keyFormOpen:       ui.NewSignal(false),
		fKeyName:          ui.NewSignal(""),
		fKeyFile:          ui.NewSignal(""),
		fKeyPass:          ui.NewSignal(""),
		keyDelOpen:        ui.NewSignal(false),
		closeTabOpen:      ui.NewSignal(false),
		sysInfoOpen:       ui.NewSignal(false),
		sysInfoData:       ui.NewSignal[*monitor.SysInfo](nil),
		cmdSelGroup:       ui.NewSignal(""),
		conns:             ui.NewSignalFunc(cfg.Connections, nil),
		selected:          ui.NewSignal(""),
		tabs:              ui.NewSignalFunc[[]*tab](nil, nil),
		activeTab:         ui.NewSignal(""),
		leftW:             ui.NewSignal(set.Window.LeftW),
		sftpH:             ui.NewSignal(set.Window.BottomH),
		treeW:             ui.NewSignal(set.Window.TreeW),
		bottomTab:         ui.NewSignal(bottomFiles),
		bottomHidden:      ui.NewSignal(set.BottomHidden),
		treeVer:           ui.NewSignal(0),
		transfers:         transfers.New(),
		dropOver:          ui.NewSignal(false),
		transferList:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
		finishedTransfers: ui.NewSignal(0),
		transferUndo:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
		transferJobs:      map[int64]*transferJob{},
		treeLoading:       map[string]bool{},
		formOpen:          ui.NewSignal(false), formPage: ui.NewSignal(0),
		fName: ui.NewSignal(""), fHost: ui.NewSignal(""),
		fGroupSel: ui.NewSignal(""), fGroupNew: ui.NewSignal(""),
		formGroupOptions: ui.NewSignalFunc[[]string](nil, nil),
		fPort:            ui.NewSignal("22"), fUser: ui.NewSignal("root"), fAuth: ui.NewSignal(0),
		fNote: ui.NewSignal(""), fPassword: ui.NewSignal(""), fKeyPath: ui.NewSignal(""),
		fKeySel: ui.NewSignal(""), formKeyOptions: ui.NewSignalFunc[[]string](nil, nil),
		fJumpSel: ui.NewSignal(""), formJumpOptions: ui.NewSignalFunc[[]string](nil, nil),
		fProxyType: ui.NewSignal(""), fProxyHost: ui.NewSignal(""), fProxyPort: ui.NewSignal(""),
		formProxyOptions: ui.NewSignalFunc([]string{"", store.ProxySocks5, store.ProxyHTTP}, nil),
		fProxyUser:       ui.NewSignal(""), fProxyPassword: ui.NewSignal(""),
		fwdVer: ui.NewSignal(0), fwdSel: ui.NewSignal(-1),
		fwdEditOpen: ui.NewSignal(false), fwdEditIdx: -1, fwdEditErr: ui.NewSignal(""),
		eFwdType: ui.NewSignal(store.ForwardLocal), eFwdListenAddr: ui.NewSignal("127.0.0.1"),
		eFwdListenPort: ui.NewSignal(""), eFwdTargetAddr: ui.NewSignal(""),
		eFwdTargetPort: ui.NewSignal(""), eFwdEnabled: ui.NewSignal(true),
		fwdEditEls:    map[string]ui.Element{},
		formErr:       ui.NewSignal(""),
		formEls:       map[string]ui.Element{},
		pwPromptOpen:  ui.NewSignal(false),
		pwPromptText:  ui.NewSignal(""),
		deleteOpen:    ui.NewSignal(false),
		cmdGroupsSig:  ui.NewSignalFunc[[]commands.Group](nil, nil),
		cmdGroupNames: ui.NewSignalFunc[[]string](nil, nil),
		cmdFormOpen:   ui.NewSignal(false),
		fCmdName:      ui.NewSignal(""), fCmdBody: ui.NewSignal(""),
		fCmdGroup: ui.NewSignal(""), fCmdNewGroup: ui.NewSignal(""),
		fCmdConfirm:   ui.NewSignal(false),
		groupFormOpen: ui.NewSignal(false),
		fGroupName:    ui.NewSignal(""),
		cmdDelOpen:    ui.NewSignal(false),
		groupDelOpen:  ui.NewSignal(false),
		cmdInput:      ui.NewSignal(""),
		cmdSuggest:    ui.NewSignalFunc[[]string](nil, nil),
		cmdHistOpen:   ui.NewSignal(false),
		cmdHistSel:    ui.NewSignal(0),
		findOpen:      ui.NewSignal(false),
		findQuery:     ui.NewSignal(""),
		findStatus:    ui.NewSignal(""),
		confirmOpen:   ui.NewSignal(false),
		monData:       ui.NewSignal[*monView](nil),
		monWake:       make(chan bool, 1),
		procSortCPU:   ui.NewSignal(false),
		monHoverNet:   ui.NewSignal(-1),
		monHoverLat:   ui.NewSignal(-1),
		tabScroll:     ui.NewScrollState(),
		monScroll:     ui.NewScrollState(), diskScroll: ui.NewScrollState(),
		sysInfoScroll: ui.NewScrollState(), setScroll: ui.NewScrollState(),
		treeScroll: ui.NewScrollState(), fileScroll: ui.NewScrollState(),
		transferScroll: ui.NewScrollState(), cmdCatScroll: ui.NewScrollState(),
		cmdListScroll: ui.NewScrollState(), keyScroll: ui.NewScrollState(),
		connScroll: ui.NewScrollState(), quickScroll: ui.NewScrollState(),
		formScroll: ui.NewScrollState(), updScroll: ui.NewScrollState(),
		monIfaceSel:      ui.NewSignal(set.MonitorIface),
		monIfaceOpen:     ui.NewSignal(false),
		monIfaces:        ui.NewSignalFunc[[]string](nil, nil),
		filePath:         ui.NewSignal(""),
		fileList:         ui.NewSignalFunc[[]files.Entry](nil, nil),
		fileSel:          ui.NewSignal(""),
		fileMsg:          ui.NewSignal("未连接"),
		fileNotice:       ui.NewSignal(""),
		fileNoticeDetail: ui.NewSignal(""),
		fileReady:        ui.NewSignal(false),
		fileFilter:       ui.NewSignal(""),
		fileSearch:       ui.NewSignal(false),
		fileSort:         ui.NewSignal(0),
		fileOrder:        ui.NewSignal(ui.SortOrder{Column: "name"}),
		fileColLayout:    ui.NewSignalFunc(ui.TableLayout{Widths: set.FileColumnWidths}, ui.TableLayout.Equal),
		fileNav:          ui.NewSignal(0),
		followCd:         ui.NewSignal(set.FollowCd),
		nameOpen:         ui.NewSignal(false),
		nameInput:        ui.NewSignal(""),
		delFileOpen:      ui.NewSignal(false),
		rmOpen:           ui.NewSignal(false),
		chmodOpen:        ui.NewSignal(false),
		chmodCount:       ui.NewSignal(-1),
		chmodConfirm:     ui.NewSignal(false),
	}
	for i := range a.chmodBits {
		a.chmodBits[i] = ui.NewSignal(false)
	}
	if set.BottomHidden {
		// 重启保持收起：记下展开高度，底栏只留页签条高。
		a.bottomHPrev = set.Window.BottomH
		if a.bottomHPrev < 120 {
			_, a.bottomHPrev, _ = a.defaultLayout()
		}
		a.sftpH.Set(bottomBarH)
	}
	// 并行传输队列：上限每次取槽时读设置，改完对排队中的也生效。
	a.transferQueue = transfers.NewQueue(func() int {
		return a.getSettings().TransferConcurrency
	})
	// 弹窗显示前先把所属窗口提到前面：连接管理开着时主窗口的
	// 主机密钥确认不能被它挡住（没勾连接后关窗口时就靠这个）。
	a.alertsMain.onShow = func() { focusWindow(a.win) }
	a.alertsConn.onShow = func() { focusWindow(a.connWin) }
	a.alertsKey.onShow = func() { focusWindow(a.keyWin) }
	a.alertsSet.onShow = func() { focusWindow(a.setWin) }
	a.refreshConns()
	a.cfgStamp = stampOf(cfgPath)
	a.setStamp = stampOf(setPath)
	currentApp.Store(a)
	return a
}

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
		ui.AlertButton{Label: "发送", Destructive: true, OnClick: func() { a.sendToActive(a.pendingCmd) }})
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

// promptPassword 连接时手输密码（没存密码或系统凭据库不可用），
// 后台 goroutine 调用，阻塞等用户输入；取消返回空。
func (a *app) promptPassword(title, body string) string {
	a.pwPromptMu.Lock()
	defer a.pwPromptMu.Unlock()
	result := make(chan string, 1)
	mygo.RunOnMain(func() {
		a.pwPromptTitle, a.pwPromptBody = title, body
		a.pwPromptText.Set("")
		a.pwPromptResult = result
		focusWindow(a.win)
		a.pwPromptOpen.Set(true)
	})
	return <-result
}

// passwordPromptDialog 手输密码弹窗，只在主窗口挂一份。
func (a *app) passwordPromptDialog() {
	finish := func(pw string) {
		ch := a.pwPromptResult
		a.pwPromptResult = nil
		a.pwPromptOpen.Set(false)
		a.pwPromptText.Set("")
		if ch != nil {
			ch <- pw
		}
	}
	// Esc/点外关掉弹窗算取消，别让等密码的 goroutine 挂住。
	ui.Effect(func() {
		if !a.pwPromptOpen.Get() && a.pwPromptResult != nil {
			finish("")
		}
	})
	ui.Dialog(a.pwPromptOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text(a.pwPromptTitle).Style(dlgTitle)
		ui.Text(a.pwPromptBody).Style(bodyText)
		ui.TextInput(a.pwPromptText).Password(true).Placeholder("输入密码，不保存").
			OnSubmit(func() { finish(a.pwPromptText.Peek()) }).Label("密码").
			Style(inputStyle, s.Width(s.Fill)).AutoFocus()
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { finish("") })
			ui.PrimaryButton("连接").Style(dlgBtnPrimary).
				OnClick(func() { finish(a.pwPromptText.Peek()) })
		})
	})
}

// pollShellDir 查终端 shell 的当前目录（不改服务器配置，靠 /proc 找兄弟进程），
// 目录变了才让 SFTP 面板跟随，手动导航不会被立刻拽回去。
func (a *app) pollShellDir(t *tab) {
	// 后台只跑 exec，标签字段一律回主线程读写，免得和界面竞态。
	var sess *sshconn.Session
	var shellPID int
	mygo.RunOnMain(func() { sess, shellPID = t.sess, t.shellPID })
	if sess == nil {
		return
	}
	out, err := sess.Run(shellcwd.Command)
	if err != nil {
		return
	}
	dir, pid, ok := shellcwd.Pick(shellcwd.Parse(out), shellPID)
	if !ok {
		return
	}
	mygo.RunOnMain(func() {
		if t.sess != sess || dir == t.shellDir {
			return // 期间重连换了会话，这次结果作废
		}
		t.shellDir, t.shellPID = dir, pid
		t.termDir = dir
		if dir != t.fileDir {
			a.loadDirMode(t, dir, navFresh)
		}
	})
}

// clickConn 单击选中，400ms 内第二次点击算双击直接连接（已删除的不连）。
func (a *app) clickConn(c store.Connection) {
	now := time.Now()
	double := a.lastClickID == c.ID && now.Sub(a.lastClickAt) < 400*time.Millisecond
	a.lastClickID, a.lastClickAt = c.ID, now
	a.selected.Set(c.ID)
	a.connSelGroup.Set("")
	if double && !c.Deleted {
		a.connect(c)
	}
}

// refreshConns 配置变了同步界面信号：连接列表、文件夹筛选、表单下拉。
func (a *app) refreshConns() {
	a.conns.Set(append([]store.Connection(nil), a.cfg.Connections...))
	groups := a.cfg.GroupNames()
	filterOpts := []string{"all", "none"}
	for _, g := range groups {
		filterOpts = append(filterOpts, "g:"+g)
	}
	a.connGroupOptions.Set(filterOpts)
	if cur := a.connGroupFilter.Peek(); strings.HasPrefix(cur, "g:") {
		found := false
		for _, g := range groups {
			if cur == "g:"+g {
				found = true
			}
		}
		if !found {
			a.connGroupFilter.Set("all")
		}
	}
	formOpts := []string{""}
	formOpts = append(formOpts, groups...)
	formOpts = append(formOpts, formGroupNew)
	a.formGroupOptions.Set(formOpts)
	keyOpts := []string{""}
	for _, k := range a.cfg.Keys {
		keyOpts = append(keyOpts, k.ID)
	}
	a.formKeyOptions.Set(keyOpts)
	a.keyVer.Set(a.keyVer.Peek() + 1)
}

// saveCfg 落盘并刷新界面，失败弹窗返回 false。
func (a *app) saveCfg() bool {
	if err := a.saveCfgErr(); err != nil {
		errorDialogRaw("保存配置失败", errHuman, err.Error())
		return false
	}
	return true
}

// fileStamp 文件修改戳（mtime+大小），多实例冲突检测用。
type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

func stampOf(path string) fileStamp {
	if fi, err := os.Stat(path); err == nil {
		return fileStamp{mod: fi.ModTime(), size: fi.Size(), ok: true}
	}
	return fileStamp{}
}

// changedOnDisk 文件在我们上次读/写之后被别的实例改过。
func (a *app) changedOnDisk(path string, recorded fileStamp) bool {
	if !recorded.ok {
		return false
	}
	cur := stampOf(path)
	return cur.ok && (cur.size != recorded.size || !cur.mod.Equal(recorded.mod))
}

// saveCfgErr 落盘并刷新界面，失败只返回错误，弹窗由调用方决定。
func (a *app) saveCfgErr() error {
	if a.changedOnDisk(a.cfgPath, a.cfgStamp) {
		return fmt.Errorf("配置文件已被其他 LiteShell 实例修改，为防互相覆盖本次没保存。关掉多余的窗口后重启再改。")
	}
	if err := a.cfg.Save(a.cfgPath); err != nil {
		return err
	}
	a.cfgStamp = stampOf(a.cfgPath)
	a.refreshConns()
	return nil
}

// cfgSnapshot 改配置前留一份深拷贝，保存失败时恢复内存状态。
func (a *app) cfgSnapshot() *store.Config { return a.cfg.Clone() }

// restoreCfg 把内存配置恢复成快照并刷新界面。
func (a *app) restoreCfg(snap *store.Config) {
	a.cfg = snap
	a.refreshConns()
}

// saveCfgOrRestore 保存配置，失败恢复快照并弹窗，返回是否成功。
func (a *app) saveCfgOrRestore(snap *store.Config) bool {
	if err := a.saveCfgErr(); err != nil {
		a.restoreCfg(snap)
		errorDialogRaw("保存配置失败", errHuman, err.Error())
		return false
	}
	return true
}

// credTxn 写系统凭据库前记下旧值，配置保存失败时恢复，
// 免得新密码配上旧主机被发出去。连接密码与代理密码共用。
type credTxn struct {
	get     func() (string, error)
	set     func(string) error
	del     func() error
	old     string
	existed bool
}

func newCredTxn(get func() (string, error), set func(string) error, del func() error) credTxn {
	old, err := get()
	return credTxn{get: get, set: set, del: del, old: old, existed: err == nil}
}

// beginCredTxn 记下连接当前保存的密码（没有就是新建）。
func beginCredTxn(id string) credTxn {
	return newCredTxn(
		func() (string, error) { return credstore.Get(id) },
		func(pw string) error { return credstore.Set(id, pw) },
		func() error { return credstore.Delete(id) })
}

// beginProxyCredTxn 记下连接当前保存的代理密码。
func beginProxyCredTxn(id string) credTxn {
	return newCredTxn(
		func() (string, error) { return credstore.GetProxyPassword(id) },
		func(pw string) error { return credstore.SetProxyPassword(id, pw) },
		func() error { return credstore.DeleteProxyPassword(id) })
}

// rollback 恢复旧密码；原本没有就删掉刚写的条目。
func (t credTxn) rollback() {
	if t.existed {
		_ = t.set(t.old)
	} else {
		_ = t.del()
	}
}

func (a *app) selectedConn() *store.Connection {
	id := a.selected.Peek()
	for i := range a.cfg.Connections {
		if a.cfg.Connections[i].ID == id {
			return &a.cfg.Connections[i]
		}
	}
	return nil
}

// bottomVisible 有页签才显示整个底栏；拨号中页签还没建就不显示，
// 免得底栏先展开、终端后到，两段跳。成功建标签那一帧一起出现。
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
func (a *app) sendQuick(c commands.Command) {
	if commands.NeedsConfirm(c.Name) && a.getSettings().DangerConfirm {
		a.pendingCmd = c.Command
		a.confirmOpen.Set(true)
		return
	}
	a.sendToActive(c.Command)
}

// sendToActive 等价在当前终端键入命令加回车。
func (a *app) sendToActive(cmd string) {
	t := a.active()
	if t == nil || t.term == nil {
		return
	}
	t.term.Send([]byte(cmd + "\r"))
}

func (a *app) active() *tab { return a.tabByID(a.activeTab.Get()) }

func (a *app) tabByID(id string) *tab {
	for _, t := range a.tabs.Peek() {
		if t.id == id {
			return t
		}
	}
	return nil
}

// addTab 可能从拨号 goroutine 调用，界面状态一律回主线程改。
func (a *app) addTab(t *tab) {
	mygo.RunOnMain(func() {
		a.tabs.Set(append(a.tabs.Peek(), t))
		// 自动选中关掉时新标签后台连接，留在当前标签；没标签时必须选中。
		if a.getSettings().AutoSelectTab || a.activeTab.Peek() == "" {
			a.setActive(t.id)
		}
	})
}

// markExitedGen 终端的 OnExit 在它自己的 goroutine 里跑，同样回主线程。
// gen 对不上是重连前旧终端的退出，不误报断线。
func (a *app) markExitedGen(t *tab, gen int) {
	mygo.RunOnMain(func() {
		if t.sessionGen != gen || t.reconnectingNow() {
			return
		}
		t.exited.Set(true)
		if a.activeTab.Peek() == t.id {
			a.showFiles()
			a.showMonCache()
		}
		if !t.manualDiscNow() {
			a.maybeReconnect(t)
		}
	})
}

// setActive 切标签并让 SFTP 面板跟随，主线程调用。
// 监控先显示该标签缓存的快照（历史图也在里面），再唤醒立即采集一轮，
// 不等下一个轮询周期；跟随 cd 的目录查询也在同一轮里做。
func (a *app) setActive(id string) {
	a.activeTab.Set(id)
	a.retargetFind(id)
	a.showFiles()
	a.showMonCache()
	a.wakeMonitor()
}

// showMonCache 把当前标签缓存的监控快照立刻上屏；没缓存显示对应占位。
func (a *app) showMonCache() {
	t := a.active()
	switch {
	case t == nil:
		a.monData.Set(&monView{})
		a.monIfaces.Set(nil)
	case t.monCache != nil:
		a.monData.Set(applyIfaceToView(t.monCache, a.getSettings().MonitorIface))
		a.monIfaces.Set(t.monIfaces)
		a.monIfaceSel.Set(a.getSettings().MonitorIface)
	case t.exited.Peek():
		a.monData.Set(&monView{host: t.host, status: "已断开"})
	default:
		a.monData.Set(&monView{host: t.host, status: "采集中…"})
	}
}

// wakeMonitor 通知监控循环立刻采一轮（合并多次唤醒，不阻塞）。
func (a *app) wakeMonitor() { a.wakeMonitorMode(true) }

// wakeMonitorLight 切网卡用：只补速率点，不带 df、不查 shell 目录。
func (a *app) wakeMonitorLight() { a.wakeMonitorMode(false) }

func (a *app) wakeMonitorMode(full bool) {
	if a.monWake == nil {
		return
	}
	select {
	case a.monWake <- full:
	default:
	}
}

// closeTabUI 点 × 关标签，设置里开了关闭确认就先问。
func (a *app) closeTabUI(t *tab) {
	if a.getSettings().ConfirmCloseSession {
		a.closeTabTarget = t
		a.closeTabOpen.Set(true)
		return
	}
	a.closeTab(t)
}

func (a *app) closeTab(t *tab) {
	t.autoGen++
	t.sessionGen++
	t.closeFiles()
	t.term.Close()
	if t.sess != nil {
		t.sess.Close()
	}
	tabs := a.tabs.Peek()
	out := tabs[:0]
	for _, x := range tabs {
		if x != t {
			out = append(out, x)
		}
	}
	a.tabs.Set(out)
	if a.activeTab.Peek() == t.id {
		next := ""
		if len(out) > 0 {
			next = out[len(out)-1].id
		}
		a.setActive(next)
	}
}

// connect 用户发起的连接（双击/右键菜单）：勾了「连接后关闭窗口」
// 就先关连接管理再拨号。等连接成功才关的话，首次连接的主机密钥
// 确认弹窗在主窗口层，会被独立窗口的连接管理挡住。失败或取消
// 信任不自动重开，快速连接页和工具栏都能再开。
// 自动重连不走这里，不会关用户正看着的管理器。
func (a *app) connect(c store.Connection) {
	if !c.Deleted && a.getSettings().CloseConnAfterConnect() {
		a.closeConnWindow()
	}
	a.connectN(c, 0)
}

// doneConnecting 拨号结束（成功或失败）摘掉工具栏的连接中提示，主线程调用。
func (a *app) doneConnecting(name string) {
	names := a.connecting.Peek()
	for i, n := range names {
		if n == name {
			a.connecting.Set(append(append([]string(nil), names[:i]...), names[i+1:]...))
			return
		}
	}
}

func (a *app) connectN(c store.Connection, reconnects int) {
	if c.Deleted {
		return
	}
	if err := a.cfg.ValidateJump(c.ID, c.JumpID); err != nil {
		errorDialog("跳板机不对", err.Error()+"。")
		return
	}
	a.connecting.Set(append(append([]string(nil), a.connecting.Peek()...), c.Name))
	snap := a.cfg.Clone() // 主线程深拷贝，后台查跳板/密钥不碰正在改的配置
	go func() {
		defer recoverPanic("连接")
		defer mygo.RunOnMain(func() { a.doneConnecting(c.Name) })
		dial, err := a.resolveDialFrom(snap, c, true)
		if err != nil {
			var de *dialError
			if errors.As(err, &de) {
				if de.raw != "" {
					errorDialogRaw(de.title, de.body, de.raw)
				} else {
					errorDialog(de.title, de.body)
				}
				return
			}
			errorDialog("连接参数有问题", err.Error()+"，编辑连接改好再连。")
			return
		}
		a.dialAndOpen(dial, c.ID, reconnects, c.Name,
			fmt.Sprintf("%s@%s:%d", c.User, c.Host, c.Port))
	}()
}

// dialError 是带标题的人话连接错误。
type dialError struct{ title, body, raw string }

func (e *dialError) Error() string { return e.title + "：" + e.body }

// resolveDialFrom 按配置快照组装拨号参数：目标凭据现取，带跳板时
// 跳板凭据按其连接现取，不复制不落盘。后台 goroutine 调用。
// allowPrompt 为真时没存密码/凭据库不可用就弹框手输（手动连接）。
func (a *app) resolveDialFrom(snap *store.Config, c store.Connection, allowPrompt bool) (sshconn.Config, error) {
	dial, err := a.resolveOne(snap, c, allowPrompt)
	if err != nil {
		return dial, err
	}
	if c.JumpID != "" {
		jump := snap.Find(c.JumpID)
		if jump == nil {
			return dial, &dialError{title: "跳板机不对", body: "跳板机连接找不到了，编辑连接重新选。"}
		}
		jd, err := a.resolveOne(snap, *jump, allowPrompt)
		if err != nil {
			var de *dialError
			if errors.As(err, &de) {
				return dial, &dialError{
					title: "跳板机「" + jump.Name + "」" + de.title,
					body:  de.body, raw: de.raw,
				}
			}
			return dial, err
		}
		jd.Forwards = nil // 跳板只作通道，不启它自己的转发
		dial.Jump = &jd
	}
	return dial, nil
}

// resolveOne 解析一条连接的凭据成拨号参数，登记密钥查快照。
func (a *app) resolveOne(snap *store.Config, c store.Connection, allowPrompt bool) (sshconn.Config, error) {
	keyPath, keyID := c.KeyPath, ""
	if c.Auth == store.AuthKey && c.KeyID != "" {
		entry := snap.FindKey(c.KeyID)
		if entry == nil {
			return sshconn.Config{}, &dialError{title: "密钥找不到了",
				body: "这个连接用的私钥登记已被删除。去密钥管理重新登记，或编辑连接重新选密钥。"}
		}
		keyPath, keyID = entry.Path, entry.ID
	}
	password, passphrase := "", ""
	if c.Auth == store.AuthPassword {
		pw, err := credstore.Get(c.ID)
		if err != nil {
			if !allowPrompt {
				if errors.Is(err, credstore.ErrNotFound) {
					return sshconn.Config{}, &dialError{title: "还没有保存密码", body: "编辑这个连接，把密码填上保存。"}
				}
				return sshconn.Config{}, &dialError{title: "系统凭据库不可用", body: "密码不会改存到文件里。", raw: err.Error()}
			}
			// 没存密码或凭据库不可用（Linux 无 Secret Service）就手输，不落盘。
			pw = a.promptPassword("输入密码",
				"「"+c.Name+"」没有保存的密码，输入后直接连接，不保存。")
			if pw == "" {
				return sshconn.Config{}, &dialError{title: "已取消连接", body: "没有输入密码。"}
			}
		}
		password = pw
	}
	if keyID != "" {
		pw, err := credstore.GetKeyPassphrase(keyID)
		if err != nil {
			// 口令没存/取不到且私钥确实加密，才弹框手输。
			if _, perr := keyfile.Parse(keyPath, ""); errors.Is(perr, keyfile.ErrPassphraseNeeded) {
				if !allowPrompt {
					return sshconn.Config{}, &dialError{title: "还没有保存私钥口令",
						body: "去密钥管理重新登记并填口令，或手动连接时输入。"}
				}
				pw = a.promptPassword("输入私钥口令",
					"「"+c.Name+"」的私钥有口令，输入后直接连接，不保存。")
				if pw == "" {
					return sshconn.Config{}, &dialError{title: "已取消连接", body: "没有输入私钥口令。"}
				}
			}
			// 私钥没加密或读不了：口令用不上，拨号时自然会报私钥的问题。
		}
		passphrase = pw
	}
	proxyPassword := ""
	if c.ProxyType != "" && c.ProxyUser != "" {
		proxyPassword, _ = credstore.GetProxyPassword(c.ID)
	}
	return c.DialConfig(password, keyPath, passphrase, proxyPassword)
}

// dialAndOpen 拨号并开标签，连接列表和环境变量直连共用。
func (a *app) dialAndOpen(dial sshconn.Config, connID string, reconnects int, title, detail string) {
	defer recoverPanic("连接")
	sess, err := a.dialSession(dial)
	if err != nil {
		if errors.Is(err, knownhosts.ErrRejected) || errors.Is(err, knownhosts.ErrMismatch) {
			return // verifyHostKey 已经弹窗说明
		}
		title, human := connectError(err, detail)
		errorDialogRaw(title, human, err.Error())
		return
	}
	t := &tab{id: a.nextTabID(), connID: connID, title: title, detail: detail, host: dial.Host,
		sess: sess, exited: ui.NewSignal(false), reconnects: reconnects,
		forwards: sess.ForwardStatus(), sessionGen: 1,
		reconnecting: ui.NewSignal(false), autoAttempt: ui.NewSignal(0),
		reconnectErr: ui.NewSignal("")}
	// 终端创建和开标签都在主线程做，拨号 goroutine 只负责网络。
	var termErr error
	mygo.RunOnMain(func() {
		var term *terminal.Terminal
		opts := a.termOptions()
		opts.ShellIntegration = true
		opts.Conn = newTermConn(sess)
		opts.NoExitMessage = true // 断开文案由 termConn 中文注入
		opts.OnExit = func(int) { a.markExitedGen(t, 1) }
		opts.OnDirChange = func(dir string) {
			if t.sessionGen == 1 {
				a.onTermDir(t, dir)
			}
		}
		a.wireTermKeys(t, &opts)
		term, termErr = terminal.New(opts)
		if termErr == nil {
			t.term = term
			a.addTab(t)
			if connID != "" { // 连接成功登记到快速连接（环境变量直连不记）
				a.updateSettings(func(s *settings.Settings) { s.TouchRecent(connID) })
				a.syncRecent()
			}
		}
	})
	if termErr != nil {
		sess.Close()
		errorDialogRaw("终端起不来", errHuman, termErr.Error())
		return
	}
	// 转发启动失败不拖垮连接，弹窗提醒一次，状态在监控列常驻可见。
	for _, st := range sess.ForwardStatus() {
		if !st.Active && !st.Rule.Disabled {
			errorDialogRaw("端口转发没起来", st.Rule.Describe()+" 没启动，SSH 连接不受影响。", st.Err)
		}
	}
}

// connectError 连接失败分原因给标题和人话，原始错误另成块。
func connectError(err error, detail string) (string, string) {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "代理认证失败"):
		return "代理认证失败", "代理用户名或密码不对，编辑连接检查代理设置。"
	case strings.Contains(msg, "代理"):
		return "代理连不上", "检查代理地址、端口和代理是否在运行，或编辑连接改代理设置。"
	case strings.Contains(msg, "unable to authenticate") || strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "no supported methods"):
		return "认证失败", "密码或密钥不对，编辑连接检查后重试。"
	case strings.Contains(msg, "connection refused"):
		return "连不上 " + detail, "对方拒绝连接，检查主机、端口和 SSH 服务是否在运行。"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "连不上 " + detail, "连接超时，检查网络、主机地址，或调大设置里的连接超时。"
	case strings.Contains(msg, "no such host"):
		return "连不上 " + detail, "主机名解析不了，检查主机地址和 DNS。"
	case strings.Contains(msg, "network is unreachable") || strings.Contains(msg, "no route to host"):
		return "连不上 " + detail, "网络不通，检查本机网络和主机地址。"
	default:
		return "连不上 " + detail, errHuman
	}
}

// recoverPanic 兜住后台 goroutine 的 panic，写日志并弹窗，不静默闪退。
func recoverPanicValue(where string, r any) {
	log.Printf("%s panic: %v\n%s", where, r, debug.Stack())
	errorDialogRaw(where+"出错", "详情在配置目录的 crash.log 里。", fmt.Sprint(r))
}

func recoverPanic(where string) {
	if r := recover(); r != nil {
		recoverPanicValue(where, r)
	}
}

// verifyHostKey 首次连接弹窗确认指纹，变了警告并拒绝。
func (a *app) verifyHostKey(hostport, fingerprint string) error {
	err := a.known.Verify(hostport, fingerprint, func(hostport, fingerprint string) bool {
		return a.alertsMain.ask(&alertReq{
			kind: alertHostKey, title: "首次连接", fp: fingerprint,
			body:    hostport,
			detail:  "和服务器上核对一致再信任，确认后保存，以后变了会拒绝连接。",
			buttons: []alertButton{{label: "取消"}, {label: "信任并连接", primary: true}},
		}) == 1
	})
	if errors.Is(err, knownhosts.ErrMismatch) {
		oldFP, _ := a.known.Saved(hostport)
		a.alertsMain.enqueue(&alertReq{
			kind: alertMismatch, title: "主机密钥变了",
			fp: fingerprint, oldFP: oldFP, body: hostport + " 的指纹和保存的对不上，已拒绝连接。",
			detail:  "如果服务器确实重装过，删掉配置目录里的 known_hosts.json 里对应条目再连。",
			buttons: []alertButton{{label: "知道了", primary: true}},
		})
	}
	return err
}

func (a *app) nextTabID() string {
	return "tab-" + strconv.FormatInt(a.tabSeq.Add(1), 10)
}

// formGroupNew 是表单文件夹下拉里「新建文件夹」的哨兵值。
const formGroupNew = "\x00new"

var fwdTypeOptions = func() *ui.Signal[[]string] {
	s := ui.NewSignalFunc[[]string](nil, nil)
	s.Set([]string{store.ForwardLocal, store.ForwardRemote, store.ForwardDynamic})
	return s
}()

func fwdTypeLabel(v string) string {
	switch v {
	case store.ForwardRemote:
		return "远程"
	case store.ForwardDynamic:
		return "动态"
	}
	return "本地"
}

// parseFwdEdit 解析隧道弹窗输入，返回规则、出错字段名和错误。
func parseFwdEdit(typ, listenAddr, listenPort, targetAddr, targetPort string, enabled bool) (store.ForwardRule, string, error) {
	r := store.ForwardRule{Type: typ, ListenAddr: strings.TrimSpace(listenAddr),
		TargetAddr: strings.TrimSpace(targetAddr), Disabled: !enabled}
	if r.ListenAddr == "" {
		r.ListenAddr = "127.0.0.1"
	}
	lp, err := strconv.Atoi(strings.TrimSpace(listenPort))
	if err != nil {
		return r, "监听端口", errors.New("监听端口要填数字。")
	}
	r.ListenPort = lp
	if typ != store.ForwardDynamic {
		tp, err := strconv.Atoi(strings.TrimSpace(targetPort))
		if err != nil {
			return r, "目标端口", errors.New("目标端口要填数字。")
		}
		r.TargetPort = tp
	}
	if err := r.Validate(); err != nil {
		field := "监听端口"
		switch {
		case strings.Contains(err.Error(), "目标地址"):
			field = "目标地址"
		case strings.Contains(err.Error(), "目标端口"):
			field = "目标端口"
		case strings.Contains(err.Error(), "类型"):
			field = "类型"
		}
		return r, field, errors.New(err.Error() + "。")
	}
	return r, "", nil
}

// fwdListenText 表格监听列：地址:端口，空地址按 127.0.0.1。
func fwdListenText(r store.ForwardRule) string {
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	return addr + ":" + strconv.Itoa(r.ListenPort)
}

// fwdTargetText 表格转发到列，动态是 SOCKS 代理。
func fwdTargetText(r store.ForwardRule) string {
	if r.Type == store.ForwardDynamic {
		return "SOCKS 代理"
	}
	return r.TargetAddr + ":" + strconv.Itoa(r.TargetPort)
}

// formJumpLabel 跳板下拉显示名。
func (a *app) formJumpLabel(v string) string {
	if v == "" {
		return "不用跳板（直连）"
	}
	if c := a.cfg.Find(v); c != nil {
		return c.Name
	}
	return "（已删除的连接）"
}

// openForm 打开新建（c 为 nil，可预选文件夹）或编辑连接的表单。
func (a *app) openForm(c *store.Connection, presetGroup string) {
	a.editingID = ""
	a.formNeedsPassword = false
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
		if c.ProxyType == "" {
			// 切到不使用代理就清掉旧代理密码条目，失败只提醒不挡保存。
			if err := credstore.DeleteProxyPassword(c.ID); err != nil {
				a.connErrorRaw("旧代理密码没删掉", errHuman, err.Error())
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
		panel.Style(dlgPanel, s.Width(700), s.MaxWidth(s.Percent(94)),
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
				a.formEls[key] = ui.TextInput(sig).Placeholder(ph).Label(key).
					Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
			})
		}
		pair := func(build func()) {
			ui.Row().Style(s.Gap(space4), s.Align(s.Start)).Children(build)
		}

		pageConn := func() {
			ui.Column().Style(s.Gap(space5)).Children(func() {
				section("常规", func() {
					pair(func() {
						colInput("名称", "名称", a.fName, "可选，比如 HK")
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
						a.formEls["备注"] = ui.TextArea(a.fNote).Placeholder("可空，比如示例备注").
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
						ph := "登录密码"
						if a.formNeedsPassword {
							ph = "副本不带密码，填一下保存；留空则每次连接手输"
						} else if a.editingID != "" {
							ph = "留空不改已保存的密码"
						}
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
						ui.Text("保存在系统凭据库，不写入配置文件。").Style(smallText)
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
								colInput("地址", "代理地址", a.fProxyHost, "比如 127.0.0.1")
								// 端口定宽靠右，和连接页端口同规格。
								fieldCol("端口", s.Of(s.Width(160), s.NoShrink(true)), func() {
									a.formEls["代理端口"] = ui.TextInput(a.fProxyPort).Placeholder("比如 7890").Label("代理端口").
										Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
								})
							})
							ph := "代理密码"
							if a.formNeedsPassword {
								ph = "副本不带代理密码，需要就填一下"
							} else if a.editingID != "" {
								ph = "留空不改已保存的代理密码"
							}
							pair(func() {
								colInput("用户名", "代理用户", a.fProxyUser, "可空，无认证就不用填")
								// 密码定宽靠右，和连接页密码列同规格。
								fieldCol("密码", s.Of(s.Width(160), s.NoShrink(true)), func() {
									a.formEls["代理密码"] = ui.TextInput(a.fProxyPassword).Password(true).Placeholder(ph).Label("代理密码").
										Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
								})
							})
							ui.Text("保存在系统凭据库，不写入配置文件。").Style(smallText)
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
								ui.Text("还没有隧道。添加一个来转发端口。").Style(smallText)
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
					ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.formOpen.Set(false) })
					ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveForm)
				})
			})
		})
	})
	a.fwdEditDialog()
}

// clickFwdRow 单击选中隧道行，400ms 内第二次点击打开编辑。
func (a *app) clickFwdRow(i int) {
	now := time.Now()
	id := "fwd:" + strconv.Itoa(i)
	double := a.lastClickID == id && now.Sub(a.lastClickAt) < 400*time.Millisecond
	a.lastClickID, a.lastClickAt = id, now
	a.fwdSel.Set(i)
	if double {
		a.openFwdEdit(i)
	}
}

// fwdCheck 表格启用勾选框，点按切换规则启用状态。
func (a *app) fwdCheck(i int, r store.ForwardRule) {
	enabled := !r.Disabled
	ui.Row().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(radiusSmall), s.BorderWidth(1), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if enabled {
				return s.Of(s.Background(cAccentBtn), s.BorderColor(cAccentBtn))
			}
			return s.Of(s.Background(cPanel), s.BorderColor(cBorderStrong))
		})).Focusable().Role(ui.RoleCheckBox).Label("启用").Checked(enabled).
		OnClick(func() {
			if i < len(a.fwdRules) {
				a.fwdRules[i].Disabled = enabled
				a.fwdSel.Set(i)
				a.fwdVer.Set(a.fwdVer.Peek() + 1)
			}
		}).Children(func() {
		if enabled {
			ui.Icon(iconSized(iconCheck, 12)).Style(s.FontSize(12), s.TextColor(cWhite))
		}
	})
}

// openFwdEdit 打开添加（idx=-1）或编辑隧道弹窗。
func (a *app) openFwdEdit(idx int) {
	a.fwdEditIdx = idx
	a.fwdEditErr.Set("")
	r := store.ForwardRule{Type: store.ForwardLocal, ListenAddr: "127.0.0.1"}
	if idx >= 0 && idx < len(a.fwdRules) {
		r = a.fwdRules[idx]
	}
	port := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	a.eFwdType.Set(r.Type)
	a.eFwdListenAddr.Set(addr)
	a.eFwdListenPort.Set(port(r.ListenPort))
	a.eFwdTargetAddr.Set(r.TargetAddr)
	a.eFwdTargetPort.Set(port(r.TargetPort))
	a.eFwdEnabled.Set(!r.Disabled)
	a.fwdEditOpen.Set(true)
}

// saveFwdEdit 校验弹窗输入，过了写回表格并关闭。
func (a *app) saveFwdEdit() {
	r, field, err := parseFwdEdit(a.eFwdType.Peek(), a.eFwdListenAddr.Peek(),
		a.eFwdListenPort.Peek(), a.eFwdTargetAddr.Peek(), a.eFwdTargetPort.Peek(),
		a.eFwdEnabled.Peek())
	if err != nil {
		a.fwdEditErr.Set(err.Error())
		a.fwdEditEls[field].Focus()
		return
	}
	if a.fwdEditIdx >= 0 && a.fwdEditIdx < len(a.fwdRules) {
		a.fwdRules[a.fwdEditIdx] = r
		a.fwdSel.Set(a.fwdEditIdx)
	} else {
		a.fwdRules = append(a.fwdRules, r)
		a.fwdSel.Set(len(a.fwdRules) - 1)
	}
	a.fwdVer.Set(a.fwdVer.Peek() + 1)
	a.fwdEditOpen.Set(false)
}

// fwdEditDialog 添加/编辑隧道弹窗，挂在连接表单同窗口。
func (a *app) fwdEditDialog() {
	// 标签上方左对齐小字，和连接表单同规格。
	fieldCol := func(label string, col s.Attr, build func()) {
		ui.Column().Style(s.Gap(space2), s.MinWidth(0), col).Children(func() {
			ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
			build()
		})
	}
	pair := func(build func()) {
		ui.Row().Style(s.Gap(space4), s.Align(s.Start)).Children(build)
	}
	ui.Dialog(a.fwdEditOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgL), s.MaxWidth(s.Percent(94)))
		title := "添加隧道"
		if a.fwdEditIdx >= 0 {
			title = "编辑隧道"
		}
		a.dlgHeader(title, "", func() { a.fwdEditOpen.Set(false) })
		pair(func() {
			fieldCol("类型", s.Grow(1), func() {
				a.fwdEditEls["类型"] = ui.SelectNamed(a.eFwdType, fwdTypeOptions, fwdTypeLabel).
					Label("转发类型").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
			})
			// 占位与端口列同宽 180，类型下拉右边缘和监听地址对齐。
			ui.Box().Style(s.Width(180), s.NoShrink(true))
		})
		pair(func() {
			fieldCol("监听地址", s.Grow(1), func() {
				a.fwdEditEls["监听地址"] = ui.TextInput(a.eFwdListenAddr).Placeholder("127.0.0.1").
					Label("监听地址").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
			})
			// 端口定宽靠右，和连接表单端口同规格。
			fieldCol("监听端口", s.Of(s.Width(180), s.NoShrink(true)), func() {
				a.fwdEditEls["监听端口"] = ui.TextInput(a.eFwdListenPort).Placeholder("比如 8080").
					Label("监听端口").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
			})
		})
		ui.Show(func() bool { return a.eFwdType.Get() != store.ForwardDynamic }, func() {
			pair(func() {
				fieldCol("目标主机", s.Grow(1), func() {
					a.fwdEditEls["目标地址"] = ui.TextInput(a.eFwdTargetAddr).Placeholder("目标主机").
						Label("目标地址").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
				})
				fieldCol("目标端口", s.Of(s.Width(180), s.NoShrink(true)), func() {
					a.fwdEditEls["目标端口"] = ui.TextInput(a.eFwdTargetPort).Placeholder("比如 80").
						Label("目标端口").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
				})
			})
		}, func() {
			ui.Text("动态隧道在本机开 SOCKS 代理，不用填目标。").Style(smallText)
		})
		ui.Checkbox(a.eFwdEnabled, "连接时启动这条隧道").
			Style(s.FontSize(textBody), s.TextColor(cText))
		ui.Show(func() bool { return a.fwdEditErr.Get() != "" }, func() {
			ui.Text(func() string { return a.fwdEditErr.Get() }).
				Style(s.FontSize(textBody), s.TextColor(cRed))
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.fwdEditOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveFwdEdit)
		})
	})
}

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

// connError 连接表单一带的错误：连接管理开着就在它窗口里弹，
// 不弹到被它挡住的主窗口；没开（快速连接入口）走主窗口。
func (a *app) connError(title, body string) {
	if a.connWin != nil && !a.connWin.IsDestroyed() {
		a.alertsConn.error(title, body)
		return
	}
	errorDialog(title, body)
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
	} else if strings.Contains(msg, "转发") {
		page = 2
	}
	a.formFocusPage(page, func() ui.Element { return a.formEls[field] })
}

// formFocusPage 切到表单页并聚焦字段；换页后字段要下一帧才建好，延一帧聚焦。
func (a *app) formFocusPage(page int, getEl func() ui.Element) {
	if a.formPage.Peek() == page {
		getEl().Focus()
		return
	}
	a.formPage.Set(page)
	ui.AfterFrame(func() { getEl().Focus() })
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
	// 非回环监听警告（审核 10）：局域网可达，动态 SOCKS 无认证更危险。
	// 第一次点保存只警告，再点一次才真保存。
	var warnSig string
	for _, r := range a.fwdRules {
		if !r.Disabled && !sshconn.IsLoopbackListen(r.ListenAddr) {
			warnSig += r.Type + r.ListenAddr + ";"
		}
	}
	if warnSig != "" && a.fwdWarnAck != warnSig {
		a.fwdWarnAck = warnSig
		a.formErr.Set("有转发监听在非本机地址上，局域网里其他设备能连进来（动态 SOCKS 无认证，能经服务器访问其内网）。确认要这样保存，再点一次保存。")
		a.formPage.Set(2)
		return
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
	if c.Auth == store.AuthPassword && password != "" {
		txn = beginCredTxn(c.ID)
		if err := credstore.Set(c.ID, password); err != nil {
			// 凭据库不可用：清掉旧条目防新主机配旧密码，连接照存。
			_ = credstore.Delete(c.ID)
			credDegraded, credErr = true, err
		} else {
			credWritten = true
		}
	}
	proxyPassword := a.fProxyPassword.Peek()
	var proxyTxn credTxn
	proxyWritten := false
	if c.ProxyType != "" && proxyPassword != "" {
		proxyTxn = beginProxyCredTxn(c.ID)
		if err := credstore.SetProxyPassword(c.ID, proxyPassword); err != nil {
			_ = credstore.DeleteProxyPassword(c.ID)
			credDegraded, credErr = true, err
		} else {
			proxyWritten = true
		}
	}
	if group != "" {
		_ = a.cfg.AddGroup(group) // 已存在就当登记过
	}
	a.cfg.Upsert(c)
	if err := a.saveCfgErr(); err != nil {
		a.restoreCfg(snap)
		if credWritten {
			txn.rollback()
		}
		if proxyWritten {
			proxyTxn.rollback()
		}
		errorDialogRaw("保存配置失败", errHuman, err.Error())
		return
	}
	if c.Auth == store.AuthKey {
		// 切到密钥登录就清掉旧密码条目，失败只提醒不挡保存。
		if err := credstore.Delete(c.ID); err != nil {
			a.connErrorRaw("旧密码没删掉", errHuman, err.Error())
		}
	}
	a.selected.Set(c.ID)
	a.connSelGroup.Set("")
	a.formNeedsPassword = false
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
func (a *app) doSoftDelete() {
	id := a.deleteID
	a.deleteID = ""
	snap := a.cfgSnapshot()
	if id == "" || !a.cfg.SoftDelete(id) {
		return
	}
	a.saveCfgOrRestore(snap)
}

// doPurge 彻底删除：连接、凭据库密码、最近记录一起清，并关掉它的标签。
func (a *app) doPurge() {
	id := a.purgeID
	a.purgeID = ""
	if id == "" {
		return
	}
	snap := a.cfgSnapshot()
	a.cfg.Delete(id)
	if !a.saveCfgOrRestore(snap) {
		return
	}
	if err := credstore.Delete(id); err != nil {
		a.connErrorRaw("凭据库条目没删掉", errHuman, err.Error())
	}
	if err := credstore.DeleteProxyPassword(id); err != nil {
		a.connErrorRaw("代理密码条目没删掉", errHuman, err.Error())
	}
	for _, t := range a.tabs.Peek() {
		if t.connID == id {
			a.closeTab(t)
		}
	}
	a.updateSettings(func(s *settings.Settings) { s.RemoveRecent(id) })
	a.syncRecent()
	if a.selected.Peek() == id {
		a.selected.Set("")
	}
}

// restoreConn 恢复软删除的连接。
func (a *app) restoreConn(c store.Connection) {
	snap := a.cfgSnapshot()
	if a.cfg.Restore(c.ID) {
		a.saveCfgOrRestore(snap)
	}
}

// duplicateConn 复制一份连接：不带连接密码与代理密码（凭据库条目
// 按 ID 存，新 ID 天然不共享，代理设置照抄、密码自己填）；
// 密钥引用照抄；密码登录的副本打开编辑表单补填密码。
func (a *app) duplicateConn(c store.Connection) {
	id, err := store.NewID()
	if err != nil {
		a.connErrorRaw("生成 ID 失败", errHuman, err.Error())
		return
	}
	dup := c
	dup.Forwards = append([]store.ForwardRule(nil), c.Forwards...)
	dup.ID = id
	dup.Name = a.cfg.CopyName(c.Name)
	dup.Deleted = false
	snap := a.cfgSnapshot()
	a.cfg.Upsert(dup)
	if !a.saveCfgOrRestore(snap) {
		return
	}
	a.selected.Set(id)
	a.connSelGroup.Set("")
	if dup.Auth == store.AuthPassword {
		a.openConnWindow()
		a.openForm(&dup, "")
		a.formNeedsPassword = true
	}
}

// moveConn 把连接移到文件夹（空为未分组）。
func (a *app) moveConn(c store.Connection, group string) {
	if conn := a.cfg.Find(c.ID); conn != nil && conn.Group != group {
		snap := a.cfgSnapshot()
		conn.Group = group
		if group != "" {
			_ = a.cfg.AddGroup(group)
		}
		a.saveCfgOrRestore(snap)
	}
}

func main() {
	// 界面全中文：先声明应用本身是中文写的，再选中文。
	// 只 SetLocale 不够：没声明语言时框架默认应用只有英文，
	// 选的中文匹配不上会被回退成英文（终端右键菜单就是这么变英文的）。
	mygo.App.SetLanguages("zh-Hans")
	mygo.App.SetLocale("zh-Hans")
	// 崩溃和 panic 都写到配置目录的 crash.log，GUI 程序没有控制台可看。
	if dir, err := store.Dir(); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, "crash.log"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			log.SetOutput(f)
			_ = debug.SetCrashOutput(f, debug.CrashOptions{})
		}
	}
	mygo.App.WhenReady(func() {
		cfgPath, err := store.DefaultPath()
		if err != nil {
			errorDialogRaw("找不到配置目录", errHuman, err.Error())
			mygo.App.Quit()
			return
		}
		cfg, err := store.Load(cfgPath)
		if err != nil {
			errorDialogRaw("读配置失败", "先修好或删掉 "+cfgPath+" 再打开。", err.Error())
			mygo.App.Quit()
			return
		}
		dir, _ := store.Dir()
		known := knownhosts.New(filepath.Join(dir, "known_hosts.json"))
		if err := known.Load(); err != nil {
			errorDialogRaw("读 known_hosts 失败", errHuman, err.Error())
			mygo.App.Quit()
			return
		}
		setPath := filepath.Join(dir, "settings.json")
		set, setErr := settings.Load(setPath)
		a := newApp(cfgPath, cfg, known, set, setPath, setErr != nil)
		if setErr != nil {
			errorDialogRaw("读设置失败", "先用默认设置，settings.json 不会被覆盖，修好或删掉它再改设置。", setErr.Error())
		}
		a.cmdPath = filepath.Join(dir, "commands.json")
		groups, err := commands.LoadOrCreate(a.cmdPath)
		if err != nil {
			errorDialogRaw("读快捷命令失败", "先用空模板，修好 commands.json 再重启；界面里改命令不会覆盖它。", err.Error())
			groups = commands.Default()
			a.cmdBroken = true
		}
		a.cmdGroupsSig.Set(groups)
		a.refreshGroupNames()
		hist, err := cmdhist.Load(filepath.Join(dir, "history.json"))
		if err != nil {
			errorDialogRaw("读命令历史失败", "历史先用空的，history.json 不会被覆盖，修好或删掉它再用。", err.Error())
		}
		a.cmdHist = hist
		// 系统外观变了（跟随系统时）配色跟着换，手动浅/深不受影响；
		// setVer 一律加一，靠它重画的样式跟上外观变化。
		mygo.Theme.OnUpdated(func() {
			cur := a.getSettings()
			if cur.SchemeFollowAppearance {
				a.applyScheme(cur)
			}
			a.setVer.Set(a.setVer.Peek() + 1)
		})
		a.applySettings(set)
		go a.monitorLoop()
		opts := windowOptions(set.Window)
		opts.Content = ui.View(a.view)
		a.win = mygo.NewWindow(opts)
		setWindowIcon(a.win)
		a.lastNormal = mygo.Rectangle{X: set.Window.X, Y: set.Window.Y,
			Width: set.Window.Width, Height: set.Window.Height}
		if set.Window.Maximized {
			a.win.Maximize()
		}
		a.trackWindow()
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.getSettings().ConfirmCloseWindow && len(a.tabs.Peek()) > 0 && !a.forceClose {
				e.PreventDefault()
				go func() {
					defer recoverPanic("退出")
					if a.alertsMain.ask(&alertReq{kind: alertConfirm, title: "退出 LiteShell？",
						body:    "还有打开的标签，退出会全部断开。",
						buttons: []alertButton{{label: "取消"}, {label: "退出", danger: true}}}) == 1 {
						mygo.RunOnMain(func() {
							a.saveWindowState()
							a.forceClose = true
							a.win.Destroy()
						})
					}
				}()
				return
			}
			a.saveWindowState()
		})
		a.win.OnClosed(func() {
			for _, t := range a.tabs.Peek() {
				t.closeFiles()
				t.term.Close()
				if t.sess != nil {
					t.sess.Close()
				}
			}
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
