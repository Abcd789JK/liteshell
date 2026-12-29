// 连接列表操作、配置落盘与凭据事务。
package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/store"
)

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
	a.connsVer.Set(a.connsVer.Peek() + 1)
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
	cur := stampOf(path)
	if !recorded.ok {
		// 启动时文件不存在、现在有了：别的实例先写了（自己写后 stamp 会更新）。
		return cur.ok
	}
	if !cur.ok {
		return true // 曾存在现消失：别的实例删了，保存重建会覆盖删除
	}
	return cur.size != recorded.size || !cur.mod.Equal(recorded.mod)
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

// newCredTxnErr 只认 ErrNotFound 为不存在，其他 Get 错误中止事务
// （凭据库不可用时把旧密码当不存在，回滚会删掉旧条目）。
func newCredTxnErr(get func() (string, error), set func(string) error, del func() error) (credTxn, error) {
	old, err := get()
	if err != nil && !errors.Is(err, credstore.ErrNotFound) {
		return credTxn{}, err
	}
	return credTxn{get: get, set: set, del: del, old: old, existed: err == nil}, nil
}

// beginCredTxn 记下连接当前保存的密码（没有就是新建）。
func beginCredTxn(id string) (credTxn, error) {
	return newCredTxnErr(
		func() (string, error) { return credstore.Get(id) },
		func(pw string) error { return credstore.Set(id, pw) },
		func() error { return credstore.Delete(id) })
}

// beginProxyCredTxn 记下连接当前保存的代理密码。
func beginProxyCredTxn(id string) (credTxn, error) {
	return newCredTxnErr(
		func() (string, error) { return credstore.GetProxyPassword(id) },
		func(pw string) error { return credstore.SetProxyPassword(id, pw) },
		func() error { return credstore.DeleteProxyPassword(id) })
}

// rollback 恢复旧密码；原本没有就删掉刚写的条目。失败返回错误，
// 调用方弹窗告知手动核对，不静默吞。
func (t credTxn) rollback() error {
	if t.existed {
		return t.set(t.old)
	}
	return t.del()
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
		a.formNeedsPassword = true // 副本天然没密码条目，不等凭据库查询
		if dup.ProxyType != "" && dup.ProxyUser != "" {
			a.formNeedsProxyPassword = true
		}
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
