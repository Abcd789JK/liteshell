// Package files 是 SFTP 文件面板的客户端封装与路径/格式化工具。
package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Abcd789JK/liteshell/internal/textfold"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/text/unicode/norm"
)

// Entry 是远程目录里的一项。
type Entry struct {
	Name    string
	Size    int64
	ModTime time.Time
	IsDir   bool
	Mode    os.FileMode
	UID     uint32 // SFTP stat 的属主/属组，服务器不给时为 0
	GID     uint32
}

// TypeName 类型列文案：文件夹/链接/扩展名类型（如 YAML 文件）。
func (e Entry) TypeName() string {
	if e.IsDir {
		return "文件夹"
	}
	if e.Mode&os.ModeSymlink != 0 {
		return "链接"
	}
	if i := strings.LastIndexByte(e.Name, '.'); i > 0 && i < len(e.Name)-1 {
		return strings.ToUpper(e.Name[i+1:]) + " 文件"
	}
	return "文件"
}

// ValidEntryName 条目名是否合法单段名（服务器返回 ../ 或 a/b 是恶意/坏数据）。
func ValidEntryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

// Join 拼远程路径（远程一律用 /，不用 filepath）。name 只认单段名，
// 含 / 或 ./.. 的不逃出 dir（落到占位名，操作不会打到目录外）。
func Join(dir, name string) string {
	if !ValidEntryName(name) {
		name = "_"
	}
	return path.Join(dir, name)
}

// Parent 上一级目录，根目录的上一级还是根。
func Parent(dir string) string {
	p := path.Dir(path.Clean(dir))
	if p == "." {
		return "/"
	}
	return p
}

// Resolve 把用户输入的路径解析成绝对路径：~ 展开 home，相对路径按当前目录。
func Resolve(in, cur, home string) string {
	in = strings.TrimSpace(in)
	if in == "" {
		return cur
	}
	if in == "~" {
		return home
	}
	if strings.HasPrefix(in, "~/") {
		return path.Clean(path.Join(home, in[2:]))
	}
	if path.IsAbs(in) {
		return path.Clean(in)
	}
	return path.Clean(path.Join(cur, in))
}

// SortEntries 目录在前，各自按名字不区分大小写排序。
func SortEntries(entries []Entry) { SortBy(entries, SortName, false) }

// SortKey 列表排序字段。
type SortKey int

const (
	SortName SortKey = iota
	SortSize
	SortTime
)

// SortBy 目录始终在前，组内按字段排序，desc 为降序；同值按名字升序兜底。
func SortBy(entries []Entry, key SortKey, desc bool) {
	n := len(entries)
	if n < 2 {
		return
	}
	// 小写名拼进一块内存，省掉每条一次分配；含非 ASCII 时退回逐条 Lower。
	var lowerBuf []byte
	var lowerOff []int
	var lower []string
	if key == SortName {
		ascii := true
		total := 0
		for _, e := range entries {
			total += len(e.Name)
			for i := 0; i < len(e.Name); i++ {
				if e.Name[i] >= 0x80 {
					ascii = false
				}
			}
		}
		if ascii {
			lowerBuf = make([]byte, 0, total)
			lowerOff = make([]int, n+1)
			for i, e := range entries {
				lowerOff[i] = len(lowerBuf)
				for j := 0; j < len(e.Name); j++ {
					c := e.Name[j]
					if c >= 'A' && c <= 'Z' {
						c += 'a' - 'A'
					}
					lowerBuf = append(lowerBuf, c)
				}
			}
			lowerOff[n] = len(lowerBuf)
		} else {
			lower = make([]string, n)
			for i, e := range entries {
				lower[i] = textfold.Lower(e.Name)
			}
		}
	}
	nameCmp := func(ia, ib int) int {
		if lowerBuf != nil {
			return bytes.Compare(lowerBuf[lowerOff[ia]:lowerOff[ia+1]], lowerBuf[lowerOff[ib]:lowerOff[ib+1]])
		}
		if lower != nil {
			return strings.Compare(lower[ia], lower[ib])
		}
		return textfold.CompareFold(entries[ia].Name, entries[ib].Name)
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(ia, ib int) int {
		a, b := &entries[ia], &entries[ib]
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		cmp := 0
		switch key {
		case SortSize:
			cmp = compareInt64(a.Size, b.Size)
		case SortTime:
			cmp = a.ModTime.Compare(b.ModTime)
		default:
			cmp = nameCmp(ia, ib)
		}
		if cmp == 0 {
			return nameCmp(ia, ib)
		}
		if desc {
			return -cmp
		}
		return cmp
	})
	// 按 idx 原地置换，省一整份 Entry 拷贝；idx 负数标记已归位。
	for i := range idx {
		if idx[i] < 0 || idx[i] == i {
			continue
		}
		tmp := entries[i]
		j := i
		for {
			src := idx[j]
			idx[j] = -1
			if src == i {
				entries[j] = tmp
				break
			}
			entries[j] = entries[src]
			j = src
		}
	}
}

func compareInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// FilterEntries 按文件名子串过滤，不区分大小写；空查询返回全部。
func FilterEntries(entries []Entry, query string) []Entry {
	q := strings.TrimSpace(query)
	if q == "" {
		return entries
	}
	// 先收下标再按命中数精确分配，少命中时不按整目录预分配。
	idx := make([]int, 0, len(entries))
	for i, e := range entries {
		if textfold.ContainsFold(e.Name, q) {
			idx = append(idx, i)
		}
	}
	out := make([]Entry, len(idx))
	for i, j := range idx {
		out[i] = entries[j]
	}
	return out
}

// FormatMode 权限字符串，如 drwxr-xr-x、-rw-r--r--。
func FormatMode(m os.FileMode) string {
	var b [10]byte
	switch {
	case m&os.ModeDir != 0:
		b[0] = 'd'
	case m&os.ModeSymlink != 0:
		b[0] = 'l'
	case m&os.ModeNamedPipe != 0:
		b[0] = 'p'
	case m&os.ModeSocket != 0:
		b[0] = 's'
	case m&os.ModeDevice != 0 && m&os.ModeCharDevice != 0:
		b[0] = 'c'
	case m&os.ModeDevice != 0:
		b[0] = 'b'
	default:
		b[0] = '-'
	}
	const rwx = "rwxrwxrwx"
	for i := 0; i < 9; i++ {
		if m&(1<<uint(8-i)) != 0 {
			b[1+i] = rwx[i]
		} else {
			b[1+i] = '-'
		}
	}
	if m&os.ModeSetuid != 0 {
		b[3] = map[bool]byte{true: 's', false: 'S'}[b[3] == 'x']
	}
	if m&os.ModeSetgid != 0 {
		b[6] = map[bool]byte{true: 's', false: 'S'}[b[6] == 'x']
	}
	if m&os.ModeSticky != 0 {
		b[9] = map[bool]byte{true: 't', false: 'T'}[b[9] == 'x']
	}
	return string(b[:])
}

// History 目录浏览历史栈，后退/前进用。
type History struct {
	dirs []string
	pos  int // 当前位置下标，空栈为 -1（零值靠 len 判断）
}

// Push 记一次跳转：与当前相同不重复记，截断前进栈。
func (h *History) Push(dir string) {
	if dir == "" {
		return
	}
	if len(h.dirs) > 0 && h.dirs[h.pos] == dir {
		return
	}
	if len(h.dirs) == 0 {
		h.dirs = append(h.dirs, dir)
	} else {
		h.dirs = append(h.dirs[:h.pos+1], dir)
	}
	h.pos = len(h.dirs) - 1
	if len(h.dirs) > 100 { // 只留最近 100 条
		h.dirs = h.dirs[len(h.dirs)-100:]
		h.pos = len(h.dirs) - 1
	}
}

func (h *History) CanBack() bool    { return h.pos > 0 }
func (h *History) CanForward() bool { return h.pos < len(h.dirs)-1 }

// BackTarget 后退目标，只看不移（加载成功后再 Back 落位）。
func (h *History) BackTarget() (string, bool) {
	if !h.CanBack() {
		return "", false
	}
	return h.dirs[h.pos-1], true
}

// ForwardTarget 前进目标，只看不移。
func (h *History) ForwardTarget() (string, bool) {
	if !h.CanForward() {
		return "", false
	}
	return h.dirs[h.pos+1], true
}

// Back 后退一步，返回目标目录。
func (h *History) Back() (string, bool) {
	if !h.CanBack() {
		return "", false
	}
	h.pos--
	return h.dirs[h.pos], true
}

// Forward 前进一步，返回目标目录。
func (h *History) Forward() (string, bool) {
	if !h.CanForward() {
		return "", false
	}
	h.pos++
	return h.dirs[h.pos], true
}

// FormatSize 人读大小。
func FormatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// Client 包一层 pkg/sftp，方法都是阻塞的，调用方放后台 goroutine。
// 目录列表带缓存：文件表与目录树共用，同目录并发请求合并成一次。
type Client struct {
	c        *sftp.Client
	conn     *ssh.Client // 传输再开独占 SFTP 通道用，Wrap 测试客户端为 nil
	identity string      // 连接身份哈希（主机指纹+hostport+用户），续传 meta 用
	closer   io.Closer   // 自持 SSH session 通道时连带关闭，nil 为无
	once     sync.Once
	cerr     error

	mu           sync.Mutex
	cache        map[string]dirCacheEntry
	cacheEntries int
	order        []string // LRU，尾部最近用
	inflight     map[string]*dirCall
	calls        map[string]int // 在途列目录数（含被 fresh 顶替的旧请求）
	gen          map[string]uint64
	callSeq      uint64            // 列目录启动序号，慢请求不覆盖后启动的快请求
	inserted     map[string]uint64 // 每目录已入缓存的最大启动序号
	now          func() time.Time
	listFn       func(string) ([]Entry, error) // 测试缝，nil 走真列目录
}

type dirCacheEntry struct {
	entries []Entry
	at      time.Time
}

type dirCall struct {
	done    chan struct{}
	gen     uint64
	seq     uint64
	fresh   bool
	entries []Entry
	err     error
}

// 目录缓存 30 秒；增删改/上传等写操作按目录失效，手动刷新走 ListFresh。
const (
	dirCacheTTL        = 30 * time.Second
	dirCacheMax        = 128
	dirCacheEntriesMax = 100000 // 全部缓存目录合计条目上限
)

func newClient(c *sftp.Client) *Client {
	return &Client{c: c, cache: map[string]dirCacheEntry{},
		inflight: map[string]*dirCall{}, calls: map[string]int{},
		gen: map[string]uint64{}, inserted: map[string]uint64{}, now: time.Now}
}

// New 在已有 SSH 连接上开 SFTP，不二次登录。
// 并发写打开：大文件上传不再等每个包的往返（下载的并发读库默认就开）。
func New(conn *ssh.Client) (*Client, error) {
	c, err := sftp.NewClient(conn, sftp.UseConcurrentWrites(true))
	if err != nil {
		return nil, err
	}
	fc := newClient(c)
	fc.conn = conn
	return fc, nil
}

// Wrap 包现成的 sftp 客户端（测试用）。
func Wrap(c *sftp.Client) *Client { return newClient(c) }

// SetIdentity 设置连接身份（主机指纹、hostport、用户拼的串），
// 只存哈希进续传 meta；没设身份时续传一律从头（不跨服务器拼接）。
func (c *Client) SetIdentity(id string) {
	if id != "" {
		c.identity = ContentHash([]byte(id))
	}
}

// Close 关 SFTP 客户端与自持的 session 通道，重复调用安全。
func (c *Client) Close() error {
	c.once.Do(func() {
		// 先关 session 通道打断 recv 阻塞读，再关客户端等它退出；
		// 反过来服务端不主动关通道时 Close 会挂住。
		if c.closer != nil {
			_ = c.closer.Close()
		}
		if c.c != nil {
			c.cerr = c.c.Close()
			if c.closer != nil && errors.Is(c.cerr, io.EOF) {
				c.cerr = nil // 通道已先关，stdin 关闭报 EOF 不算失败
			}
		}
	})
	return c.cerr
}

// NewTimeout 在已有 SSH 连接上开 SFTP 并取家目录，超时关掉 session
// 通道真正打断子系统请求、握手与 Getwd 的阻塞读（pkg/sftp 无
// context/deadline 版本，放弃等待不算超时）。已有通道时超时后等
// 构建 goroutine 退出才返回，迟到的客户端立即关闭不外泄；卡在
// NewSession 本身（尚无通道可关）时立即返回超时，迟到结果由后台
// 排空并关闭，不让调用方无限挂住。取家目录失败也算构建失败，
// 不拿 "/" 冒充家目录。
func NewTimeout(conn *ssh.Client, timeout time.Duration) (*Client, string, error) {
	return newTimeoutHome(conn, timeout, true)
}

// newClientTimeout 同 NewTimeout 但不取家目录，传输独占通道用。
func newClientTimeout(conn *ssh.Client, timeout time.Duration, needHome bool) (*Client, error) {
	c, _, err := newTimeoutHome(conn, timeout, needHome)
	return c, err
}

func newTimeoutHome(conn *ssh.Client, timeout time.Duration, needHome bool) (*Client, string, error) {
	type result struct {
		client *Client
		home   string
		err    error
	}
	ch := make(chan result, 1)
	var mu sync.Mutex
	var sess *ssh.Session
	timedOut := false
	go func() {
		s, err := conn.NewSession()
		if err != nil {
			ch <- result{err: err}
			return
		}
		mu.Lock()
		sess = s
		late := timedOut
		mu.Unlock()
		if late {
			s.Close()
			ch <- result{err: fmt.Errorf("连接 SFTP 超时")}
			return
		}
		pw, err := s.StdinPipe()
		if err == nil {
			var pr io.Reader
			pr, err = s.StdoutPipe()
			if err == nil {
				err = s.RequestSubsystem("sftp")
			}
			if err == nil {
				var raw *sftp.Client
				raw, err = sftp.NewClientPipe(pr, pw, sftp.UseConcurrentWrites(true))
				if err == nil {
					c := newClient(raw)
					c.conn = conn
					c.closer = s
					home := ""
					if needHome {
						h, herr := c.Home()
						if herr != nil {
							c.Close()
							ch <- result{err: fmt.Errorf("取远程家目录失败：%w", herr)}
							return
						}
						home = h
					}
					ch <- result{client: c, home: home}
					return
				}
			}
		}
		s.Close()
		ch <- result{err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.client, r.home, r.err
	case <-timer.C:
		mu.Lock()
		timedOut = true
		s := sess
		mu.Unlock()
		if s == nil {
			// 卡在 NewSession、尚无通道可关：立即返回，后台排空
			// 迟到结果（构建 goroutine 见 timedOut 会自关 session，
			// 万一仍产出客户端也在这里关掉），不无限等。
			go func() {
				if r := <-ch; r.client != nil {
					r.client.Close()
				}
			}()
			return nil, "", fmt.Errorf("连接 SFTP 超时（%s），请重试", timeout)
		}
		s.Close() // 关通道打断阻塞的握手/Getwd
		r := <-ch // 等构建 goroutine 真退出，迟到客户端不外泄
		if r.client != nil {
			r.client.Close()
		}
		return nil, "", fmt.Errorf("连接 SFTP 超时（%s），请重试", timeout)
	}
}

// Home 远程 home 目录。服务器返回空串也算失败，不拿空/根冒充。
func (c *Client) Home() (string, error) {
	home, err := c.c.Getwd()
	if err == nil && home == "" {
		err = fmt.Errorf("服务器没返回家目录")
	}
	return home, err
}

// List 列目录，目录在前按名排序。30 秒内同目录直接给缓存，
// 并发请求合并；失败不进缓存。
func (c *Client) List(dir string) ([]Entry, error) { return c.list(dir, false) }

// ListFresh 跳过缓存真列一遍并更新缓存（手动刷新、跟随 cd 用）。
func (c *Client) ListFresh(dir string) ([]Entry, error) { return c.list(dir, true) }

// removeCacheLocked 删缓存并同步 order 与条目计数，调用方持 mu。
func (c *Client) removeCacheLocked(dir string) {
	if e, ok := c.cache[dir]; ok {
		c.cacheEntries -= len(e.entries)
		delete(c.cache, dir)
	}
	for i, d := range c.order {
		if d == dir {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// touchCacheLocked 把 dir 挪到 LRU 尾部，调用方持 mu。
func (c *Client) touchCacheLocked(dir string) {
	for i, d := range c.order {
		if d == dir {
			c.order = append(append(c.order[:i], c.order[i+1:]...), dir)
			return
		}
	}
	c.order = append(c.order, dir)
}

// insertCacheLocked 入缓存并按目录数/总条目双上限淘汰最旧，调用方持 mu。
func (c *Client) insertCacheLocked(dir string, entries []Entry) {
	if len(entries) > dirCacheEntriesMax {
		return // 单目录超总预算不缓存
	}
	c.removeCacheLocked(dir)
	c.cache[dir] = dirCacheEntry{entries: slices.Clone(entries), at: c.now()}
	c.cacheEntries += len(entries)
	c.touchCacheLocked(dir)
	for len(c.order) > dirCacheMax || c.cacheEntries > dirCacheEntriesMax {
		c.removeCacheLocked(c.order[0])
	}
}

// pruneGenLocked 没有在途请求时 gen 没用了，删掉防唯一路径无限积累。
// inserted 同理：无在途时后续请求序号只会更大，不必留。
func (c *Client) pruneGenLocked(dir string) {
	if c.calls[dir] == 0 {
		delete(c.calls, dir)
		delete(c.gen, dir)
		delete(c.inserted, dir)
	}
}

// Cached 只看缓存有没有（界面判断要不要出加载态），不发请求。
func (c *Client) Cached(dir string) ([]Entry, bool) {
	dir = path.Clean(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[dir]
	if !ok {
		return nil, false
	}
	if c.now().Sub(e.at) >= dirCacheTTL {
		c.removeCacheLocked(dir)
		c.pruneGenLocked(dir)
		return nil, false
	}
	c.touchCacheLocked(dir)
	return slices.Clone(e.entries), true
}

func (c *Client) list(dir string, fresh bool) ([]Entry, error) {
	dir = path.Clean(dir)
	c.mu.Lock()
	locked := true
	defer func() {
		if locked {
			c.mu.Unlock() // panic 也不把锁带走 wedged 住后续列目录
		}
	}()
	if !fresh {
		if e, ok := c.cache[dir]; ok {
			if c.now().Sub(e.at) < dirCacheTTL {
				c.touchCacheLocked(dir)
				out := slices.Clone(e.entries)
				c.mu.Unlock()
				locked = false
				return out, nil
			}
			c.removeCacheLocked(dir)
		}
	}
	gen := c.gen[dir]
	// fresh 不加入刷新前已开始的普通请求，不然拿到的是旧结果
	// 还以完成时刻刷新 TTL，幽灵条目多活 30 秒。
	if call, ok := c.inflight[dir]; ok && call.gen == gen && (!fresh || call.fresh) {
		c.mu.Unlock()
		locked = false
		<-call.done
		return slices.Clone(call.entries), call.err
	}
	c.callSeq++
	call := &dirCall{done: make(chan struct{}), gen: gen, seq: c.callSeq, fresh: fresh}
	c.inflight[dir] = call
	c.calls[dir]++
	c.mu.Unlock()
	locked = false

	// listRemote panic 时也要唤醒合并等待者并清登记，再原样抛出。
	doneClosed := false
	defer func() {
		if r := recover(); r != nil {
			if !locked {
				c.mu.Lock()
				locked = true
			}
			call.err = fmt.Errorf("列目录出错：%v", r)
			if c.inflight[dir] == call {
				delete(c.inflight, dir)
			}
			c.calls[dir]--
			c.pruneGenLocked(dir)
			if !doneClosed {
				close(call.done)
			}
			panic(r)
		}
	}()
	var entries []Entry
	var err error
	if c.listFn != nil {
		entries, err = c.listFn(dir)
	} else {
		entries, err = c.listRemote(dir)
	}

	c.mu.Lock()
	locked = true
	call.entries, call.err = entries, err
	if c.inflight[dir] == call {
		delete(c.inflight, dir)
	}
	c.calls[dir]--
	// 只让启动序号不旧于已入缓存结果的请求写缓存：先启动的慢请求
	// 后完成时，手里是更旧的快照，不能覆盖后启动的 fresh 结果。
	if err == nil && c.gen[dir] == gen && call.seq >= c.inserted[dir] {
		c.inserted[dir] = call.seq
		c.insertCacheLocked(dir, entries)
	}
	c.pruneGenLocked(dir)
	close(call.done)
	doneClosed = true
	c.mu.Unlock()
	locked = false
	return slices.Clone(entries), err
}

// maxDirEntries 单目录条目上限，超了报错不静默截断。
// 结论（条目上限）：pkg/sftp 的 ReadDir 先把整目录物化成切片才
// 返回，没有流式 readdir 接口可中途截断，所以这个上限 bound 的
// 是保留/入缓存的条目数，挡不住恶意服务器单次响应本身的峰值
// 分配；递归走查（maxTreeEntries）是逐项检查的，那边能中途停。
var maxDirEntries = 100000

func (c *Client) listRemote(dir string) ([]Entry, error) {
	infos, err := c.c.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(infos) > maxDirEntries {
		return nil, fmt.Errorf("目录条目太多（%d 项，上限 %d），拒绝列出", len(infos), maxDirEntries)
	}
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		if !ValidEntryName(info.Name()) {
			continue // ../、a/b 这类条目名不进列表，操作拼不出目录外路径
		}
		e := Entry{
			Name: info.Name(), Size: info.Size(),
			ModTime: info.ModTime(), IsDir: info.IsDir(), Mode: info.Mode(),
		}
		if st, ok := info.Sys().(*sftp.FileStat); ok && st != nil {
			e.UID, e.GID = st.UID, st.GID
		}
		entries = append(entries, e)
	}
	SortEntries(entries)
	return entries, nil
}

// Invalidate 让某目录缓存失效（写操作后、手动刷新前）。
func (c *Client) Invalidate(dir string) {
	dir = path.Clean(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeCacheLocked(dir)
	if c.calls[dir] > 0 {
		c.gen[dir]++ // 作废在途结果；无在途时不留 gen 记录
	} else {
		c.pruneGenLocked(dir)
	}
}

// invalidateTree 让 dir、其父目录和全部已缓存子目录失效（递归写用）。
func (c *Client) invalidateTree(dir string) {
	dir = path.Clean(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	affected := map[string]bool{dir: true, Parent(dir): true}
	prefix := dir + "/"
	if dir == "/" {
		prefix = "/"
	}
	for cached := range c.cache {
		if cached == dir || strings.HasPrefix(cached, prefix) {
			affected[cached] = true
		}
	}
	// 在途未缓存的子目录也要作废，不然完成后陈旧结果入缓存。
	for inflight := range c.calls {
		if inflight == dir || strings.HasPrefix(inflight, prefix) {
			affected[inflight] = true
		}
	}
	for d := range affected {
		c.removeCacheLocked(d)
		if c.calls[d] > 0 {
			c.gen[d]++
		} else {
			c.pruneGenLocked(d)
		}
	}
}

// Exists 远程路径在不在（检查失败也算不在，粗略判断用）。
func (c *Client) Exists(p string) bool {
	ok, _ := c.ExistsErr(p)
	return ok
}

// ExistsErr 区分「不存在」与「检查失败」：覆盖确认前用，
// 权限/网络错误不能当不存在跳过确认。
func (c *Client) ExistsErr(p string) (bool, error) {
	_, err := c.c.Lstat(p) // 断链也算存在，覆盖确认不能跳过
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (c *Client) Mkdir(p string) error {
	err := c.c.Mkdir(p)
	c.Invalidate(Parent(p))
	return err
}
func (c *Client) Rename(old, new string) error {
	base := path.Base(new)
	if base == "." || base == ".." || base == "/" || base == "" {
		return fmt.Errorf("新名字不合法：%s", base)
	}
	if ok, err := c.ExistsErr(new); err != nil {
		return fmt.Errorf("检查目标是否存在失败：%w", err)
	} else if ok {
		return fmt.Errorf("目标已存在：%s", new)
	}
	err := c.c.Rename(old, new)
	if err == nil {
		// SFTP rename 无不覆盖语义（部分服务器直接覆盖），预检与改名间
		// 目标被建出来仍可能被覆盖；复查旧路径还在不在只能发现异常，
		// 无法撤销。预检已把窗口压到最小，协议限制在此说明。
		if ok, _ := c.ExistsErr(old); ok {
			err = fmt.Errorf("重命名后旧路径还在，请刷新确认：%s", old)
		}
	}
	c.invalidateTree(old)
	c.Invalidate(Parent(new))
	return err
}

// RemoveAll 删文件或整个目录。符号链接只删链接本身：
// pkg/sftp 的 RemoveAll 先 Stat（跟随链接），删指向目录的链接会
// 递归删掉目标目录内容，所以这里先 Lstat 区分。
func (c *Client) RemoveAll(p string) error {
	info, err := c.c.Lstat(p)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		err = c.c.Remove(p)
	} else {
		err = c.c.RemoveAll(p)
	}
	c.invalidateTree(p)
	return err
}

// Progress 传输进度回调，done/total 字节。
type Progress func(done, total int64)

// Upload 本地文件传到远程，同名直接覆盖（确认由调用方做）。
func (c *Client) Upload(local, remote string, progress Progress) error {
	return c.UploadCtx(context.Background(), local, remote, progress, nil)
}

// Download 远程文件下到本地，同名直接覆盖（确认由调用方做）。
func (c *Client) Download(remote, local string, progress Progress) error {
	return c.DownloadCtx(context.Background(), remote, local, progress, nil)
}

// FullPath 选中项的完整远程路径（复制路径用）。
func FullPath(dir, name string) string { return Join(dir, name) }

// SafeLocalName 把远程文件名净化成安全的本地单段名：
// 反斜杠、Windows 非法字符与 cmd 元字符（& ^ %）换成下划线，
// 防穿越、建不了文件，以及经 cmd.exe 打开时被当命令分隔符注入。
func SafeLocalName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`\/:*?"<>|&^%`, r) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), ". ")
	if out == "" || out == "." || out == ".." {
		return "_"
	}
	// Windows 保留名（CON、NUL、COM1 等，带扩展名也算）加前缀。
	base := out
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		out = "_" + out
	}
	return out
}

// LocalJoin 远程名拼到本地目录下，净化后确认仍在目录内。
func LocalJoin(dir, name string) string {
	joined := filepath.Join(dir, SafeLocalName(name))
	if rel, err := filepath.Rel(dir, joined); err != nil ||
		rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Join(dir, "_")
	}
	return joined
}

// LocalTarget 递归下载时远程路径对应的本地路径，保留目录结构。
// 根目录 "/" 落到占位子目录 "_"，子项也都在 "_" 之下，
// 与覆盖确认检查的落点一致，不平铺覆盖下载目录。
func LocalTarget(localBase, remoteRoot, remotePath string) string {
	root := path.Clean(remoteRoot)
	p := path.Clean(remotePath)
	var rel string
	if root == "/" {
		rel = "_" + strings.TrimPrefix(p, "/")
		if p != "/" {
			rel = "_/" + strings.TrimPrefix(p, "/")
		}
	} else {
		rel = strings.TrimPrefix(p, path.Dir(root))
		rel = strings.TrimPrefix(rel, "/")
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		parts[i] = SafeLocalName(part)
	}
	return filepath.Join(append([]string{localBase}, parts...)...)
}

// RemoteTarget 递归上传时本地路径对应的远程路径，保留目录结构。
// 本地根目录（/、C:\）同样落到占位子目录 "_" 之下。
func RemoteTarget(remoteBase, localRoot, localPath string) string {
	root := filepath.Clean(localRoot)
	if filepath.Dir(root) == root {
		rel, err := filepath.Rel(root, localPath)
		if err != nil || rel == "." {
			return path.Join(remoteBase, "_")
		}
		return path.Join(remoteBase, "_", filepath.ToSlash(rel))
	}
	rel, err := filepath.Rel(filepath.Dir(root), localPath)
	if err != nil {
		rel = filepath.Base(localPath)
	}
	return path.Join(remoteBase, filepath.ToSlash(rel))
}

// DirProgress 递归传输进度：当前文件名、已传/总字节。
type DirProgress func(name string, done, total int64)

// CreateFile 建空文件，同名报错不覆盖。
func (c *Client) CreateFile(p string) error {
	f, err := c.c.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	err = f.Close()
	c.Invalidate(Parent(p))
	return err
}

type dirItem struct {
	remote string
	size   int64
	isDir  bool
	perm   uint32
	mode   os.FileMode
}

// maxTreeEntries 递归传输/改权限条目上限，超了报错不静默截断。
var maxTreeEntries = 200000

// DownloadDir 把远程目录整个下到本地目录下（保留结构），同名覆盖由调用方先确认。
func (c *Client) DownloadDir(remote, localBase string, progress DirProgress) error {
	return c.DownloadDirCtx(context.Background(), remote, localBase, progress, nil)
}

func (c *Client) downloadDir(scope *transferScope, remote, localBase string, progress DirProgress, note NoteFunc) error {
	ctx := scope.ctx
	var items []dirItem
	var total int64
	walker := c.c.Walk(remote)
	for walker.Step() {
		if err := walker.Err(); err != nil {
			return fmt.Errorf("%s: %w", walker.Path(), err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		scope.touch()
		if wp := walker.Path(); wp != remote {
			rel := strings.TrimPrefix(wp, strings.TrimSuffix(remote, "/")+"/")
			if rel == wp || rel == "" {
				return fmt.Errorf("服务器返回了目录外条目 %q，拒绝下载", wp)
			}
			for _, part := range strings.Split(rel, "/") {
				if part == "" || part == "." || part == ".." || strings.Contains(part, "\\") {
					return fmt.Errorf("服务器返回了非法条目名 %q，拒绝下载", wp)
				}
			}
		}
		if len(items) >= maxTreeEntries {
			return fmt.Errorf("目录条目太多（超过 %d 项），拒绝整目录下载", maxTreeEntries)
		}
		info := walker.Stat()
		size := info.Size()
		perm := PermBits(info.Mode())
		if info.Mode()&os.ModeSymlink != 0 {
			// 预扫描就定性：指向目录/特殊文件/断链整单拒绝，
			// 不传一半才失败；指向文件按目标大小计进度。
			target, err := c.c.Stat(walker.Path())
			if err != nil {
				return fmt.Errorf("%s 是符号链接，目标查不清，拒绝下载：%w", walker.Path(), err)
			}
			if target.IsDir() {
				return fmt.Errorf("%s 是指向目录的符号链接，整目录下载不跟随，先单独下载目标目录", walker.Path())
			}
			if !target.Mode().IsRegular() {
				return fmt.Errorf("%s 是指向特殊文件的符号链接，拒绝下载", walker.Path())
			}
			size = target.Size()
			perm = PermBits(target.Mode())
			scope.touch()
		} else if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("%s 是特殊文件，拒绝下载", walker.Path())
		}
		items = append(items, dirItem{walker.Path(), size, info.IsDir(), perm, info.Mode()})
		if !info.IsDir() {
			total += size
		}
	}
	if err := checkCollisions(items, func(it dirItem) string {
		return LocalTarget(localBase, remote, it.remote)
	}); err != nil {
		return err
	}
	// 超长段名预扫：传一半才 ENAMETOOLONG 会留半棵树，先整单拒绝。
	for _, it := range items {
		rel := strings.TrimPrefix(LocalTarget(localBase, remote, it.remote),
			strings.TrimSuffix(filepath.Clean(localBase), string(filepath.Separator)))
		if err := checkSegments(rel, !it.isDir); err != nil {
			return err
		}
	}
	var done int64
	for _, it := range items {
		if err := scope.check(); err != nil {
			return err
		}
		scope.touch()
		local := LocalTarget(localBase, remote, it.remote)
		if it.isDir {
			// 本地已有同名链接不跟随写到链接目标里，报错让用户处理。
			if li, err := os.Lstat(local); err == nil && li.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("本地 %s 是符号链接，拒绝往链接目标里下载，先移走它", local)
			}
			if err := os.MkdirAll(local, 0o755); err != nil {
				return fmt.Errorf("%s: %w", it.remote, err)
			}
			continue
		}
		base := done
		err := c.downloadCtx(scope, it.remote, local, func(d, _ int64) {
			if progress != nil {
				progress(path.Base(it.remote), base+d, total)
			}
		}, note)
		if err != nil {
			return fmt.Errorf("%s: %w", it.remote, err)
		}
		done += it.size
		if progress != nil {
			progress(path.Base(it.remote), done, total)
		}
	}
	// 全部传完再逆序套目录权限（先收紧会挡子项写入）；只套 rwx，
	// 不把远程 setuid/setgid/sticky 带到本地。
	for i := len(items) - 1; i >= 0; i-- {
		if err := scope.check(); err != nil {
			return err
		}
		scope.touch()
		if items[i].isDir && items[i].perm != 0 {
			_ = os.Chmod(LocalTarget(localBase, remote, items[i].remote), os.FileMode(items[i].perm&0o777))
		}
	}
	return nil
}

// UploadDir 把本地目录整个传到远程目录下（保留结构），同名覆盖由调用方先确认。
func (c *Client) UploadDir(local, remoteBase string, progress DirProgress) error {
	return c.UploadDirCtx(context.Background(), local, remoteBase, progress, nil)
}

func (c *Client) uploadDir(scope *transferScope, local, remoteBase string, progress DirProgress, note NoteFunc) error {
	ctx := scope.ctx
	type item struct {
		local string
		size  int64
		isDir bool
		perm  uint32
	}
	var items []item
	var total int64
	err := filepath.WalkDir(local, func(p string, d os.DirEntry, err error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		scope.touch()
		if err != nil {
			return err
		}
		if len(items) >= maxTreeEntries {
			return fmt.Errorf("目录条目太多（超过 %d 项），拒绝整目录上传", maxTreeEntries)
		}
		// 符号链接与特殊文件不跟随上传内容：报错让用户处理，不静默跳过。
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s 是符号链接，整目录上传不跟随链接，先移走或单独传目标文件", p)
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("%s 是特殊文件，拒绝上传", p)
		}
		var size int64
		var perm uint32
		if info, err := d.Info(); err == nil {
			perm = PermBits(info.Mode())
			if !d.IsDir() {
				size = info.Size()
				total += size
			}
		} else if !d.IsDir() {
			return err
		}
		items = append(items, item{p, size, d.IsDir(), perm})
		return nil
	})
	if err != nil {
		return err
	}
	if err := checkCollisions(items, func(it item) string {
		return RemoteTarget(remoteBase, local, it.local)
	}); err != nil {
		return err
	}
	for _, it := range items {
		rel := strings.TrimPrefix(RemoteTarget(remoteBase, local, it.local),
			strings.TrimSuffix(path.Clean(remoteBase), "/"))
		if err := checkSegments(rel, !it.isDir); err != nil {
			return err
		}
	}
	var done int64
	for _, it := range items {
		if err := scope.check(); err != nil {
			return err
		}
		scope.touch()
		remote := RemoteTarget(remoteBase, local, it.local)
		if it.isDir {
			if li, err := c.c.Lstat(remote); err == nil && li.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("远程 %s 是符号链接，整目录上传拒绝跟随写入链接目标", remote)
			}
			if err := c.c.MkdirAll(remote); err != nil {
				return fmt.Errorf("%s: %w", it.local, err)
			}
			continue
		}
		base := done
		err := c.uploadCtx(scope, it.local, remote, func(d, _ int64) {
			if progress != nil {
				progress(filepath.Base(it.local), base+d, total)
			}
		}, note)
		if err != nil {
			return fmt.Errorf("%s: %w", it.local, err)
		}
		done += it.size
		if progress != nil {
			progress(filepath.Base(it.local), done, total)
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		if err := scope.check(); err != nil {
			return err
		}
		scope.touch()
		if items[i].isDir && items[i].perm != 0 {
			_ = c.c.Chmod(RemoteTarget(remoteBase, local, items[i].local), ModeFromPerm(items[i].perm&0o777))
		}
	}
	return nil
}

// ReadFile 读远程文件全文（编辑器用），超过 limit 直接报错不读。
func (c *Client) ReadFile(remote string, limit int64) ([]byte, error) {
	return c.ReadFileCtx(context.Background(), remote, limit)
}

// ReadFileCtx 同 ReadFile，走独占通道，ctx 取消/超时能打断阻塞读，
// 不误伤文件面板客户端。
func (c *Client) ReadFileCtx(ctx context.Context, remote string, limit int64) ([]byte, error) {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return nil, err
	}
	defer scope.close()
	data, err := scope.client.readFile(scope, remote, limit)
	return data, scope.mapErr(err)
}

func (c *Client) readFile(scope *transferScope, remote string, limit int64) ([]byte, error) {
	info, err := c.c.Stat(remote)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件，不能打开", remote)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("文件 %s，超过 %s", FormatSize(info.Size()), FormatSize(limit))
	}
	f, err := c.c.Open(remote)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件，不能打开", remote)
	}
	if err := scope.check(); err != nil {
		return nil, err
	}
	return readAllScope(scope, f, limit)
}

// readAllScope 分块读全文，每块报活动：慢速大文件不被停滞看门狗
// 误杀（单次 ReadAll 读完前不 touch，超过 stall 就被关通道）。
// 超过 limit 立即报错，不把整文件读进内存。
func readAllScope(scope *transferScope, r io.Reader, limit int64) ([]byte, error) {
	var out []byte
	buf := make([]byte, 256<<10)
	for {
		if err := scope.check(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			scope.touch()
			if int64(len(out)) > limit {
				return nil, fmt.Errorf("文件超过 %s", FormatSize(limit))
			}
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			if cerr := scope.check(); cerr != nil {
				return nil, cerr
			}
			return nil, err
		}
	}
}

// writeAllScope 分块写，每块报活动并查取消，同 readAllScope。
func writeAllScope(scope *transferScope, w io.Writer, data []byte) error {
	for len(data) > 0 {
		if err := scope.check(); err != nil {
			return err
		}
		chunk := data
		if len(chunk) > 256<<10 {
			chunk = chunk[:256<<10]
		}
		n, err := w.Write(chunk)
		if n > 0 {
			data = data[n:]
			scope.touch()
		}
		if err != nil {
			if cerr := scope.check(); cerr != nil {
				return cerr
			}
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	scope.touch()
	return nil
}

// WriteFile 把内容写回远程文件（编辑器保存用）：先写临时名再改名覆盖，
// 中途断线原文件完好；原权限位套回临时文件再改名。临时文件替换会
// 断开硬链接、丢 ACL/xattr（取舍，README 已说明）。
func (c *Client) WriteFile(remote string, data []byte) error {
	scope, err := c.beginTransfer(context.Background())
	if err != nil {
		return err
	}
	defer scope.close()
	err = scope.client.writeFile(scope, remote, data, 0, map[string]bool{})
	c.Invalidate(Parent(remote))
	return scope.mapErr(err)
}

func (c *Client) writeFile(scope *transferScope, remote string, data []byte, depth int, seen map[string]bool) error {
	if err := scope.check(); err != nil {
		return err
	}
	if depth > 10 || seen[remote] {
		return fmt.Errorf("符号链接环或链太深，拒绝保存：%s", remote)
	}
	seen[remote] = true
	// 符号链接写目标文件，不把链接本身替换成普通文件。
	if li, err := c.c.Lstat(remote); err == nil && li.Mode()&os.ModeSymlink != 0 {
		target, err := c.c.ReadLink(remote)
		if err != nil {
			return fmt.Errorf("读符号链接目标失败，未保存：%w", err)
		}
		if !path.IsAbs(target) {
			target = path.Join(Parent(remote), target)
		}
		return c.writeFile(scope, path.Clean(target), data, depth+1, seen)
	}
	perm := uint32(0o644)
	exists := false
	if info, err := c.c.Lstat(remote); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s 不是普通文件，拒绝覆盖", remote)
		}
		perm = PermBits(info.Mode())
		exists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查目标失败，未保存：%w", err)
	}
	if err := checkSegmentName(path.Base(remote), ".liteshell-000000000000.tmp"); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmp := remote + ".liteshell-" + hex.EncodeToString(suffix[:]) + ".tmp"
	f, err := c.c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	// 先收紧 0600 再写内容，失败留下的临时文件也不放宽权限。
	if err := c.c.Chmod(tmp, 0o600); err != nil {
		f.Close()
		_ = c.c.Remove(tmp)
		return fmt.Errorf("设置临时文件权限失败，未保存：%w", err)
	}
	if err := writeAllScope(scope, f, data); err != nil {
		f.Close()
		_ = c.c.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = c.c.Remove(tmp)
		return err
	}
	if err := c.c.Chmod(tmp, ModeFromPerm(perm)); err != nil {
		return fmt.Errorf("设置文件权限失败，新内容保留在 %s：%w", tmp, err)
	}
	// 替换失败保留临时文件并恢复原文件，不删新内容（见 renameReplace）。
	if err := renameReplace(c.c, tmp, remote, exists); err != nil {
		return err
	}
	c.Invalidate(Parent(remote))
	return nil
}

// ErrRemoteChanged 保存前复查发现远程内容与打开时基线不一致。
var ErrRemoteChanged = errors.New("远程文件已被修改")

// ContentHash 内容指纹（编辑器冲突检测基线）。
func ContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WriteFileChecked 带冲突检测的 WriteFile：保存前读远程现内容与
// 打开时基线哈希比对，不一致返回 ErrRemoteChanged 不覆盖。
// baseline 为空表示不检测（强制覆盖）。
func (c *Client) WriteFileChecked(remote string, data []byte, baseline string) error {
	return c.WriteFileCheckedCtx(context.Background(), remote, data, baseline)
}

// WriteFileCheckedCtx 同 WriteFileChecked，走独占通道，
// ctx 超时关通道打断阻塞读写，不误伤文件面板与在途传输。
func (c *Client) WriteFileCheckedCtx(ctx context.Context, remote string, data []byte, baseline string) error {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return err
	}
	defer scope.close()
	ec := scope.client
	if baseline != "" {
		cur, err := ec.readFile(scope, remote, 8<<20)
		if err != nil {
			return scope.mapErr(fmt.Errorf("复查远程文件失败，未保存：%w", err))
		}
		if ContentHash(cur) != baseline {
			return ErrRemoteChanged
		}
	}
	if err := scope.check(); err != nil {
		return err
	}
	err = ec.writeFile(scope, remote, data, 0, map[string]bool{})
	c.Invalidate(Parent(remote))
	return scope.mapErr(err)
}

// checkCollisions 目录传输预检：净化/大小写折叠/NFC 规范化后
// 目标重名的先报错，不传到一半静默覆盖。NFC：é 与 e+组合重音在
// APFS 等规范化不敏感文件系统上是同一个文件，只比字节会漏检。
// x/text 已是间接依赖，导入后 go.mod 需 tidy 把它转正（无新模块）。
func checkCollisions[T any](items []T, target func(T) string) error {
	seen := map[string]string{}
	for _, it := range items {
		tg := target(it)
		key := norm.NFC.String(strings.ToLower(tg))
		if prev, ok := seen[key]; ok {
			return fmt.Errorf("目录里有名字冲突（净化或大小写折叠后同名）：%s 与 %s，改名后再传", prev, tg)
		}
		seen[key] = tg
	}
	return nil
}
