// Package configfile 是各配置文件的共用读写：未知字段保留、原子写、损坏备份。
package configfile

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Extra 是结构体不认识的字段原文（JSON 对象），降级运行时靠它不丢数据。
type Extra string

// Decode 把 data 解进 alias（结构体的别名类型），未知字段收进 Extra 返回。
func Decode(data []byte, alias any) (Extra, error) {
	if err := json.Unmarshal(data, alias); err != nil {
		return "", err
	}
	if string(bytes.TrimSpace(data)) == "null" {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", err
	}
	known := knownKeys(alias)
	for k := range fields {
		if known[strings.ToLower(k)] {
			delete(fields, k)
		}
	}
	if len(fields) == 0 {
		return "", nil
	}
	out, err := json.Marshal(fields)
	return Extra(out), err
}

// Encode 序列化 alias 并把 Extra 里的未知字段拼回去；已知字段以结构体为准。
func Encode(alias any, extra Extra) ([]byte, error) {
	base, err := json.Marshal(alias)
	if err != nil || extra == "" {
		return base, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(extra), &fields); err != nil {
		return nil, err
	}
	known := knownKeys(alias)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if !known[strings.ToLower(k)] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return base, nil
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	buf.Write(bytes.TrimSuffix(bytes.TrimSpace(base), []byte("}")))
	for _, k := range keys {
		if buf.Len() > 1 { // 不是空对象才要逗号
			buf.WriteByte(',')
		}
		name, _ := json.Marshal(k)
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(fields[k])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Strip 去掉 Extra 里指定字段（不分大小写、精确匹配）。
func (e Extra) Strip(keys ...string) Extra {
	drop := map[string]bool{}
	for _, k := range keys {
		drop[strings.ToLower(k)] = true
	}
	return e.stripMatching(func(k string) bool { return drop[strings.ToLower(k)] })
}

// StripContains 去掉 Extra 里字段名包含任一关键词的字段（不分大小写，
// 忽略 -/_/空格）：myPassword、aws_secret_access_key、private-key 这类
// 变体名也剥，凭据类未知字段不回写。代价是 tokenCount 这类无害字段
// 也会被剥——凭据防泄漏优先，未知字段本就不是本版本的数据。
func (e Extra) StripContains(keys ...string) Extra {
	var needles []string
	for _, k := range keys {
		if n := normalizeKey(k); n != "" {
			needles = append(needles, n)
		}
	}
	return e.stripMatching(func(k string) bool {
		nk := normalizeKey(k)
		for _, n := range needles {
			if strings.Contains(nk, n) {
				return true
			}
		}
		return false
	})
}

func normalizeKey(k string) string {
	return strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(k))
}

func (e Extra) stripMatching(dropKey func(string) bool) Extra {
	if e == "" {
		return e
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e), &fields); err != nil {
		return e
	}
	var stripValue func(raw json.RawMessage) json.RawMessage
	stripValue = func(raw json.RawMessage) json.RawMessage {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			for k, v := range obj {
				if dropKey(k) {
					delete(obj, k)
				} else {
					obj[k] = stripValue(v)
				}
			}
			out, err := json.Marshal(obj)
			if err == nil {
				return out
			}
			return raw
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err == nil {
			for i, v := range arr {
				arr[i] = stripValue(v)
			}
			out, err := json.Marshal(arr)
			if err == nil {
				return out
			}
		}
		return raw
	}
	for k, v := range fields {
		if dropKey(k) {
			delete(fields, k)
		} else {
			fields[k] = stripValue(v)
		}
	}
	if len(fields) == 0 {
		return ""
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return e
	}
	return Extra(out)
}

var knownKeysCache sync.Map // reflect.Type -> map[string]bool

// knownKeys 按 json tag 列结构体字段名（小写），未知字段判定用。按类型缓存。
func knownKeys(v any) map[string]bool {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return map[string]bool{}
	}
	if cached, ok := knownKeysCache.Load(t); ok {
		return cached.(map[string]bool)
	}
	keys := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.PkgPath != "" { // 未导出字段不进 JSON
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		keys[strings.ToLower(name)] = true
	}
	knownKeysCache.Store(t, keys)
	return keys
}

// Lock 跨进程文件锁（path.lock 独占创建）：多实例同时改同一配置
// 时串行化读-改-写。等 5 秒拿不到报错；锁文件超过 30 秒没动静
// 视为上个进程崩了留下的，原子夺取后重试。返回解锁函数。
func Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lockPath := path + ".lock"
	token := randToken()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(token)
			f.Close()
			stopBeat := make(chan struct{})
			go func() {
				tick := time.NewTicker(10 * time.Second)
				defer tick.Stop()
				for {
					select {
					case <-stopBeat:
						return
					case <-tick.C:
						if data, err := os.ReadFile(lockPath); err == nil && string(data) == token {
							now := time.Now()
							_ = os.Chtimes(lockPath, now, now)
						}
					}
				}
			}()
			return func() {
				close(stopBeat)
				removeLockIfToken(lockPath, token)
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if stealStaleLock(lockPath) {
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s 正被另一个 LiteShell 实例占用，稍后再试", filepath.Base(path))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func randToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// stealStaleLock 原子夺取陈旧锁：先记下 token 与 mtime，再 rename
// 到唯一临时名（rename 是原子的，两个夺取者只有一个成功），核对
// 夺到的确是刚看到的那把陈旧锁才删；若期间旧锁已被释放、新锁
// 已建（token 变了或 mtime 不再陈旧），把误夺的新锁用硬链接
// 还原回原位（Link 不覆盖已有文件），不删别人的新锁。
// 返回 true 表示锁位已空、可立即重试独占创建。
func stealStaleLock(lockPath string) bool {
	fi, err := os.Stat(lockPath)
	if err != nil || time.Since(fi.ModTime()) <= 30*time.Second {
		return false
	}
	seen, err := os.ReadFile(lockPath)
	if err != nil {
		return false
	}
	stolen := lockPath + ".stolen-" + randToken()
	if err := os.Rename(lockPath, stolen); err != nil {
		return false // 被别人先夺走或刚释放
	}
	data, rerr := os.ReadFile(stolen)
	sfi, serr := os.Stat(stolen)
	if rerr == nil && serr == nil && string(data) == string(seen) &&
		time.Since(sfi.ModTime()) > 30*time.Second {
		_ = os.Remove(stolen) // 确认是陈旧锁，夺取成功
		return true
	}
	// 误夺了新锁：还原。原位已被占时等对方释放后再链回去，
	// 不能直接删掉——那会让锁主以为自己还持锁、别人却能进。
	for i := 0; ; i++ {
		if err := os.Link(stolen, lockPath); err == nil {
			_ = os.Remove(stolen)
			return false
		}
		if i > 100 { // 约 5 秒还还不回去只能放弃，锁主心跳/解锁 token 核对兜底
			_ = os.Remove(stolen)
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// removeLockIfToken 只删自己那把锁：rename 到唯一名后核对 token，
// 不是自己的（已被夺取、新锁已建）就硬链接还原，防误删新锁。
func removeLockIfToken(lockPath, token string) {
	mine := lockPath + ".unlock-" + randToken()
	if err := os.Rename(lockPath, mine); err != nil {
		return
	}
	if data, err := os.ReadFile(mine); err == nil && string(data) == token {
		_ = os.Remove(mine)
		return
	}
	for i := 0; i <= 100; i++ {
		if err := os.Link(mine, lockPath); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = os.Remove(mine)
}

// WriteAtomic 写临时文件、落盘后再 rename 替换，失败不破坏原文件、不留临时文件。
// 写本身跨进程串行；读-改-写全程防丢要用 Lock + WriteAtomicHeld。
func WriteAtomic(path string, data []byte) error {
	unlock, err := Lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	return WriteAtomicHeld(path, data)
}

// WriteAtomicIfAbsent 只在文件不存在时原子写（迁移/首次创建用）：
// 锁内查存在性，文件已存在返回 fs.ErrExist 且不覆盖，
// 防 Stat 检查与写入之间的竞态把别人刚写的文件冲掉。
func WriteAtomicIfAbsent(path string, data []byte) error {
	unlock, err := Lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s: %w", path, fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return WriteAtomicHeld(path, data)
}

// WriteAtomicHeld 同 WriteAtomic，调用方已持有 Lock(path)。
func WriteAtomicHeld(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // rename 成功后已不存在，失败时清掉
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir 尽力把目录项落盘，Windows 不支持就跳过。
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		f.Close()
	}
}

var now = time.Now // 测试可替换

// BackupBroken 把损坏原文备份到 <name>.broken-<时间戳>，同内容已有备份就复用。
func BackupBroken(path string, data []byte) (string, error) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), base+".broken-") {
				continue
			}
			if info, err := e.Info(); err == nil && info.Size() == int64(len(data)) {
				if old, err := ReadLimited(filepath.Join(dir, e.Name()), int64(len(data))); err == nil && bytes.Equal(old, data) {
					return filepath.Join(dir, e.Name()), nil
				}
			}
		}
	}
	stamp := now().Format("20060102-150405")
	for i := 0; ; i++ {
		name := base + ".broken-" + stamp
		if i > 0 {
			name += "-" + strconv.Itoa(i)
		}
		backup := filepath.Join(dir, name)
		f, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			os.Remove(backup)
			return "", err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			os.Remove(backup)
			return "", err
		}
		if err := f.Close(); err != nil {
			os.Remove(backup)
			return "", err
		}
		return backup, nil
	}
}

// WithBrokenBackup 先备份损坏原文，再把备份位置附到原错误上。
func WithBrokenBackup(path string, data []byte, err error) error {
	backup, berr := BackupBroken(path, data)
	if berr != nil {
		return fmt.Errorf("%w（备份损坏文件失败: %v）", err, berr)
	}
	return fmt.Errorf("%w（原文件已备份到 %s）", err, backup)
}

// ReadLimited 读文件并限大小，超限报错不全量入内存。
func ReadLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("文件 %s 太大（超过 %d 字节），拒绝读取", path, limit)
	}
	return data, nil
}
