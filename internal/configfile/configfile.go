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

// Strip 去掉 Extra 里指定字段（不分大小写），如密码类字段不回写。
func (e Extra) Strip(keys ...string) Extra {
	if e == "" {
		return e
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e), &fields); err != nil {
		return e
	}
	drop := map[string]bool{}
	for _, k := range keys {
		drop[strings.ToLower(k)] = true
	}
	var stripValue func(raw json.RawMessage) json.RawMessage
	stripValue = func(raw json.RawMessage) json.RawMessage {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			for k, v := range obj {
				if drop[strings.ToLower(k)] {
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
		if drop[strings.ToLower(k)] {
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
// 视为上个进程崩了留下的，清掉重试。返回解锁函数。
func Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lockPath := path + ".lock"
	var tokenB [8]byte
	_, _ = rand.Read(tokenB[:])
	token := hex.EncodeToString(tokenB[:])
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
				// 只删自己那把锁，防误删别人刚拿到的。
				if data, err := os.ReadFile(lockPath); err == nil && string(data) == token {
					_ = os.Remove(lockPath)
				}
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if fi, serr := os.Stat(lockPath); serr == nil &&
			time.Since(fi.ModTime()) > 30*time.Second {
			_ = os.Remove(lockPath) // 陈旧锁，崩溃残留
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s 正被另一个 LiteShell 实例占用，稍后再试", filepath.Base(path))
		}
		time.Sleep(50 * time.Millisecond)
	}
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
