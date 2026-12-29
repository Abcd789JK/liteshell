// 连接拨号、凭据解析与主机密钥校验。
package app

import (
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/keyfile"
	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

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
		defer runOnMain(func() { a.doneConnecting(c.Name) })
		dial, pending, err := a.resolveDialPending(snap, c, true)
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
		a.dialAndOpen(dial, c.ID, reconnects, c.Name, pending,
			fmt.Sprintf("%s@%s:%d", c.User, c.Host, c.Port))
	}()
}

// dialError 是带标题的人话连接错误。
type dialError struct{ title, body, raw string }

func (e *dialError) Error() string { return e.title + "：" + e.body }

// pendingCredSave 手输且勾选保存的凭据：连接成功后才写凭据库，
// 输错不覆盖旧的好密码。
type pendingCredSave struct {
	label string
	save  func() error
}

func flushPendingCredSaves(pending []pendingCredSave) {
	for _, p := range pending {
		if err := p.save(); err != nil {
			errorDialogRaw(p.label+"没保存上", "本次已连接成功，下次还要再输。", err.Error())
		}
	}
}

// resolveDialFrom 按配置快照组装拨号参数：目标凭据现取，带跳板时
// 跳板凭据按其连接现取，不复制不落盘。后台 goroutine 调用。
// allowPrompt 为真时没存密码/凭据库不可用就弹框手输（手动连接）。
func (a *app) resolveDialFrom(snap *store.Config, c store.Connection, allowPrompt bool) (sshconn.Config, error) {
	dial, _, err := a.resolveDialPending(snap, c, allowPrompt)
	return dial, err
}

// connEndpoint 凭据绑定用的端点身份。
func connEndpoint(c store.Connection) string {
	return c.Host + ":" + strconv.Itoa(c.Port) + ":" + c.User
}

func proxyEndpoint(c store.Connection) string {
	return c.ProxyType + ":" + c.ProxyHost + ":" + strconv.Itoa(c.ProxyPort) + ":" + c.ProxyUser
}

func (a *app) resolveDialPending(snap *store.Config, c store.Connection, allowPrompt bool) (sshconn.Config, []pendingCredSave, error) {
	dial, pending, err := a.resolveOne(snap, c, allowPrompt)
	if err != nil {
		return dial, nil, err
	}
	if c.JumpID != "" {
		jump := snap.Find(c.JumpID)
		if jump == nil {
			return dial, nil, &dialError{title: "跳板机不对", body: "跳板机连接找不到了，编辑连接重新选。"}
		}
		jd, jpending, err := a.resolveOne(snap, *jump, allowPrompt)
		if err != nil {
			var de *dialError
			if errors.As(err, &de) {
				return dial, nil, &dialError{
					title: "跳板机「" + jump.Name + "」" + de.title,
					body:  de.body, raw: de.raw,
				}
			}
			return dial, nil, err
		}
		jd.Forwards = nil // 跳板只作通道，不启它自己的转发
		dial.Jump = &jd
		pending = append(pending, jpending...)
	}
	return dial, pending, nil
}

// resolveOne 解析一条连接的凭据成拨号参数，登记密钥查快照。
func (a *app) resolveOne(snap *store.Config, c store.Connection, allowPrompt bool) (sshconn.Config, []pendingCredSave, error) {
	keyPath, keyID := c.KeyPath, ""
	if c.Auth == store.AuthKey && c.KeyID != "" {
		entry := snap.FindKey(c.KeyID)
		if entry == nil {
			return sshconn.Config{}, nil, &dialError{title: "密钥找不到了",
				body: "这个连接用的私钥登记已被删除。去密钥管理重新登记，或编辑连接重新选密钥。"}
		}
		keyPath, keyID = entry.Path, entry.ID
	}
	password, passphrase := "", ""
	var pending []pendingCredSave
	if c.Auth == store.AuthPassword {
		pw, err := credstore.GetBound(c.ID, connEndpoint(c))
		if err != nil {
			if !allowPrompt {
				if errors.Is(err, credstore.ErrNotFound) || errors.Is(err, credstore.ErrEndpointMismatch) {
					return sshconn.Config{}, nil, &dialError{title: "还没有保存密码", body: "编辑这个连接，把密码填上保存。"}
				}
				return sshconn.Config{}, nil, &dialError{title: "系统凭据库不可用", body: "密码不会改存到文件里。", raw: err.Error()}
			}
			// 没存密码或凭据库不可用（Linux 无 Secret Service）就手输，不落盘。
			var save, ok bool
			pw, save, ok = a.promptPassword("输入密码",
				"「"+c.Name+"」没有保存的密码，输入后直接连接。")
			if !ok {
				return sshconn.Config{}, nil, &dialError{title: "已取消连接", body: "没有输入密码。"}
			}
			if save {
				id, v, ep := c.ID, pw, connEndpoint(c)
				pending = append(pending, pendingCredSave{"密码", func() error { return credstore.SetBound(id, ep, v) }})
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
					return sshconn.Config{}, nil, &dialError{title: "还没有保存私钥口令",
						body: "去密钥管理重新登记并填口令，或手动连接时输入。"}
				}
				var save, ok bool
				pw, save, ok = a.promptPassword("输入私钥口令",
					"「"+c.Name+"」的私钥有口令，输入后直接连接。")
				if !ok {
					return sshconn.Config{}, nil, &dialError{title: "已取消连接", body: "没有输入私钥口令。"}
				}
				if save {
					id, v := keyID, pw
					pending = append(pending, pendingCredSave{"私钥口令", func() error { return credstore.SetKeyPassphrase(id, v) }})
				}
			}
			// 私钥没加密或读不了：口令用不上，拨号时自然会报私钥的问题。
		}
		passphrase = pw
	} else if c.Auth == store.AuthKey && keyPath != "" {
		if _, perr := keyfile.Parse(keyPath, ""); errors.Is(perr, keyfile.ErrPassphraseNeeded) {
			if !allowPrompt {
				return sshconn.Config{}, nil, &dialError{title: "私钥有口令", body: "手动填的私钥已加密，去密钥管理登记并填口令，或手动连接时输入。"}
			}
			pw, _, ok := a.promptPassword("输入私钥口令", "「"+c.Name+"」的私钥有口令，输入后直接连接。")
			if !ok {
				return sshconn.Config{}, nil, &dialError{title: "已取消连接", body: "没有输入私钥口令。"}
			}
			passphrase = pw
		}
	}
	proxyPassword := ""
	if c.ProxyType != "" && c.ProxyUser != "" {
		pw, err := credstore.GetProxyBound(c.ID, proxyEndpoint(c))
		if err != nil {
			if !allowPrompt {
				if errors.Is(err, credstore.ErrNotFound) || errors.Is(err, credstore.ErrEndpointMismatch) {
					return sshconn.Config{}, nil, &dialError{title: "还没有保存代理密码",
						body: "编辑这个连接，把代理密码填上保存，或手动连接时输入。"}
				}
				return sshconn.Config{}, nil, &dialError{title: "读代理密码失败",
					body: "系统凭据库读不了，去连接表单重填代理密码。", raw: err.Error()}
			}
			// 没存代理密码或凭据库不可用就手输，和登录密码一致，不拿空密码硬连。
			var save, ok bool
			pw, save, ok = a.promptPassword("输入代理密码",
				"「"+c.Name+"」没有保存的代理密码，输入后直接连接。")
			if !ok {
				return sshconn.Config{}, nil, &dialError{title: "已取消连接", body: "没有输入代理密码。"}
			}
			if save {
				id, v, ep := c.ID, pw, proxyEndpoint(c)
				pending = append(pending, pendingCredSave{"代理密码", func() error { return credstore.SetProxyBound(id, ep, v) }})
			}
		}
		proxyPassword = pw
	}
	dial, err := c.DialConfig(password, keyPath, passphrase, proxyPassword)
	return dial, pending, err
}

// dialAndOpen 拨号并开标签，连接列表和环境变量直连共用。
func (a *app) dialAndOpen(dial sshconn.Config, connID string, reconnects int, title string, pending []pendingCredSave, detail string) {
	defer recoverPanic("连接")
	if a.closed.Load() {
		return
	}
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
		exited: ui.NewSignal(false), reconnects: reconnects,
		forwards:     sess.ForwardStatus(),
		reconnecting: ui.NewSignal(false), autoAttempt: ui.NewSignal(0),
		reconnectErr: ui.NewSignal("")}
	// 终端创建和开标签都在主线程做，拨号 goroutine 只负责网络。
	t.storeSnap(sessSnap{sess: sess, gen: 1})
	if a.closed.Load() { // 关窗后拨号才完成：关新会话，不开标签
		sess.Close()
		return
	}
	var termErr error
	runOnMain(func() {
		var term *terminal.Terminal
		opts := a.termOptions()
		opts.ShellIntegration = true
		opts.Conn = newTermConn(sess)
		opts.NoExitMessage = true // 断开文案由 termConn 中文注入
		opts.OnExit = func(int) { a.markExitedGen(t, 1) }
		opts.OnDirChange = func(dir string) {
			a.onTermDir(t, sessSnap{sess: sess, gen: 1}, dir)
		}
		a.wireTermKeys(t, &opts)
		if a.closed.Load() {
			termErr = errSessionChanged
			return
		}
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
		if !a.closed.Load() {
			errorDialogRaw("终端起不来", errHuman, termErr.Error())
		}
		return
	}
	// 终端创建+addTab 成功后才保存手输凭据：拨号成功但终端起不来/
	// 关窗时不把凭据写进库，下次连接重新手输确认。
	flushPendingCredSaves(pending)
	// 转发启动失败不拖垮连接，弹窗提醒一次，状态在监控列常驻可见。
	// 非回环监听（手改 config 绕过保存警告）连接成功也提示一次，
	// 监控列常驻红字标注，不重复弹窗轰炸。
	for _, st := range sess.ForwardStatus() {
		if !st.Active && !st.Rule.Disabled {
			errorDialogRaw("端口转发没起来", st.Rule.Describe()+" 没启动，SSH 连接不受影响。", st.Err)
		}
		if st.Active && !sshconn.IsLoopbackListen(st.Rule.ListenAddr) {
			errorDialog("转发监听在非本机地址", st.Rule.Describe()+" 局域网里其他设备能连进来（动态 SOCKS 无认证）。不需要就编辑连接改回 127.0.0.1。")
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

// verifyHostKey 首次连接弹窗确认指纹；变了让用户选取消或更新新指纹并继续连接。
func (a *app) verifyHostKey(hostport, fingerprint string) error {
	err := a.known.Verify(hostport, fingerprint, func(hostport, fingerprint string) bool {
		return a.alertsMain.ask(&alertReq{
			kind: alertHostKey, title: "首次连接", fp: fingerprint,
			body:    hostport,
			detail:  "和服务器上核对一致再信任，确认后保存，以后变了会先停下来让你确认是否更新。",
			buttons: []alertButton{{label: "取消"}, {label: "信任并连接", primary: true}},
		}) == 1
	})
	if !errors.Is(err, knownhosts.ErrMismatch) {
		return err
	}
	oldFP, ok := a.known.Saved(hostport)
	if ok && oldFP == fingerprint {
		return nil // 另一条连接刚更新成同一指纹
	}
	if !ok {
		return err
	}
	if a.alertsMain.ask(&alertReq{
		kind: alertMismatch, title: "主机密钥变了",
		fp: fingerprint, oldFP: oldFP, body: hostport + " 的指纹和保存的对不上。",
		detail:  "确认服务器确实重装、换机或 IP 已给新机器后，更新为现在的指纹并继续连接。不是你改的就取消连接。",
		buttons: []alertButton{{label: "取消连接"}, {label: "更新指纹并连接", danger: true}},
	}) != 1 {
		return err
	}
	if err := a.known.Replace(hostport, oldFP, fingerprint); err != nil {
		a.alertsMain.errorRaw("更新主机密钥失败",
			"新指纹没保存，已取消连接。可以重新连接再试一次。", err.Error())
		return knownhosts.ErrMismatch
	}
	return nil
}

func (a *app) nextTabID() string {
	return "tab-" + strconv.FormatInt(a.tabSeq.Add(1), 10)
}

// formGroupNew 是表单文件夹下拉里「新建文件夹」的哨兵值。
