// Package app 是 LiteShell 的界面与交互层：四分屏布局、连接管理、多标签终端、监控、命令框、快捷命令与 SFTP。
package app

import (
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans" // 框架自带文案（终端/编辑器右键菜单等）显示中文
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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
	snap      atomic.Pointer[sessSnap] // 会话状态唯一来源，后台只 Load 快照
	exited    *ui.Signal[bool]
	chip      ui.Element // 工具栏标签元素，激活时滚入可见区

	// SFTP 状态，每标签一份，懒创建。files 指针只在 filesMu 内
	// 创建/关闭/读取；后台操作先经 filesClient 捕获指针再用，
	// 捕获后被关闭只会让操作报错，不会空指针。
	filesMu        sync.Mutex
	files          *files.Client
	filesGen       int64                  // 已安装客户端所属会话代数
	filesBuild     *filesBuildCall        // 进行中的构建任务，同代数只一个
	filesUse       map[*files.Client]int  // 在途使用计数，毒化客户端等用完再关
	filesPoisoned  map[*files.Client]bool // 列目录超时毒化、已摘下等在途用完关闭的客户端
	fileDir        string
	fileHome       string
	fileEntries    []files.Entry
	fileSel        string
	fileErr        string // 目录打开失败的人话提示，空为无
	fileErrDetail  string // 原始错误，只进提示条 tooltip
	fileLoading    bool
	fileLoadingSeq int64 // 当前加载态属于哪次列目录，作废时只清自己的
	fileHist       files.History
	fileSeq        atomic.Int64
	tree           *dirtree.Tree           // 左侧目录树，懒创建
	termDir        string                  // 终端 OSC 7 报告的当前目录
	shellDir       string                  // /proc 查到的终端 shell 当前目录
	shellPID       int                     // 认准的终端 shell 进程号
	reconnects     int                     // 自动重连已试次数
	forwards       []sshconn.ForwardStatus // 转发启动状态，监控列显示
	reconnecting   *ui.Signal[bool]        // 正在重连（切换按钮禁用）
	autoAttempt    *ui.Signal[int]         // 自动重连第几次，0 为无
	reconnectErr   *ui.Signal[string]      // 上次重连失败原因，弹窗与标签提示用
	manualDisc     *ui.Signal[bool]        // 主动断开，不触发自动重连
	autoGen        int                     // 自动重连计时作废计数
}

// sessSnap 不可变会话快照：sess 与代数整体原子替换，
// 安装检查、传输身份、后台任务共用同一代数来源。
type sessSnap struct {
	sess   *sshconn.Session
	gen    int64
	closed bool // 标签已关闭
}

// snapshot 取当前会话快照，任意 goroutine 可调用。
func (t *tab) snapshot() sessSnap {
	if t == nil {
		return sessSnap{closed: true}
	}
	if p := t.snap.Load(); p != nil {
		return *p
	}
	return sessSnap{}
}

// storeSnap 整体替换会话快照，主线程调用。
func (t *tab) storeSnap(s sessSnap) { t.snap.Store(&s) }

// invalidateSnap 作废当前会话：代数递增、sess 清空，主线程调用。
// 返回作废前的快照，调用方负责关闭其中的旧会话。
func (t *tab) invalidateSnap(closed bool) sessSnap {
	old := t.snapshot()
	t.storeSnap(sessSnap{gen: old.gen + 1, closed: closed})
	return old
}

// runOnMain 主线程执行入口，单测可换成同步执行。
var runOnMain = mygo.RunOnMain

// onMainIfCurrent 后台结果回写统一入口：存活检查、代数比对与
// UI 更新在同一个 RunOnMain 闭包内完成，中间无调度窗口。
func (a *app) onMainIfCurrent(t *tab, snap sessSnap, fn func()) {
	runOnMain(func() {
		if !a.currentForWriteback(t, snap) {
			return // 已关标签或已换会话，旧结果不回写
		}
		fn()
	})
}

// currentForWriteback 回写守卫：标签存活且代数仍是捕获的那一代。
// 只在 RunOnMain 闭包内调用，与随后的 UI 更新同临界区。
func (a *app) currentForWriteback(t *tab, snap sessSnap) bool {
	return !snap.closed && a.tabAlive(t) && t.snapshot().gen == snap.gen
}

// app 字段按功能域分组（嵌入结构体，访问仍是 a.字段）：
// core 留主窗口/配置/标签，其余各域一份。
//
// 状态单一主人规矩：每份状态只有一个主人（cfg/settings/tab/transfers），
// Signal 只做重画触发或控件绑定，不存第二份数据；新状态先定主人再加信号，
// 镜像合并不了的（文件面板显示当前标签那份、设置控件绑定）只许单向同步。

// settingsState 设置与窗口状态。
type settingsState struct {
	// 设置与窗口状态
	setMu             sync.Mutex
	settings          settings.Settings
	settingsPath      string
	setStamp          fileStamp
	settingsBroken    bool
	setDirty          bool
	setSaveTimer      *time.Timer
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
	licenseText       string // 入口嵌入的 LICENSE + THIRD_PARTY_LICENSES.md 全文
	licenseOpen       *ui.Signal[bool]
	licenseEditor     *editor.State
	lastNormal        mygo.Rectangle
	forceClose        bool
}

// connMgrState 连接管理/密钥管理窗口状态。
type connMgrState struct {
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
}

// bottomState 底部面板与传输记录状态。
type bottomState struct {
	// 底部面板三页签与传输记录
	bottomTab         *ui.Signal[int]
	bottomHidden      *ui.Signal[bool] // 底栏收起，只留页签条
	bottomHPrev       float32          // 收起前的底栏高度，展开时恢复
	treeVer           *ui.Signal[int]
	treeSel           string             // 目录树右键选中的目录，空为跟随当前目录高亮
	treeCursor        *ui.Signal[string] // 目录树键盘游标路径，空为还没用键盘
	treeList          *ui.ListElement[dirtree.Row, string]
	transfers         *transfers.Registry
	transferQueue     *transfers.Queue
	dropOver          *ui.Signal[bool] // 文件拖到文件面板上方时高亮
	transferList      *ui.Signal[[]transfers.Record]
	transferBadge     *ui.Signal[int] // 页签角标计数，与列表刷新分离
	transferRefresh   *transferRefresher
	transferRefreshMu sync.Mutex
	finishedTransfers *ui.Signal[int]
	transferUndo      *ui.Signal[[]transfers.Record] // 刚清空的已完成传输，可撤销
	transferJobsMu    sync.Mutex
	transferJobs      map[int64]*transferJob // 取消/重试入口，按记录 id
	transferUndoJobs  map[int64]*transferJob // 清空撤销期间暂存的重试入口
	transferGate      *targetGate            // 同一本地目标下载串行门
	treeLoading       map[string]bool        // 目录树在飞的层，主线程访问
	oneOffMu          sync.Mutex
	oneOffSeq         int64
	oneOffJobs        map[int64]*oneOffJob // 粘贴/快速删除等一次性远程命令，断开时取消
}

// formState 连接表单与手输密码状态。
type formState struct {
	// 连接表单
	formOpen               *ui.Signal[bool]
	formPage               *ui.Signal[int] // 表单左导航页：0 连接，1 代理，2 隧道
	editingID              string
	formNeedsPassword      bool // 编辑的连接没保存密码（副本取消补填等），占位明说
	formNeedsProxyPassword bool // 同上，代理密码
	fName                  *ui.Signal[string]
	fGroupSel              *ui.Signal[string] // 文件夹名，空为未分组，formGroupNew 为新建
	fGroupNew              *ui.Signal[string]
	formGroupOptions       *ui.Signal[[]string]
	fHost                  *ui.Signal[string]
	fPort                  *ui.Signal[string]
	fUser                  *ui.Signal[string]
	fNote                  *ui.Signal[string]
	fAuth                  *ui.Signal[int] // 0 密码，1 密钥
	fPassword              *ui.Signal[string]
	fKeySel                *ui.Signal[string] // 登记密钥 ID，空为手动填路径
	formKeyOptions         *ui.Signal[[]string]
	fKeyPath               *ui.Signal[string]
	fJumpSel               *ui.Signal[string] // 跳板机连接 ID，空为直连
	formJumpOptions        *ui.Signal[[]string]
	fProxyType             *ui.Signal[string] // 空不使用，socks5 / http
	formProxyOptions       *ui.Signal[[]string]
	fProxyHost             *ui.Signal[string]
	fProxyPort             *ui.Signal[string]
	fProxyUser             *ui.Signal[string]
	fProxyPassword         *ui.Signal[string]
	fwdRules               []store.ForwardRule // 表单里的隧道规则，保存时随连接落盘
	fwdWarnAck             string              // 非回环转发警告已确认的规则签名
	proxyWarnAck           string              // 代理地址变更复用旧密码警告已确认的签名
	hostWarnAck            string              // 主机变更复用旧密码警告已确认的签名
	fwdVer                 *ui.Signal[int]     // 规则变了重画表格/导航条数
	fwdSel                 *ui.Signal[int]     // 表格选中行，-1 无
	fwdEditOpen            *ui.Signal[bool]    // 添加/编辑隧道弹窗
	fwdEditIdx             int                 // 编辑的行，-1 为添加
	fwdEditErr             *ui.Signal[string]  // 弹窗内校验红字
	eFwdType               *ui.Signal[string]
	eFwdListenAddr         *ui.Signal[string]
	eFwdListenPort         *ui.Signal[string]
	eFwdTargetAddr         *ui.Signal[string]
	eFwdTargetPort         *ui.Signal[string]
	eFwdEnabled            *ui.Signal[bool]
	fwdEditEls             map[string]ui.Element // 弹窗字段，校验失败聚焦
	formErr                *ui.Signal[string]    // 表单校验错误，内联红字显示
	formEls                map[string]ui.Element // 表单字段元素，校验失败聚焦出错字段
	pwPromptOpen           *ui.Signal[bool]      // 连接时手输密码弹窗（没存密码/凭据库不可用）
	pwPromptText           *ui.Signal[string]    // 手输的密码
	pwPromptSave           *ui.Signal[bool]      // 勾选后保存到系统凭据库
	pwPromptTitle          string                // 弹窗标题，主线程写
	pwPromptBody           string                // 弹窗说明，主线程写
	pwPromptResult         chan pwPromptResult   // 手输结果，ok 区分取消与空密码
	pwPromptMu             sync.Mutex            // 同时只弹一个手输框
	pwCancel               chan struct{}         // 关窗时关闭，唤醒等手输的 goroutine
	pwCancelOnce           sync.Once

	deleteOpen *ui.Signal[bool]
	deleteID   string
}

// filePaneState SFTP 面板状态。
type filePaneState struct {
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
	fileViewVer     *ui.Signal[int] // 大目录后台过滤/排序完成通知
	fileViewSeq     int64
	fileViewKey     string // 正在后台算的键，空为无
	fileViewTimer   *time.Timer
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
	nameTab         *tab   // 弹窗打开时绑定的标签与代数，执行时校验同一会话
	nameGen         int64
	delFileOpen     *ui.Signal[bool]
	delTarget       files.Entry
	delDir          string // 删除目标所在目录，空为当前目录
	delTab          *tab
	delGen          int64
	rmOpen          *ui.Signal[bool]
	rmPath          string // 快速删除目标完整路径
	rmTab           *tab
	rmGen           int64
	fileClipTab     *tab   // 复制来源标签，跨标签不粘贴
	fileClipGen     int64  // 复制时会话代数，重连后不粘贴旧机器路径
	fileClipPath    string // 复制的远程完整路径，空为没复制
	fileClipName    string
	fileClipIsDir   bool
	chmodOpen       *ui.Signal[bool]
	chmodTarget     files.Entry
	chmodDir        string // 改权限目标所在目录，空为当前目录
	chmodTab        *tab
	chmodGen        int64
	chmodBits       [9]*ui.Signal[bool] // rwxrwxrwx
	chmodSpecial    [3]*ui.Signal[bool] // setuid/setgid/sticky，显式显示可改
	chmodCount      *ui.Signal[int]     // 递归项数，-1 未知/统计中
	chmodConfirm    *ui.Signal[bool]
}

// cmdState 快捷命令与命令栏状态。
type cmdState struct {
	cmdPath       string
	cmdBroken     bool // commands.json 读不懂时不覆盖
	cmdGroupsSig  *ui.Signal[[]commands.Group]
	cmdGroupNames *ui.Signal[[]string]
	cmdFormOpen   *ui.Signal[bool]
	cmdEditGroup  string
	cmdSecretAck  string
	cmdEditName   string
	fCmdName      *ui.Signal[string]
	fCmdBody      *ui.Signal[string]
	fCmdGroup     *ui.Signal[string]
	fCmdNewGroup  *ui.Signal[string]
	fCmdConfirm   *ui.Signal[bool]
	groupFormOpen *ui.Signal[bool]
	groupEditOld  string
	fGroupName    *ui.Signal[string]
	cmdDelOpen    *ui.Signal[bool]
	cmdDelGroup   string
	cmdDelName    string
	groupDelOpen  *ui.Signal[bool]
	groupDelName  string
	cmdInput      *ui.Signal[string]
	cmdSendHint   *ui.Signal[string] // 快捷卡片点不动时的提示，空为按连接状态显示
	cmdSelGroup   *ui.Signal[string] // 命令页签选中的分类，空为全部
	cmdSearch     *ui.Signal[string] // 命令页签搜索词
	svcSearch     *ui.Signal[string] // 服务页签搜索词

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
}

// findState 终端查找条状态。
type findState struct {
	// 终端查找条（Ctrl+F）
	findOpen    *ui.Signal[bool]
	findQuery   *ui.Signal[string]
	findStatus  *ui.Signal[string]
	findTabID   string // 查找作用的标签，切标签时迁移
	confirmOpen *ui.Signal[bool]
	pendingCmd  string
	pendingTab  *tab
	pendingGen  int64
}

// monitorState 监控列状态。
type monitorState struct {
	monData      *ui.Signal[*monView]
	monIfaceSel  *ui.Signal[string]
	monIfaceOpen *ui.Signal[bool]
	monIfaces    *ui.Signal[[]string]
	monDraws     []*ui.Element // 占用条与历史图，数据变时 Repaint
	monWake      chan struct{} // 唤醒监控立即采集
	monFull      atomic.Bool   // 待处理全采唤醒，轻采不覆盖
	sysInfoSeq   atomic.Int64
	sysInfoBusy  atomic.Bool
	procSortCPU  *ui.Signal[bool] // 进程表按 CPU 排（默认按内存），不落盘
	monHoverNet  *ui.Signal[int]  // 网络图悬停采样点下标，-1 为无
	monHoverLat  *ui.Signal[int]  // 延迟图悬停采样点下标，-1 为无
}

// scrollState 各滚动区状态。
type scrollState struct {
	tabScroll      *ui.ScrollState // 标签区横向滚动位置
	monScroll      *ui.ScrollState // 以下各滚动区：判溢出给滚动条让位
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
}

type app struct {
	closed     atomic.Bool // 主窗口已关闭：完成回调不再装回、弹窗统一取消
	win        *mygo.Window
	alertsMain *alertCenter
	alertsConn *alertCenter
	alertsKey  *alertCenter
	alertsSet  *alertCenter
	editors    []*editorWin
	cfgPath    string
	cfgStamp   fileStamp // 配置文件落盘戳，多实例改过就拒绝覆盖
	cfg        *store.Config
	known      *knownhosts.Store
	connsVer   *ui.Signal[int] // 连接列表变化计数，数据只在 cfg.Connections
	selected   *ui.Signal[string]
	tabs       *ui.Signal[[]*tab]
	activeTab  *ui.Signal[string]
	tabSeq     atomic.Int64

	leftW *ui.Signal[float32]
	sftpH *ui.Signal[float32]
	treeW *ui.Signal[float32]
	// 三个分隔条元素，双击恢复值随窗口大小重算（refreshSplitResets）。
	leftSplit, bottomSplit, treeSplit *ui.SplitElement
	settingsState
	connMgrState
	bottomState
	formState
	filePaneState
	cmdState
	findState
	monitorState
	scrollState
	tabRevealed   string                                                           // 上次滚入可见区的激活标签，避免每帧拉回
	termVer       *ui.Signal[int]                                                  // 重连换终端后递增，终端视图重建
	reconnectDial func(store.Connection) (*sshconn.Session, sshconn.Config, error) // 单测注入，空为真拨号

	upd *updateState

	lastClickID string
	lastClickAt time.Time
}

func newApp(cfgPath string, cfg *store.Config, known *knownhosts.Store,
	set settings.Settings, setPath string, setBroken bool) *app {
	a := &app{
		alertsMain: newAlertCenter(),
		alertsConn: newAlertCenter(),
		alertsKey:  newAlertCenter(),
		alertsSet:  newAlertCenter(),
		cfgPath:    cfgPath,
		cfg:        cfg,
		known:      known,
		upd:        newUpdateState(),
		termVer:    ui.NewSignal(0),
		connsVer:   ui.NewSignal(0),
		selected:   ui.NewSignal(""),
		tabs:       ui.NewSignalFunc[[]*tab](nil, nil),
		activeTab:  ui.NewSignal(""),
		leftW:      ui.NewSignal(set.Window.LeftW),
		sftpH:      ui.NewSignal(set.Window.BottomH),
		treeW:      ui.NewSignal(set.Window.TreeW),
		settingsState: settingsState{
			settings:          set,
			settingsPath:      setPath,
			settingsBroken:    setBroken,
			setPage:           ui.NewSignal(0),
			setVer:            ui.NewSignal(0),
			setTheme:          ui.NewSignal(0),
			setFont:           ui.NewSignal(set.TerminalFontSize),
			setFontFamily:     ui.NewSignal(""),
			setCursor:         ui.NewSignal(0),
			setScrollback:     ui.NewSignal(5000),
			setCopyOnSelect:   ui.NewSignal(false),
			setRightPaste:     ui.NewSignal(false),
			setTimeout:        ui.NewSignal(15),
			setKeepalive:      ui.NewSignal(30),
			setAutoRecon:      ui.NewSignal(false),
			setInterval:       ui.NewSignal(1),
			setProcRows:       ui.NewSignal(5),
			setHistPoints:     ui.NewSignal(60),
			setFollow:         ui.NewSignal(set.FollowCd),
			setShowHidden:     ui.NewSignal(true),
			setDownloadDir:    ui.NewSignal(""),
			setTransferNote:   ui.NewSignal(false),
			setConfirmWindow:  ui.NewSignal(set.ConfirmCloseWindow),
			setConfirmSession: ui.NewSignal(set.ConfirmCloseSession),
			setSchemeFollow:   ui.NewSignal(set.SchemeFollowAppearance),
			setAutoSelect:     ui.NewSignal(set.AutoSelectTab),
			setDanger:         ui.NewSignal(set.DangerConfirm),
			setScheme:         ui.NewSignal(set.TerminalScheme),
			setSchemeOpts:     ui.NewSignalFunc[[]string](nil, nil),
			setConcurrency:    ui.NewSignal(set.TransferConcurrency),
			licenseOpen:       ui.NewSignal(false),
		},
		connMgrState: connMgrState{
			connSearch:       ui.NewSignal(""),
			recent:           ui.NewSignalFunc(set.RecentConnections, nil),
			recentOff:        ui.NewSignal(set.RecentCleared),
			connecting:       ui.NewSignalFunc[[]string](nil, nil),
			connShowDeleted:  ui.NewSignal(false),
			connGroupFilter:  ui.NewSignal("all"),
			connGroupOptions: ui.NewSignalFunc[[]string](nil, nil),
			connCloseAfter:   ui.NewSignal(set.CloseConnAfterConnect()),
			connSelGroup:     ui.NewSignal(""),
			expandedGroups:   map[string]bool{},
			expandedVer:      ui.NewSignal(0),
			folderFormOpen:   ui.NewSignal(false),
			fFolderName:      ui.NewSignal(""),
			folderDelOpen:    ui.NewSignal(false),
			purgeOpen:        ui.NewSignal(false),
			keySel:           ui.NewSignal(""),
			keyVer:           ui.NewSignal(0),
			keyFormOpen:      ui.NewSignal(false),
			fKeyName:         ui.NewSignal(""),
			fKeyFile:         ui.NewSignal(""),
			fKeyPass:         ui.NewSignal(""),
			keyDelOpen:       ui.NewSignal(false),
			closeTabOpen:     ui.NewSignal(false),
			sysInfoOpen:      ui.NewSignal(false),
			sysInfoData:      ui.NewSignal[*monitor.SysInfo](nil),
		},
		cmdState: cmdState{
			cmdSelGroup: ui.NewSignal(""), cmdSearch: ui.NewSignal(""), svcSearch: ui.NewSignal(""),
			cmdGroupsSig:  ui.NewSignalFunc[[]commands.Group](nil, nil),
			cmdGroupNames: ui.NewSignalFunc[[]string](nil, nil),
			cmdFormOpen:   ui.NewSignal(false),
			fCmdName:      ui.NewSignal(""),
			fCmdBody:      ui.NewSignal(""),
			fCmdGroup:     ui.NewSignal(""),
			fCmdNewGroup:  ui.NewSignal(""),
			fCmdConfirm:   ui.NewSignal(false),
			groupFormOpen: ui.NewSignal(false),
			fGroupName:    ui.NewSignal(""),
			cmdDelOpen:    ui.NewSignal(false),
			groupDelOpen:  ui.NewSignal(false),
			cmdInput:      ui.NewSignal(""),
			cmdSendHint:   ui.NewSignal(""),
			cmdSuggest:    ui.NewSignalFunc[[]string](nil, nil),
			cmdHistOpen:   ui.NewSignal(false),
			cmdHistSel:    ui.NewSignal(0),
		},
		bottomState: bottomState{
			bottomTab:         ui.NewSignal(bottomFiles),
			bottomHidden:      ui.NewSignal(set.BottomHidden),
			treeVer:           ui.NewSignal(0),
			treeCursor:        ui.NewSignal(""),
			transfers:         transfers.New(),
			dropOver:          ui.NewSignal(false),
			transferList:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
			transferBadge:     ui.NewSignal(0),
			finishedTransfers: ui.NewSignal(0),
			transferUndo:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
			transferJobs:      map[int64]*transferJob{},
			treeLoading:       map[string]bool{},
		},
		formState: formState{
			formOpen:         ui.NewSignal(false),
			formPage:         ui.NewSignal(0),
			fName:            ui.NewSignal(""),
			fHost:            ui.NewSignal(""),
			fGroupSel:        ui.NewSignal(""),
			fGroupNew:        ui.NewSignal(""),
			formGroupOptions: ui.NewSignalFunc[[]string](nil, nil),
			fPort:            ui.NewSignal("22"),
			fUser:            ui.NewSignal("root"),
			fAuth:            ui.NewSignal(0),
			fNote:            ui.NewSignal(""),
			fPassword:        ui.NewSignal(""),
			fKeyPath:         ui.NewSignal(""),
			fKeySel:          ui.NewSignal(""),
			formKeyOptions:   ui.NewSignalFunc[[]string](nil, nil),
			fJumpSel:         ui.NewSignal(""),
			formJumpOptions:  ui.NewSignalFunc[[]string](nil, nil),
			fProxyType:       ui.NewSignal(""),
			fProxyHost:       ui.NewSignal(""),
			fProxyPort:       ui.NewSignal(""),
			formProxyOptions: ui.NewSignalFunc([]string{"", store.ProxySocks5, store.ProxyHTTP}, nil),
			fProxyUser:       ui.NewSignal(""),
			fProxyPassword:   ui.NewSignal(""),
			fwdVer:           ui.NewSignal(0),
			fwdSel:           ui.NewSignal(-1),
			fwdEditOpen:      ui.NewSignal(false),
			fwdEditIdx:       -1,
			fwdEditErr:       ui.NewSignal(""),
			eFwdType:         ui.NewSignal(store.ForwardLocal),
			eFwdListenAddr:   ui.NewSignal("127.0.0.1"),
			eFwdListenPort:   ui.NewSignal(""),
			eFwdTargetAddr:   ui.NewSignal(""),
			eFwdTargetPort:   ui.NewSignal(""),
			eFwdEnabled:      ui.NewSignal(true),
			fwdEditEls:       map[string]ui.Element{},
			formErr:          ui.NewSignal(""),
			formEls:          map[string]ui.Element{},
			pwPromptOpen:     ui.NewSignal(false),
			pwCancel:         make(chan struct{}),
			pwPromptText:     ui.NewSignal(""), pwPromptSave: ui.NewSignal(false),
			deleteOpen: ui.NewSignal(false),
		},
		findState: findState{
			findOpen:    ui.NewSignal(false),
			findQuery:   ui.NewSignal(""),
			findStatus:  ui.NewSignal(""),
			confirmOpen: ui.NewSignal(false),
		},
		monitorState: monitorState{
			monData:      ui.NewSignal[*monView](nil),
			monWake:      make(chan struct{}, 1),
			procSortCPU:  ui.NewSignal(false),
			monHoverNet:  ui.NewSignal(-1),
			monHoverLat:  ui.NewSignal(-1),
			monIfaceSel:  ui.NewSignal(set.MonitorIface),
			monIfaceOpen: ui.NewSignal(false),
			monIfaces:    ui.NewSignalFunc[[]string](nil, nil),
		},
		scrollState: scrollState{
			tabScroll:      ui.NewScrollState(),
			monScroll:      ui.NewScrollState(),
			diskScroll:     ui.NewScrollState(),
			sysInfoScroll:  ui.NewScrollState(),
			setScroll:      ui.NewScrollState(),
			treeScroll:     ui.NewScrollState(),
			fileScroll:     ui.NewScrollState(),
			transferScroll: ui.NewScrollState(),
			cmdCatScroll:   ui.NewScrollState(),
			cmdListScroll:  ui.NewScrollState(),
			keyScroll:      ui.NewScrollState(),
			connScroll:     ui.NewScrollState(),
			quickScroll:    ui.NewScrollState(),
			formScroll:     ui.NewScrollState(),
			updScroll:      ui.NewScrollState(),
		},
		filePaneState: filePaneState{
			filePath:         ui.NewSignal(""),
			fileList:         ui.NewSignalFunc[[]files.Entry](nil, nil),
			fileSel:          ui.NewSignal(""),
			fileMsg:          ui.NewSignal("未连接"),
			fileNotice:       ui.NewSignal(""),
			fileNoticeDetail: ui.NewSignal(""),
			fileReady:        ui.NewSignal(false),
			fileFilter:       ui.NewSignal(""),
			fileViewVer:      ui.NewSignal(0),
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
		},
	}
	for i := range a.chmodBits {
		a.chmodBits[i] = ui.NewSignal(false)
	}
	for i := range a.chmodSpecial {
		a.chmodSpecial[i] = ui.NewSignal(false)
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

// openCrashLog 打开 crash.log：预置的符号链接/FIFO 等非普通文件
// 先改名挪开不跟随（FIFO 会卡住启动、链接会把日志写到别处），
// 超 1MB 轮转到 .old。
func openCrashLog(crashPath string) (*os.File, error) {
	if fi, err := os.Lstat(crashPath); err == nil {
		if !fi.Mode().IsRegular() {
			if err := os.Rename(crashPath, crashPath+".bad"); err != nil {
				return nil, err
			}
		} else if fi.Size() > 1<<20 {
			_ = os.Remove(crashPath + ".old")
			_ = os.Rename(crashPath, crashPath+".old")
		}
	}
	f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, os.ErrInvalid
	}
	_ = f.Chmod(0o600)
	return f, nil
}

// rotatingLogWriter 运行期日志超限截断重写，不无限长。
type rotatingLogWriter struct {
	mu    sync.Mutex
	f     *os.File
	limit int64
	n     int64
}

func (w *rotatingLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n == 0 {
		if fi, err := w.f.Stat(); err == nil {
			w.n = fi.Size()
		}
	}
	if w.n+int64(len(p)) > w.limit {
		_ = w.f.Truncate(0)
		_, _ = w.f.Seek(0, 0)
		w.n = 0
	}
	n, err := w.f.Write(p)
	w.n += int64(n)
	return n, err
}

// Run 启动应用；iconPNG 与 licenseText 由入口嵌入仓库根文件传入。
func Run(iconPNG []byte, licenseText string) {
	appIconPNG = iconPNG
	// 界面全中文：先声明应用本身是中文写的，再选中文。
	// 只 SetLocale 不够：没声明语言时框架默认应用只有英文，
	// 选的中文匹配不上会被回退成英文（终端右键菜单就是这么变英文的）。
	mygo.App.SetLanguages("zh-Hans")
	mygo.App.SetLocale("zh-Hans")
	// 崩溃和 panic 都写到配置目录的 crash.log，GUI 程序没有控制台可看。
	if dir, err := store.Dir(); err == nil {
		if f, err := openCrashLog(filepath.Join(dir, "crash.log")); err == nil {
			log.SetOutput(&rotatingLogWriter{f: f, limit: 1 << 20})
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
		a.licenseText = licenseText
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
		a.win.OnClosed(func() { a.shutdown() })
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
