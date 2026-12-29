// Package store 存连接配置，JSON 落配置目录（见 Dir），绝不存密码。
package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/Abcd789JK/liteshell/internal/configfile"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
)

// 认证方式。
const (
	AuthPassword = "password"
	AuthKey      = "key"
)

// 代理类型，空为不使用。
const (
	ProxySocks5 = "socks5"
	ProxyHTTP   = "http"
)

// 转发类型。
const (
	ForwardLocal   = "local"   // 本地转发 -L
	ForwardRemote  = "remote"  // 远程转发 -R
	ForwardDynamic = "dynamic" // 动态 SOCKS -D
)

// ForwardRule 是一条端口转发规则，连接建立后自动启动。
type ForwardRule struct {
	Type       string `json:"type"`
	ListenAddr string `json:"listenAddr,omitempty"` // 空为 127.0.0.1
	ListenPort int    `json:"listenPort"`
	TargetAddr string `json:"targetAddr,omitempty"` // 动态转发不用
	TargetPort int    `json:"targetPort,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"` // 禁用不启动，旧配置无此字段=启用
	extra      configfile.Extra
}

// Connection 是一条保存的连接，密码在系统凭据库里按 ID 存。
type Connection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group,omitempty"` // 文件夹名，空为未分组
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Auth    string `json:"auth"`
	KeyPath string `json:"keyPath,omitempty"` // 手动填的私钥路径（旧方式）
	KeyID   string `json:"keyId,omitempty"`   // 密钥管理里登记的私钥，优先于 KeyPath
	Note    string `json:"note,omitempty"`
	JumpID  string `json:"jumpId,omitempty"` // 跳板机连接 ID，空为直连
	// 代理：先经代理拨号再连 SSH；密码进系统凭据库，不进文件。
	ProxyType string           `json:"proxyType,omitempty"` // 空不使用，socks5 或 http
	ProxyHost string           `json:"proxyHost,omitempty"`
	ProxyPort int              `json:"proxyPort,omitempty"`
	ProxyUser string           `json:"proxyUser,omitempty"`
	Forwards  []ForwardRule    `json:"forwards,omitempty"` // 端口转发规则
	Deleted   bool             `json:"deleted,omitempty"`  // 软删除：默认隐藏，可恢复，密码保留
	extra     configfile.Extra // 未知字段原文，写回时带上
}

// KeyEntry 是密钥管理里登记的一把私钥：只登记路径，口令进系统凭据库，
// 私钥内容绝不进配置文件。
type KeyEntry struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	extra configfile.Extra
}

// Config 是配置文件内容。
type Config struct {
	Connections []Connection `json:"connections"`
	Groups      []string     `json:"groups,omitempty"` // 文件夹清单，空文件夹靠它存在
	Keys        []KeyEntry   `json:"keys,omitempty"`
	extra       configfile.Extra
	baseHash    [32]byte // Load/Save 时磁盘内容指纹，多实例覆盖检测
	baseSet     bool     // 已记录基线（文件不存在也算，见 baseAbsent）
	baseAbsent  bool     // 基线时文件不存在：之后别人建了文件不许覆盖
}

// sensitiveKeys 是未知字段里也不回写的凭据类字段名。
// 包含匹配（StripContains）：myPassword、aws_secret_access_key 这类变体名也剥。
var sensitiveKeys = []string{"password", "passwd", "passphrase", "secret", "token", "proxyPassword", "privateKey", "credential", "apiKey", "cookie", "sessionToken", "sessionId", "jwt", "bearer", "accessKey"}

func (r *ForwardRule) UnmarshalJSON(data []byte) error {
	type alias ForwardRule
	extra, err := configfile.Decode(data, (*alias)(r))
	r.extra = extra.StripContains(sensitiveKeys...)
	return err
}

func (r ForwardRule) MarshalJSON() ([]byte, error) {
	type alias ForwardRule
	return configfile.Encode((*alias)(&r), r.extra)
}

func (c *Connection) UnmarshalJSON(data []byte) error {
	type alias Connection
	extra, err := configfile.Decode(data, (*alias)(c))
	c.extra = extra.StripContains(sensitiveKeys...)
	return err
}

func (c Connection) MarshalJSON() ([]byte, error) {
	type alias Connection
	return configfile.Encode((*alias)(&c), c.extra)
}

func (k *KeyEntry) UnmarshalJSON(data []byte) error {
	type alias KeyEntry
	extra, err := configfile.Decode(data, (*alias)(k))
	k.extra = extra.StripContains(sensitiveKeys...)
	return err
}

func (k KeyEntry) MarshalJSON() ([]byte, error) {
	type alias KeyEntry
	return configfile.Encode((*alias)(&k), k.extra)
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type alias Config
	extra, err := configfile.Decode(data, (*alias)(c))
	c.extra = extra.StripContains(sensitiveKeys...)
	return err
}

func (c Config) MarshalJSON() ([]byte, error) {
	type alias Config
	return configfile.Encode((*alias)(&c), c.extra)
}

// Dir 是配置目录：优先程序所在目录（便携版，配置跟 exe 走）；
// 程序目录不可写（如装在 Program Files）才退回用户配置目录。
// macOS 在 .app 包内运行时例外：配置进用户配置目录，免得替换
// 新版 .app 时把包内配置一起丢掉。旧位置有配置会自动拷过来。
func Dir() (string, error) {
	dirOnce.Do(func() { dirCache, dirErr = resolveDir() })
	return dirCache, dirErr
}

var (
	dirOnce  sync.Once
	dirCache string
	dirErr   error
)

func resolveDir() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	base := userDir()
	exeWritable := exe != "" && !inAppBundle(runtime.GOOS, exe) && writable(filepath.Dir(exe))
	dir, from := configDirFor(runtime.GOOS, exe, base, exeWritable)
	if dir == "" {
		return "", errors.New("找不到配置目录")
	}
	if err := migrate(from, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// inAppBundle 判断 exe 是否在 macOS .app 包内（Contents/MacOS 下）。
func inAppBundle(goos, exe string) bool {
	if goos != "darwin" {
		return false
	}
	dir := filepath.Dir(exe)
	return filepath.Base(dir) == "MacOS" &&
		filepath.Base(filepath.Dir(dir)) == "Contents" &&
		strings.HasSuffix(filepath.Dir(filepath.Dir(dir)), ".app")
}

// configDirFor 定配置目录和要迁移的旧目录，纯函数方便测。
func configDirFor(goos, exe, userConfigDir string, exeWritable bool) (dir, migrateFrom string) {
	user := ""
	if userConfigDir != "" {
		user = filepath.Join(userConfigDir, "LiteShell")
	}
	if exe == "" {
		return user, ""
	}
	exeDir := filepath.Dir(exe)
	if inAppBundle(goos, exe) {
		return user, exeDir // 包内旧配置迁到用户配置目录
	}
	if exeWritable {
		return exeDir, user
	}
	return user, ""
}

// Clone 深拷贝一份配置：保存失败回滚、后台拨号查跳板都用快照，
// 不和主线程正在改的切片共享底层数组。
func (c *Config) Clone() *Config {
	if c == nil {
		return &Config{}
	}
	out := *c
	out.Connections = append([]Connection(nil), c.Connections...)
	for i := range out.Connections {
		out.Connections[i].Forwards = append([]ForwardRule(nil), c.Connections[i].Forwards...)
	}
	out.Groups = append([]string(nil), c.Groups...)
	out.Keys = append([]KeyEntry(nil), c.Keys...)
	return &out
}

func userDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return base
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".liteshell-write-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// migrate 把旧配置目录的文件拷到便携目录，只补缺失的，不覆盖。
func migrate(oldDir, newDir string) error {
	if oldDir == "" || oldDir == newDir {
		return nil
	}
	for _, name := range []string{"config.json", "known_hosts.json", "commands.json", "settings.json", "history.json"} {
		dst := filepath.Join(newDir, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		data, err := configfile.ReadLimited(filepath.Join(oldDir, name), 16<<20)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("迁移旧配置 %s 失败: %w", name, err)
		}
		// IfAbsent：检查与写入之间别人建了同名文件就不覆盖。
		if err := configfile.WriteAtomicIfAbsent(dst, data); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("迁移旧配置 %s 失败: %w", name, err)
		}
	}
	return nil
}

// DefaultPath 是 config.json 的默认位置。
func DefaultPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// Load 读配置；文件不存在返回空配置，坏 JSON 报错不覆盖。
func Load(path string) (*Config, error) {
	data, err := configfile.ReadLimited(path, 16<<20)
	if errors.Is(err, fs.ErrNotExist) {
		// 基线不存在也记录：之后别的实例先建了文件，
		// 本实例 Save 不许把人家的配置整份覆盖掉。
		return &Config{baseSet: true, baseAbsent: true}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, configfile.WithBrokenBackup(path, data, fmt.Errorf("配置文件坏了: %w", err))
	}
	if err := cfg.validateIDs(); err != nil {
		return nil, configfile.WithBrokenBackup(path, data, err)
	}
	for i := range cfg.Connections {
		cfg.Connections[i].Group = strings.TrimSpace(cfg.Connections[i].Group)
	}
	for i := range cfg.Groups {
		cfg.Groups[i] = strings.TrimSpace(cfg.Groups[i])
	}
	cfg.baseHash, cfg.baseSet = sha256.Sum256(data), true
	return &cfg, nil
}

// validateIDs 连接/密钥 ID 非空唯一且不含冒号：凭据库账号按
// 裸 ID / key:<id> / <id>:proxy 区分，手改撞名会串凭据。
func (c *Config) validateIDs() error {
	seen := map[string]bool{}
	check := func(kind, id string) error {
		if id == "" || strings.Contains(id, ":") {
			return fmt.Errorf("配置文件里%s ID 不合法（空或含冒号）: %q", kind, id)
		}
		if seen[id] {
			return fmt.Errorf("配置文件里 ID 重复: %q", id)
		}
		seen[id] = true
		return nil
	}
	for _, conn := range c.Connections {
		if err := check("连接", conn.ID); err != nil {
			return err
		}
	}
	for _, k := range c.Keys {
		if err := check("密钥", k.ID); err != nil {
			return err
		}
	}
	return nil
}

// normalizeGroups 分组名规范化：连接 Group 与清单都去首尾空格，
// 清单去空去重（保序）。Load/Save/Rows 口径一致，防 " 生产 " 与
// "生产" 被当两个文件夹、或清单里留空名重复名。
func (c *Config) normalizeGroups() {
	for i := range c.Connections {
		c.Connections[i].Group = strings.TrimSpace(c.Connections[i].Group)
	}
	seen := map[string]bool{}
	groups := make([]string, 0, len(c.Groups))
	for _, g := range c.Groups {
		if g = strings.TrimSpace(g); g != "" && !seen[g] {
			seen[g] = true
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		groups = nil
	}
	c.Groups = groups
}

// Save 原子写配置，权限 0600，未知字段一并带上。
// 保存前校验 ID（与 Load 同口径，手改/程序 bug 造的重复或含冒号
// ID 不许落盘串凭据）并规范化分组。
func (c *Config) Save(path string) error {
	if err := c.validateIDs(); err != nil {
		return err
	}
	c.normalizeGroups()
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	unlock, err := configfile.Lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	if c.baseSet {
		disk, rerr := configfile.ReadLimited(path, 16<<20)
		switch {
		case rerr == nil:
			// 基线时不存在、现在有了，或基线内容被改过：都拒绝覆盖
			// （磁盘内容恰好与要写的相同则放行，幂等保存）。
			if (c.baseAbsent || sha256.Sum256(disk) != c.baseHash) && !bytes.Equal(disk, data) {
				return fmt.Errorf("配置文件已被另一个 LiteShell 实例修改，已拒绝覆盖，请重启后重试")
			}
		case errors.Is(rerr, fs.ErrNotExist):
			if !c.baseAbsent {
				// 基线时文件在、现在被删了：拒绝悄悄重建，
				// 防删除意图被旧实例的保存复活整份配置。
				return fmt.Errorf("配置文件已被删除，已拒绝重新创建，请重启后重试")
			}
		default:
			return rerr
		}
	}
	if err := configfile.WriteAtomicHeld(path, data); err != nil {
		return err
	}
	c.baseHash, c.baseSet, c.baseAbsent = sha256.Sum256(data), true, false
	return nil
}

// Validate 检查连接字段是否齐全合法。
func (c Connection) Validate() error {
	switch {
	case strings.TrimSpace(c.Name) == "":
		return errors.New("名称不能为空")
	case strings.TrimSpace(c.Host) == "":
		return errors.New("主机不能为空")
	case strings.ContainsAny(c.Host, " \t\r\n"):
		return errors.New("主机不能带空格或换行")
	case c.Port < 1 || c.Port > 65535:
		return errors.New("端口要在 1-65535 之间")
	case strings.TrimSpace(c.User) == "":
		return errors.New("用户名不能为空")
	case c.Auth == AuthPassword:
	case c.Auth == AuthKey:
		if strings.TrimSpace(c.KeyPath) == "" && strings.TrimSpace(c.KeyID) == "" {
			return errors.New("密钥登录要选私钥")
		}
	default:
		return errors.New("认证方式不对")
	}
	switch c.ProxyType {
	case "":
	case ProxySocks5, ProxyHTTP:
		if strings.TrimSpace(c.ProxyHost) == "" {
			return errors.New("代理地址不能为空")
		}
		if strings.ContainsAny(c.ProxyHost, " \t\r\n") {
			return errors.New("代理地址不能带空格或换行")
		}
		if c.ProxyPort < 1 || c.ProxyPort > 65535 {
			return errors.New("代理端口要在 1-65535 之间")
		}
	default:
		return errors.New("代理类型不对")
	}
	type listenKey struct {
		addr string // 规范化后的监听地址（见 normalizeListen）
		port int
	}
	var seenLocal, seenRemote []listenKey
	for i, r := range c.Forwards {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("第 %d 条转发规则：%w", i+1, err)
		}
		if r.Disabled {
			continue // 禁用不监听，不占端口也不算冲突
		}
		key := listenKey{normalizeListen(r.ListenAddr), r.ListenPort}
		// remote 在服务器上监听、local/dynamic 在本机监听，分开判冲突。
		occupy := &seenLocal
		if r.Type == ForwardRemote {
			occupy = &seenRemote
		}
		for _, old := range *occupy {
			if old.port == key.port && listenOverlap(old.addr, key.addr) {
				return fmt.Errorf("转发监听 %s:%d 重复了", displayListen(r.ListenAddr), r.ListenPort)
			}
		}
		*occupy = append(*occupy, key)
	}
	return nil
}

// normalizeListen 规范化监听地址判冲突：空/localhost/127.x/::1 都是
// 回环（同一端口互相冲突，保守合并）；0.0.0.0/::/* 是通配，与同
// 端口任何地址冲突；其余 IP 用标准形，主机名小写去尾点。
func normalizeListen(addr string) string {
	a := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(addr)), ".")
	a = strings.TrimPrefix(strings.TrimSuffix(a, "]"), "[")
	switch a {
	case "", "localhost":
		return "loopback"
	case "*", "0.0.0.0", "::":
		return "wildcard"
	}
	if ip := net.ParseIP(a); ip != nil {
		if ip.IsLoopback() {
			return "loopback"
		}
		if ip.IsUnspecified() {
			return "wildcard"
		}
		return ip.String()
	}
	return a
}

func listenOverlap(a, b string) bool {
	return a == b || a == "wildcard" || b == "wildcard"
}

func displayListen(addr string) string {
	if strings.TrimSpace(addr) == "" {
		return "127.0.0.1"
	}
	return addr
}

// Validate 检查一条转发规则。
func (r ForwardRule) Validate() error {
	switch r.Type {
	case ForwardLocal, ForwardRemote, ForwardDynamic:
	default:
		return errors.New("转发类型不对")
	}
	if strings.ContainsAny(r.ListenAddr, " \t\r\n") || strings.ContainsAny(r.TargetAddr, " \t\r\n") {
		return errors.New("转发地址不能带空格或换行")
	}
	if r.ListenPort < 1 || r.ListenPort > 65535 {
		return errors.New("监听端口要在 1-65535 之间")
	}
	if r.Type != ForwardDynamic {
		if strings.TrimSpace(r.TargetAddr) == "" {
			return errors.New("目标地址不能为空")
		}
		if r.TargetPort < 1 || r.TargetPort > 65535 {
			return errors.New("目标端口要在 1-65535 之间")
		}
	}
	return nil
}

// JumpCandidates 可作跳板的连接：排除自己、已删除、自身带跳板的（防环）。
func (c *Config) JumpCandidates(selfID string) []Connection {
	var out []Connection
	for _, conn := range c.Connections {
		if conn.ID == selfID || conn.Deleted || conn.JumpID != "" {
			continue
		}
		out = append(out, conn)
	}
	return out
}

// ValidateJump 检查跳板选择是否合法，jumpID 为空表示直连。
func (c *Config) ValidateJump(selfID, jumpID string) error {
	if jumpID == "" {
		return nil
	}
	if jumpID == selfID {
		return errors.New("不能拿自己作跳板")
	}
	jump := c.Find(jumpID)
	if jump == nil {
		return errors.New("跳板机连接找不到了，编辑连接重新选")
	}
	if jump.Deleted {
		return fmt.Errorf("跳板机「%s」已删除，先恢复或换一台", jump.Name)
	}
	if jump.JumpID != "" {
		return fmt.Errorf("跳板机「%s」自己也带跳板，不能再套一层", jump.Name)
	}
	return nil
}

// Upsert 按 ID 新增或更新一条连接；表单新建的条目继承旧条目的未知字段。
func (c *Config) Upsert(conn Connection) {
	for i := range c.Connections {
		if c.Connections[i].ID == conn.ID {
			if conn.extra == "" {
				conn.extra = c.Connections[i].extra
			}
			c.Connections[i] = conn
			return
		}
	}
	c.Connections = append(c.Connections, conn)
}

// Delete 按 ID 删一条连接，删到了返回 true。
func (c *Config) Delete(id string) bool {
	for i := range c.Connections {
		if c.Connections[i].ID == id {
			c.Connections = append(c.Connections[:i], c.Connections[i+1:]...)
			return true
		}
	}
	return false
}

// DialConfig 把连接和凭据组装成拨号参数；密码认证没密码就报错。
// keyPath 是解析好的私钥路径（登记密钥查表或手动路径），keyPassphrase 是私钥口令。
func (c Connection) DialConfig(password, keyPath, keyPassphrase, proxyPassword string) (sshconn.Config, error) {
	if err := c.Validate(); err != nil {
		return sshconn.Config{}, err
	}
	d := sshconn.Config{Name: c.Name, Host: c.Host, Port: c.Port, User: c.User}
	if c.ProxyType != "" {
		d.Proxy = &sshconn.Proxy{Type: c.ProxyType, Host: c.ProxyHost, Port: c.ProxyPort,
			User: c.ProxyUser, Password: proxyPassword}
	}
	for _, r := range c.Forwards {
		d.Forwards = append(d.Forwards, sshconn.ForwardRule{
			Type: r.Type, ListenAddr: r.ListenAddr, ListenPort: r.ListenPort,
			TargetAddr: r.TargetAddr, TargetPort: r.TargetPort, Disabled: r.Disabled,
		})
	}
	switch c.Auth {
	case AuthPassword:
		if password == "" {
			return sshconn.Config{}, errors.New("还没有保存密码，编辑连接填一下")
		}
		d.Password = password
	case AuthKey:
		if strings.TrimSpace(keyPath) == "" {
			return sshconn.Config{}, errors.New("这个连接用的密钥找不到了，去密钥管理里看看，或编辑连接重新选")
		}
		d.Key = keyPath
		d.KeyPassphrase = keyPassphrase
	}
	return d, nil
}

// NewID 生成一个随机连接 ID。
func NewID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
