// Package cmdhist 存命令历史并给命令框做补全与上下键导航。
// 文件内最旧在前，List 反转为最新在前；读写走 configfile。
package cmdhist

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"github.com/Abcd789JK/liteshell/internal/configfile"
	"github.com/Abcd789JK/liteshell/internal/textfold"
)

// MaxEntries 历史上限，超了丢最旧的。
const MaxEntries = 500

// diskFile 是 history.json 的落盘形状。
type diskFile struct {
	Commands []string `json:"commands"`
	extra    configfile.Extra
}

func (d *diskFile) UnmarshalJSON(data []byte) error {
	type alias diskFile
	extra, err := configfile.Decode(data, (*alias)(d))
	d.extra = extra
	return err
}

func (d diskFile) MarshalJSON() ([]byte, error) {
	type alias diskFile
	return configfile.Encode((*alias)(&d), d.extra)
}

// Store 是一份命令历史。方法带锁，主线程外调用也安全。
type Store struct {
	path    string
	mu      sync.Mutex
	cmds    []string // 最旧在前、最新在后，与文件一致
	extra   configfile.Extra
	broken  bool     // Load 失败过：Add 只记内存，不覆盖坏文件
	pending []string // 落盘失败待补写的条目
}

// Load 读历史；文件不存在返回空 Store 不报错。
// 文件损坏返回错误并备份原文，Store 仍可用（内存记、List 正常），
// 但 Add 不落盘、返回错误，直到用户修好或删掉坏文件后重新 Load。
func Load(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := configfile.ReadLimited(path, 16<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		s.broken = true
		return s, err
	}
	var disk diskFile
	if err := json.Unmarshal(data, &disk); err != nil {
		s.broken = true
		return s, configfile.WithBrokenBackup(path, data, fmt.Errorf("history.json 坏了: %w", err))
	}
	s.extra = disk.extra
	s.cmds = sanitize(disk.Commands)
	return s, nil
}

// 敏感命令判定（宁可误伤不落盘）：关键词赋值、URL 内嵌密码、
// 常见带密码参数（mysql -p、curl -u、redis-cli -a/--pass、
// docker login -p；docker run -p 是端口映射不算）、Cookie/
// session/jwt 头与 JWT 原文、私钥头。
var sensitiveRe = regexp.MustCompile(`(?i)(password|passwd|passphrase|pwd|token|secret|api[_-]?key|access[_-]?key|private[_-]?key|authorization|bearer|credential|cookie|session|phpsessid|jwt)[\w-]*\s*[:=]|://[^/\s:@]+:[^/\s@]+@|sshpass\s+-p|\b(mysql|mariadb|mysqldump)\b[^\n]*\s-p\S|\bcurl\b[^\n]*\s(-u|--user)\s*\S+:\S|\bredis-cli\b[^\n]*\s(-a|--pass)\s*\S|\bdocker\s+login\b[^\n]*\s(-p|--password)\b|--(password|passphrase|token|secret)[=\s]|\beyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]{4,}\b|BEGIN [A-Z ]*PRIVATE KEY`)

// LooksSensitive 命令里像带密码/令牌：历史不落盘，快捷命令保存时提醒。
func LooksSensitive(cmd string) bool { return sensitiveRe.MatchString(cmd) }

// sanitize 清洗读入的历史：去首尾空格、丢空条目与连续重复、
// 丢像带密钥的条目（旧版本已落盘的下次保存时清掉）、截到上限。
func sanitize(cmds []string) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		c = strings.TrimSpace(c)
		if c == "" || LooksSensitive(c) || (len(out) > 0 && out[len(out)-1] == c) {
			continue
		}
		out = append(out, c)
	}
	if len(out) > MaxEntries {
		out = out[len(out)-MaxEntries:]
	}
	return out
}

// appendPending 记待补写条目，上限 MaxEntries 丢最旧，
// 坏文件/锁失败期间无限 Add 不撑爆内存。
func (s *Store) appendPending(cmd string) {
	if LooksSensitive(cmd) {
		return
	}
	s.pending = append(s.pending, cmd)
	if len(s.pending) > MaxEntries {
		s.pending = append([]string(nil), s.pending[len(s.pending)-MaxEntries:]...)
	}
}

// Add 记一条命令并落盘。空命令忽略；连续重复也忽略，但有
// 待补写条目时先把 pending 落盘再返回，不让补写被重复命令吞掉。
// 落盘失败返回错误，但命令已进内存，List 照常能看到。
func (s *Store) Add(cmd string) error {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dup := len(s.cmds) > 0 && s.cmds[len(s.cmds)-1] == cmd
	if dup && len(s.pending) == 0 {
		return nil
	}
	if !dup {
		s.cmds = append(s.cmds, cmd)
		if len(s.cmds) > MaxEntries {
			s.cmds = s.cmds[len(s.cmds)-MaxEntries:]
		}
	}
	if s.broken {
		if !dup {
			s.appendPending(cmd)
		}
		return errors.New("history.json 是坏的，命令只记在内存里（原文件未覆盖，修好或删掉后重启恢复保存）")
	}
	// 跨进程锁内重读合并：另一实例刚记的历史不被覆盖；
	// 像带密钥的只留内存不落盘。
	unlock, err := configfile.Lock(s.path)
	if err != nil {
		if !dup {
			s.appendPending(cmd)
		}
		return err
	}
	defer unlock()
	diskCmds := []string{}
	extra := s.extra
	data, rerr := configfile.ReadLimited(s.path, 16<<20)
	switch {
	case rerr == nil:
		var disk diskFile
		if jerr := json.Unmarshal(data, &disk); jerr != nil {
			// 读到了但解析不了：备份原文并拒绝覆盖，
			// 不把坏文件（可能是新版格式）整份冲掉。
			if !dup {
				s.appendPending(cmd)
			}
			return configfile.WithBrokenBackup(s.path, data,
				fmt.Errorf("history.json 坏了，命令只记在内存里（原文件未覆盖）: %w", jerr))
		}
		diskCmds = sanitize(disk.Commands)
		extra = disk.extra
	case errors.Is(rerr, fs.ErrNotExist):
		// 首次落盘，diskCmds 为空
	default:
		// 读错误（权限/过大等）：不知道磁盘上有什么，不覆盖。
		if !dup {
			s.appendPending(cmd)
		}
		return fmt.Errorf("读 history.json 失败，命令只记在内存里（原文件未覆盖）: %w", rerr)
	}
	for _, c := range append(append([]string{}, s.pending...), cmd) {
		if !LooksSensitive(c) && (len(diskCmds) == 0 || diskCmds[len(diskCmds)-1] != c) {
			diskCmds = append(diskCmds, c)
		}
	}
	if len(diskCmds) > MaxEntries {
		diskCmds = diskCmds[len(diskCmds)-MaxEntries:]
	}
	out, err := json.MarshalIndent(diskFile{Commands: diskCmds, extra: extra}, "", "  ")
	if err != nil {
		if !dup {
			s.appendPending(cmd)
		}
		return err
	}
	if err := configfile.WriteAtomicHeld(s.path, append(out, '\n')); err != nil {
		if !dup {
			s.appendPending(cmd)
		}
		return err
	}
	s.pending = nil
	s.extra = extra
	return nil
}

// List 返回历史副本，最新在前；没有历史返回 nil。
func (s *Store) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cmds) == 0 {
		return nil
	}
	out := make([]string, len(s.cmds))
	for i, c := range s.cmds {
		out[len(s.cmds)-1-i] = c
	}
	return out
}

// Suggest 给命令框补全：历史 > 快捷命令 > 内置词表，前缀匹配排在
// 包含匹配前，不分大小写，去重；limit<=0 用 8。
func Suggest(input string, history, quick []string, limit int) []string {
	q := strings.TrimSpace(input)
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 1000 {
		limit = 1000 // API 边界上限，防调用方传天文数字撑爆分配
	}
	seen := make(map[string]bool, limit*2) // 按去空格后的形式去重
	var prefix, contains []string
	for _, src := range [][]string{history, quick, Common} {
		for _, cand := range src {
			c := strings.TrimSpace(cand)
			display := c
			if strings.HasSuffix(cand, " ") {
				display += " " // 词表里 cat 这类带尾随空格，选中直接接着打参数
			}
			if c == "" || display == q || seen[c] {
				continue
			}
			switch {
			case textfold.HasPrefixFold(c, q):
				seen[c] = true
				prefix = append(prefix, display)
				if len(prefix) >= limit {
					return prefix
				}
			case len(contains) < limit && textfold.ContainsFold(c, q):
				seen[c] = true
				contains = append(contains, display)
			}
		}
	}
	out := append(prefix, contains...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Navigator 是命令框上下键翻历史的状态。history 最新在前（即 Store.List）。
// 非并发安全，命令框主线程用。
type Navigator struct {
	history []string
	idx     int    // -1 未导航；否则指向 history 下标，0 为最新
	draft   string // 首次 Up 时保存的当前输入
}

// NewNavigator 用最新在前的历史建导航器（内部复制一份）。
func NewNavigator(history []string) *Navigator {
	return &Navigator{history: append([]string(nil), history...), idx: -1}
}

// Up 往旧翻：首次调用保存 current 为草稿并返回最新一条，
// 继续调用往旧走，到最旧后停在最旧（ok 仍为 true）。
// 空历史返回 ("", false)，current 不动。
func (n *Navigator) Up(current string) (string, bool) {
	if len(n.history) == 0 {
		return "", false
	}
	if n.idx < 0 {
		n.draft = current
		n.idx = 0
	} else if n.idx < len(n.history)-1 {
		n.idx++
	}
	return n.history[n.idx], true
}

// Down 往新翻：越过最新一条时恢复 Up 前保存的草稿并回到未导航状态。
// 未在导航时返回 ("", false)。
func (n *Navigator) Down() (string, bool) {
	if n.idx < 0 {
		return "", false
	}
	if n.idx == 0 {
		n.idx = -1
		return n.draft, true
	}
	n.idx--
	return n.history[n.idx], true
}

// Reset 回到未导航状态（用户手动改了输入或执行了命令时调用）。
func (n *Navigator) Reset() {
	n.idx = -1
	n.draft = ""
}
