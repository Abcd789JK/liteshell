package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/text/unicode/norm"
)

// NoteFunc 续传附带提示（文件已变化从头传等），可空。
type NoteFunc func(string)

// stallTimeout 传输停滞上限：这么久没进展判定假死，失败保留 .part。
var stallTimeout = 60 * time.Second

// removeLocalFile 删本地 .part（链接/硬链接重建用），变量方便
// 测试注入删除失败（root 下靠权限模拟不出来）。
var removeLocalFile = os.Remove

// copyCtx 分块拷贝，ctx 取消即停；progress 报含续传偏移的已传/总量。
func copyCtx(ctx context.Context, dst io.Writer, src io.Reader, offset, total int64, progress Progress) error {
	return copyScope(nil, ctx, dst, src, offset, total, progress)
}

// copyScope 同 copyCtx；有 scope 时取消/停滞由 scope 关独占通道打断，
// 不关远程文件句柄（真实 SFTP File.Close 会等阻塞读写释放同一把锁）。
func copyScope(scope *transferScope, ctx context.Context, dst io.Writer, src io.Reader, offset, total int64, progress Progress) error {
	stall := stallTimeout
	if scope != nil {
		stall = scope.stall
	}
	stop := make(chan struct{})
	defer close(stop)
	var lastProgress atomic.Int64
	lastProgress.Store(time.Now().UnixNano())
	var stalled atomic.Bool
	closeBoth := func() {
		if scope != nil && scope.exclusive {
			scope.interrupt()
			return
		}
		if c, ok := src.(io.Closer); ok {
			c.Close()
		}
		if c, ok := dst.(io.Closer); ok {
			c.Close()
		}
	}
	if scope != nil {
		scope.touch()
	}
	go func() {
		tick := stall / 4
		if tick < 10*time.Millisecond {
			tick = 10 * time.Millisecond
		}
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				closeBoth()
				return
			case <-stop:
				return
			case now := <-ticker.C:
				if now.Sub(time.Unix(0, lastProgress.Load())) > stall {
					stalled.Store(true)
					closeBoth()
					return
				}
			}
		}
	}()
	stallErr := func() error {
		if stalled.Load() || (scope != nil && scope.stalled.Load()) {
			return fmt.Errorf("传输停滞超过 %s，已中止并保留已传部分，请重试", stall)
		}
		return nil
	}
	buf := make([]byte, 256<<10)
	done := offset
	last := time.Time{}
	lastDone := offset
	report := func(force bool) {
		// 时间或字节任一到阈值就报：快传输也不能整段不报进度，
		// 否则取消回调没机会在传完前触发。
		if progress != nil && (force || time.Since(last) >= 100*time.Millisecond || done-lastDone >= 1<<20) {
			last = time.Now()
			lastDone = done
			progress(done, total)
		}
	}
	report(true)
	for {
		if err := ctx.Err(); err != nil {
			report(true)
			return err
		}
		if e := stallErr(); e != nil {
			return e
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				if e := stallErr(); e != nil {
					return e
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			done += int64(n)
			lastProgress.Store(time.Now().UnixNano())
			if scope != nil {
				scope.touch()
			}
			report(false)
		}
		if rerr == io.EOF {
			report(true)
			if done != total {
				return fmt.Errorf("传输不完整：应传 %d 字节，实际 %d 字节", total, done)
			}
			return nil
		}
		if rerr != nil {
			if e := stallErr(); e != nil {
				return e
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return rerr
		}
	}
}

// resumeOffset 已传部分可续传的偏移：part 不存在或为空从 0；
// part 比源大、或源在 part 之后改过，判定变化从头传并提示。
func resumeOffset(partSize int64, partMod, srcMod time.Time, srcSize int64, note NoteFunc) int64 {
	if partSize <= 0 {
		return 0
	}
	// meta 已精确匹配（调用方保证）时不再比 part mtime：
	// 两台机器时钟偏差会让续传永远从头。只防 part 比源大。
	if partSize > srcSize {
		if note != nil {
			note("源文件已变化，已从头传输")
		}
		return 0
	}
	return partSize
}

// partMeta 记录 .part 来自哪个源文件，换源/源变化时不续传防拼错。
type partMeta struct {
	Source   string `json:"source"`             // 源路径哈希，不存明文路径
	Identity string `json:"identity,omitempty"` // 连接身份哈希，跨服务器不续传
	Size     int64  `json:"size"`
	Mod      int64  `json:"mod"` // 源 mtime，Unix 纳秒
	Prefix   string `json:"prefix,omitempty"`
}

// prefixHash 读 r 前 64KB 算哈希。
func prefixHash(r io.ReaderAt) string {
	buf := make([]byte, 64<<10)
	n, _ := r.ReadAt(buf, 0)
	if n == 0 {
		return ""
	}
	return ContentHash(buf[:n])
}

// prefixHashScope 同 prefixHash，阻塞读可被 scope 取消/停滞打断。
func prefixHashScope(scope *transferScope, r io.ReaderAt) string {
	if err := scope.check(); err != nil {
		return ""
	}
	out := prefixHash(r)
	scope.touch()
	return out
}

func metaFor(source string, info os.FileInfo) partMeta {
	return partMeta{Source: ContentHash([]byte(source)), Size: info.Size(), Mod: info.ModTime().UnixNano()}
}

// matchesIdentity 旧 meta（无身份/明文源）一律不匹配，从头传不拼接。
func (m partMeta) matchesIdentity(source string, info os.FileInfo, identity string) bool {
	return identity != "" && m.Identity == identity &&
		m.Source == ContentHash([]byte(source)) &&
		m.Size == info.Size() && m.Mod == info.ModTime().UnixNano()
}

// hashRangeScope 分块哈希，每块查取消/停滞并报活动；
// 远程 ReadAt 阻塞时由 scope 关独占通道打断。
func hashRangeScope(scope *transferScope, r io.ReaderAt, n int64) (string, error) {
	h := sha256.New()
	buf := make([]byte, 256<<10)
	for off := int64(0); off < n; {
		if err := scope.check(); err != nil {
			return "", err
		}
		want := int64(len(buf))
		if remain := n - off; remain < want {
			want = remain
		}
		m, err := r.ReadAt(buf[:want], off)
		if m > 0 {
			h.Write(buf[:m])
			off += int64(m)
			scope.touch()
		}
		if err != nil {
			if err == io.EOF && off >= n {
				break
			}
			if cerr := scope.check(); cerr != nil {
				return "", cerr
			}
			return "", err
		}
		if m == 0 {
			return "", io.ErrUnexpectedEOF
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// partMatchesSource 已传 [0,offset) 与源一致才续传，查不清从头。
// 取消/停滞单独返回错误，不当成不一致从头传。
// 结论（全量哈希）：续传前把已传部分整段哈希比对，大文件续传
// 要先读一遍已传字节，成本真实存在；但抽样/只比前缀会让中间
// 损坏或被换的 .part 拼出坏文件且无从发现。分块哈希每块
// touch 活动、可取消，不会被停滞看门狗误杀，故保留全量。
func partMatchesSource(scope *transferScope, src, part io.ReaderAt, offset int64, note NoteFunc) (bool, error) {
	if offset <= 0 {
		return true, nil
	}
	sh, serr := hashRangeScope(scope, src, offset)
	if serr != nil {
		if cerr := scope.check(); cerr != nil {
			return false, cerr
		}
	}
	ph, perr := hashRangeScope(scope, part, offset)
	if perr != nil {
		if cerr := scope.check(); cerr != nil {
			return false, cerr
		}
	}
	if serr != nil || perr != nil || sh != ph {
		if note != nil {
			note("已传部分与源不一致，已从头传输")
		}
		return false, nil
	}
	return true, nil
}

func readLocalMeta(part string) (partMeta, bool) {
	f, err := os.Open(part + ".meta")
	if err != nil {
		return partMeta{}, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return partMeta{}, false
	}
	var m partMeta
	if json.Unmarshal(data, &m) != nil {
		return partMeta{}, false
	}
	return m, true
}

// writeLocalMeta 原子写 meta（临时文件改名），写失败返回错误中止传输：
// meta 与 .part 不一致会造成错误续传拼接，不能忽略。
func writeLocalMeta(part string, m partMeta) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(part), filepath.Base(part)+".meta.tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, part+".meta")
}

func (c *Client) readRemoteMeta(part string) (partMeta, bool) {
	f, err := c.c.Open(part + ".meta")
	if err != nil {
		return partMeta{}, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return partMeta{}, false
	}
	var m partMeta
	if json.Unmarshal(data, &m) != nil {
		return partMeta{}, false
	}
	return m, true
}

func (c *Client) writeRemoteMeta(part string, m partMeta) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmp := part + ".meta.tmp-" + hex.EncodeToString(suffix[:])
	f, err := c.c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer c.c.Remove(tmp)
	if err := c.c.Chmod(tmp, 0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_, statErr := c.c.Lstat(part + ".meta")
	return renameReplace(c.c, tmp, part+".meta", statErr == nil)
}

// 同一目标及嵌套目标的 .part/.meta 只能一个传输在写。锁按
// 服务器身份/本地命名空间加规范路径判祖先关系，目录传输与
// 嵌套单文件互斥；同一传输内部重入不自锁。
type pathLockEntry struct {
	owner uint64
	ns    string
	paths []string
}

var partLocks = struct {
	mu      sync.Mutex
	held    []*pathLockEntry
	waiters []*pathLockEntry
	changed chan struct{}
}{changed: make(chan struct{})}

func lockPaths(ctx context.Context, owner uint64, ns string, paths []string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entry := &pathLockEntry{owner: owner, ns: ns, paths: append([]string(nil), paths...)}
	partLocks.mu.Lock()
	partLocks.waiters = append(partLocks.waiters, entry)
	for {
		if err := ctx.Err(); err != nil {
			removePathLock(&partLocks.waiters, entry)
			broadcastPathLocksLocked()
			partLocks.mu.Unlock()
			return nil, err
		}
		if !pathLockConflictLocked(entry) {
			removePathLock(&partLocks.waiters, entry)
			partLocks.held = append(partLocks.held, entry)
			partLocks.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					partLocks.mu.Lock()
					removePathLock(&partLocks.held, entry)
					broadcastPathLocksLocked()
					partLocks.mu.Unlock()
				})
			}, nil
		}
		changed := partLocks.changed
		partLocks.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		partLocks.mu.Lock()
	}
}

func broadcastPathLocksLocked() {
	close(partLocks.changed)
	partLocks.changed = make(chan struct{})
}

func removePathLock(list *[]*pathLockEntry, entry *pathLockEntry) {
	for i, e := range *list {
		if e == entry {
			*list = append((*list)[:i], (*list)[i+1:]...)
			return
		}
	}
}

func pathLockConflictLocked(entry *pathLockEntry) bool {
	for _, other := range partLocks.held {
		if pathLockEntriesConflict(entry, other) {
			return true
		}
	}
	// 只让排在前面的等待者挡路，避免后来的嵌套目标插队饿死先行者。
	for _, other := range partLocks.waiters {
		if other == entry {
			break
		}
		if pathLockEntriesConflict(entry, other) {
			return true
		}
	}
	return false
}

func pathLockEntriesConflict(a, b *pathLockEntry) bool {
	if a.owner == b.owner || a.ns != b.ns {
		return false
	}
	for _, pa := range a.paths {
		for _, pb := range b.paths {
			if pathsOverlap(pa, pb) {
				return true
			}
		}
	}
	return false
}

func pathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(a, "/")
	b = strings.TrimSuffix(b, "/")
	if a == "" {
		a = "/"
	}
	if b == "" {
		b = "/"
	}
	// 根与一切绝对路径重叠（"/"+"/" 拼不出前缀，单独判）。
	if a == "/" || b == "/" {
		return strings.HasPrefix(a, "/") && strings.HasPrefix(b, "/")
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// maxSegmentBytes 单段名上限（主流文件系统 NAME_MAX，按字节计）。
const maxSegmentBytes = 255

// checkSegmentName 段名加后缀后超上限就拒绝：.part/.part.meta
// 后缀把本来合法的长名顶过 255 时，传一半才 ENAMETOOLONG，
// 预检整单拒绝并说清改短名字。
func checkSegmentName(name, suffix string) error {
	if len(name)+len(suffix) > maxSegmentBytes {
		return fmt.Errorf("名字太长：%q 加上 %s 后缀超过 %d 字节上限，改短名字后再传",
			name, suffix, maxSegmentBytes)
	}
	return nil
}

// checkSegments 查相对路径每一段（/ 与 \ 都算分隔）；文件末段
// 按 .part.meta 后缀算（比 .part 还长 5 字节，只查 .part 会在
// 写 meta 时才失败，那时 .part 已被截断）。
func checkSegments(rel string, isFile bool) error {
	parts := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' })
	for i, part := range parts {
		suffix := ""
		if isFile && i == len(parts)-1 {
			suffix = ".part.meta"
		}
		if err := checkSegmentName(part, suffix); err != nil {
			return err
		}
	}
	return nil
}

// permOrDefault 权限位为 0（服务器不给）时用 0644，不把文件改成不可读。
func permOrDefault(m os.FileMode) os.FileMode {
	if p := m.Perm(); p != 0 {
		return p
	}
	return 0o600
}

// downKey 下载锁键：同一目标的不同路径写法算同一把锁。
// Windows 路径不分大小写、两种斜杠都认，弹窗选的与默认目录拼的
// 可能写法不同，不归一就会绕过串行保护、共写同一 .part。
// darwin 的 APFS 默认大小写与 Unicode 规范化都不敏感，同样归一。
func downKey(local string) string { return downKeyFor(runtime.GOOS, local) }

// downKeyFor 同 downKey，GOOS 做参数方便在 Linux 上测 Windows 分支。
// Windows 归一不用 filepath（在非 Windows 上不认反斜杠）：
// 统一成正斜杠后 path.Clean，再小写换回反斜杠；UNC 前缀单独保留。
func downKeyFor(goos, local string) string {
	if goos == "darwin" {
		return "down:" + norm.NFC.String(strings.ToLower(filepath.Clean(local)))
	}
	if goos != "windows" {
		return "down:" + filepath.Clean(local)
	}
	key := strings.ReplaceAll(local, `\`, "/")
	// 根单独保留再 Clean 其余：path.Clean 会让 .. 越过盘符/UNC 共享名。
	root, rest := "", key
	switch {
	case strings.HasPrefix(key, "//"): // UNC \\server\share\...
		parts := strings.SplitN(strings.TrimLeft(key, "/"), "/", 3)
		if len(parts) >= 2 {
			root, rest = `\\`+parts[0]+`\`+parts[1], "/"
			if len(parts) == 3 {
				rest += parts[2]
			}
		}
	case len(key) >= 3 && key[1] == ':' && key[2] == '/': // 盘符绝对路径 C:/...
		root, rest = key[:2], key[2:]
	}
	if root != "" {
		rest = path.Clean(rest)
		if rest == "/" {
			rest = `\`
		} else {
			rest = strings.ReplaceAll(rest, "/", `\`)
		}
		return "down:" + strings.ToLower(root+rest)
	}
	key = strings.ToLower(strings.ReplaceAll(path.Clean(key), "/", `\`))
	return "down:" + key
}

// downLockPath 下载锁用的规范本地路径（正斜杠）。
func downLockPath(local string) string {
	return strings.ReplaceAll(strings.TrimPrefix(downKey(local), "down:"), `\`, "/")
}

type renamer interface {
	PosixRename(old, new string) error
	Rename(old, new string) error
	Remove(path string) error
}

// renameReplace 把临时文件改名覆盖目标。优先 POSIX rename；不支持时
// 先把原文件移去随机备份名再替换，失败恢复原文件并保留临时文件，
// 绝不先删原文件、失败又删新内容。exists 为调用方先前查到的目标
// 是否存在，回退路径动手前会 Lstat 复查（exists 可能已过期：目标
// 刚被建出来时按「不存在」直接 Rename 会覆盖它，刚被删时按
// 「存在」走备份会白失败）。目标是目录/特殊文件直接拒绝，不把
// 目录移走替换。复查与改名之间仍有 TOCTOU 窗口，SFTP 无
// renameat2/RENAME_EXCHANGE 原子手段，只能压到最小。
func renameReplace(r renamer, tmp, remote string, exists bool) error {
	lr, hasLstat := r.(interface {
		Lstat(string) (os.FileInfo, error)
	})
	// checkTarget 复查目标现状：(是否存在, 错误)。查不清（非
	// 不存在类错误）返回错误拒绝动手，不赌。
	checkTarget := func() (bool, error) {
		if !hasLstat {
			return exists, nil
		}
		info, err := lr.Lstat(remote)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, fmt.Errorf("检查目标 %s 失败，拒绝替换，新内容保留在 %s：%w", remote, tmp, err)
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return true, fmt.Errorf("%s 不是普通文件，拒绝覆盖替换", remote)
		}
		return true, nil
	}
	if exists {
		if _, err := checkTarget(); err != nil {
			return err
		}
	}
	if err := r.PosixRename(tmp, remote); err == nil {
		return nil
	}
	// 回退前复查：以此刻现状为准，不用调用方的旧 exists。
	nowExists, err := checkTarget()
	if err != nil {
		return err
	}
	exists = nowExists
	if !exists {
		if err := r.Rename(tmp, remote); err != nil {
			return fmt.Errorf("改名失败，新内容保留在 %s：%w", tmp, err)
		}
		return nil
	}
	backup := ""
	for try := 0; try < 10; try++ {
		var suffix [6]byte
		_, _ = rand.Read(suffix[:])
		cand := tmp + "." + hex.EncodeToString(suffix[:]) + ".bak"
		if hasLstat {
			if _, err := lr.Lstat(cand); err == nil {
				continue // 备份名已被占，换一个不覆盖
			} else if !errors.Is(err, os.ErrNotExist) {
				continue // 查不清占没占也不用，Rename 可能覆盖它
			}
		}
		backup = cand
		break
	}
	if backup == "" {
		return fmt.Errorf("替换失败，找不到空闲备份名，新内容保留在 %s", tmp)
	}
	if err := r.Rename(remote, backup); err != nil {
		return fmt.Errorf("替换失败，原文件未动，新内容保留在 %s：%w", tmp, err)
	}
	if err := r.Rename(tmp, remote); err != nil {
		if rerr := r.Rename(backup, remote); rerr != nil {
			return fmt.Errorf("替换失败且原文件恢复失败，原文件在 %s，新内容在 %s：%w", backup, tmp, err)
		}
		return fmt.Errorf("替换失败，原文件已恢复，新内容保留在 %s：%w", tmp, err)
	}
	if err := r.Remove(backup); err != nil {
		return fmt.Errorf("已替换成功，但旧文件备份 %s 没删掉，请手动删：%w", backup, err)
	}
	return nil
}

// UploadCtx 上传到远程 .part 临时文件，支持取消与断点续传，完成改名覆盖目标。
// 取消/失败保留 .part，重试时从已传偏移继续；本地文件改过则从头传。
func (c *Client) UploadCtx(ctx context.Context, local, remote string, progress Progress, note NoteFunc) error {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return err
	}
	defer scope.close()
	err = scope.client.uploadCtx(scope, local, remote, progress, note)
	c.Invalidate(Parent(remote))
	return scope.mapErr(err)
}

func (c *Client) uploadCtx(scope *transferScope, local, remote string, progress Progress, note NoteFunc) error {
	if err := checkSegmentName(path.Base(remote), ".part.meta"); err != nil {
		return err
	}
	release, err := scope.lockFile("up:"+scope.lockID, scope.remoteLockPath(remote))
	if err != nil {
		return err
	}
	defer release()
	// Open 前 Lstat 拒绝 FIFO/设备（Open FIFO 会阻塞且 ctx 打不断）；
	// 链接指向普通文件放行。
	if li, err := os.Stat(local); err != nil {
		return err
	} else if !li.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件，拒绝上传", local)
	}
	src, err := os.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()
	defer scope.addLocalCloser(src)()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件，拒绝上传", local)
	}
	// 目标是目录/特殊文件早拒绝，不传完才发现要移走目录。
	if ti, err := c.c.Lstat(remote); err == nil &&
		!ti.Mode().IsRegular() && ti.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("远程 %s 不是普通文件，拒绝覆盖", remote)
	}
	if err := scope.check(); err != nil {
		return err
	}
	scope.touch()
	part := remote + ".part"
	srcPrefix := prefixHashScope(scope, src)
	if err := scope.check(); err != nil {
		return err
	}
	var offset int64
	if pi, err := c.c.Lstat(part); err == nil && pi.Mode().IsRegular() && pi.Size() > 0 {
		if m, ok := c.readRemoteMeta(part); ok && m.matchesIdentity(local, info, c.identity) {
			offset = resumeOffset(pi.Size(), pi.ModTime(), info.ModTime(), info.Size(), note)
			if offset > 0 {
				if pf, err := c.c.Open(part); err == nil {
					match, merr := partMatchesSource(scope, src, pf, offset, note)
					pf.Close()
					if merr != nil {
						return merr
					}
					if !match {
						offset = 0
					}
				} else {
					if cerr := scope.check(); cerr != nil {
						return cerr
					}
					offset = 0
				}
			}
		} else if note != nil {
			note("源文件已变化，已从头传输")
		}
	}
	// .part 是预置符号链接时先删链接本身，不跟随截断链接目标；
	// 是目录/特殊文件报错不碰。
	partExists := false
	if li, err := c.c.Lstat(part); err == nil {
		partExists = true
		if li.Mode()&os.ModeSymlink != 0 {
			if err := c.c.Remove(part); err != nil {
				return fmt.Errorf("远程 %s 是符号链接且删除失败，拒绝跟随写入：%w", part, err)
			}
			offset = 0
			partExists = false
		} else if !li.Mode().IsRegular() {
			return fmt.Errorf("远程 %s 不是普通文件，拒绝写入", part)
		}
	}
	flag := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		// 从头传先删旧 .part 再 O_EXCL 新建，不 O_TRUNC 原地截断：
		// 旧 .part 若是硬链接，截断会连带毁掉另一个名字的文件；
		// 删后重建只动这个目录项。删除失败拒绝，不退回截断。
		if partExists {
			if err := c.c.Remove(part); err != nil {
				return fmt.Errorf("删除旧的远程 %s 失败，拒绝原地截断写入：%w", part, err)
			}
		}
		flag |= os.O_EXCL
	}
	if err := scope.check(); err != nil {
		return err
	}
	dst, err := c.c.OpenFile(part, flag)
	if err != nil {
		return err
	}
	scope.touch()
	// .part 立即收紧 0600 再写（已有 part 续传也先收紧）。
	if err := c.c.Chmod(part, 0o600); err != nil {
		dst.Close()
		return fmt.Errorf("收紧远程临时文件权限失败，已中止传输：%w", err)
	}
	// 先把旧 .part 删掉重建成空文件再写 meta：崩溃窗口里 meta
	// 已换新、part 还是旧源内容时，重试会把新源后半拼到旧源前半。
	meta := metaFor(local, info)
	meta.Identity = c.identity
	meta.Prefix = srcPrefix
	if err := scope.check(); err != nil {
		dst.Close()
		return err
	}
	if err := c.writeRemoteMeta(part, meta); err != nil {
		dst.Close()
		return fmt.Errorf("写续传记录失败，已中止传输：%w", err)
	}
	scope.touch()
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			dst.Close()
			return err
		}
		if _, err := dst.Seek(offset, io.SeekStart); err != nil {
			dst.Close()
			return err
		}
	}
	if err := scope.check(); err != nil {
		dst.Close()
		return err
	}
	err = copyScope(scope, scope.ctx, dst, src, offset, info.Size(), progress)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err // .part 保留续传
	}
	if err := scope.check(); err != nil {
		return err
	}
	// 结束复查源没变：变了保留 .part 报错不覆盖。
	if ni, err := src.Stat(); err != nil || ni.Size() != info.Size() || !ni.ModTime().Equal(info.ModTime()) ||
		prefixHashScope(scope, src) != srcPrefix {
		return fmt.Errorf("传输期间源文件发生变化，已保留已传部分，请重试")
	}
	if err := scope.check(); err != nil {
		return err
	}
	// 改名前校验 .part 大小：传输中被外部截断/追加过就别改名
	// 覆盖目标，保留 .part 报错重试。
	if pi, err := c.c.Lstat(part); err != nil || !pi.Mode().IsRegular() || pi.Size() != info.Size() {
		return fmt.Errorf("已传部分大小不对（应 %d 字节），已保留 %s，请重试", info.Size(), part)
	}
	scope.touch()
	// 套回本地权限位再改名，chmod 失败中止不覆盖。
	if err := c.c.Chmod(part, permOrDefault(info.Mode())); err != nil {
		return fmt.Errorf("设置远程文件权限失败，已中止覆盖：%w", err)
	}
	if err := scope.check(); err != nil {
		return err
	}
	// 改名覆盖：POSIX rename 优先，不支持时备份替换、失败恢复。
	_, statErr := c.c.Lstat(remote)
	if err := scope.check(); err != nil {
		return err
	}
	if err := renameReplace(c.c, part, remote, statErr == nil); err != nil {
		return err
	}
	_ = c.c.Remove(part + ".meta")
	c.Invalidate(Parent(remote))
	return nil
}

// DownloadCtx 下载到本地 .part 临时文件，支持取消与断点续传，完成改名覆盖目标。
func (c *Client) DownloadCtx(ctx context.Context, remote, local string, progress Progress, note NoteFunc) error {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return err
	}
	defer scope.close()
	return scope.mapErr(scope.client.downloadCtx(scope, remote, local, progress, note))
}

func (c *Client) downloadCtx(scope *transferScope, remote, local string, progress Progress, note NoteFunc) error {
	if err := checkSegmentName(filepath.Base(local), ".part.meta"); err != nil {
		return err
	}
	release, err := scope.lockFile("down", localLockPath(local))
	if err != nil {
		return err
	}
	defer release()
	// 先 Stat 判普通文件再 Open，/dev/zero 这类不打开不写满磁盘。
	info, err := c.c.Stat(remote)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("远程 %s 不是普通文件，拒绝下载", remote)
	}
	if ti, err := os.Lstat(local); err == nil &&
		!ti.Mode().IsRegular() && ti.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("本地 %s 不是普通文件，拒绝覆盖", local)
	}
	if err := scope.check(); err != nil {
		return err
	}
	src, err := c.c.Open(remote)
	if err != nil {
		return err
	}
	defer src.Close()
	scope.touch()
	if fi, err := src.Stat(); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("远程 %s 不是普通文件，拒绝下载", remote)
	} else {
		info = fi
	}
	part := local + ".part"
	srcPrefix := prefixHashScope(scope, src)
	if err := scope.check(); err != nil {
		return err
	}
	var offset int64
	if pi, err := os.Lstat(part); err == nil && pi.Mode().IsRegular() && pi.Size() > 0 {
		if m, ok := readLocalMeta(part); ok && m.matchesIdentity(remote, info, c.identity) {
			offset = resumeOffset(pi.Size(), pi.ModTime(), info.ModTime(), info.Size(), note)
			if offset > 0 {
				if pf, err := os.Open(part); err == nil {
					defer scope.addLocalCloser(pf)()
					match, merr := partMatchesSource(scope, src, pf, offset, note)
					pf.Close()
					if merr != nil {
						return merr
					}
					if !match {
						offset = 0
					}
				} else {
					offset = 0
				}
			}
		} else if note != nil {
			note("源文件已变化，已从头传输")
		}
	}
	if li, err := os.Lstat(part); err == nil {
		if li.Mode()&os.ModeSymlink != 0 {
			// 删不掉就拒绝：忽略失败会跟随链接截断/写入目标文件。
			if err := removeLocalFile(part); err != nil {
				return fmt.Errorf("本地 %s 是符号链接且删除失败，拒绝跟随写入：%w", part, err)
			}
			offset = 0
		} else if !li.Mode().IsRegular() {
			return fmt.Errorf("本地 %s 不是普通文件，拒绝写入", part)
		} else if nlink, ok := hardLinkCount(li); ok && nlink > 1 {
			// .part 是硬链接：原地截断/续写会连带改掉另一个名字
			// 的文件。删掉这个目录项重建（另一名字内容不动），
			// 从头传；删不掉拒绝。Windows 无 nlink 概念，跳过。
			if err := removeLocalFile(part); err != nil {
				return fmt.Errorf("本地 %s 是硬链接且删除失败，拒绝原地写入：%w", part, err)
			}
			if offset > 0 && note != nil {
				note("已传部分是硬链接，已从头传输")
			}
			offset = 0
		}
	}
	flag := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flag |= os.O_TRUNC
	}
	if err := scope.check(); err != nil {
		return err
	}
	dst, err := os.OpenFile(part, flag, 0o600)
	if err != nil {
		return err
	}
	defer scope.addLocalCloser(dst)()
	if err := dst.Chmod(0o600); err != nil { // 已有 part 权限可能宽，先收紧
		dst.Close()
		return fmt.Errorf("收紧本地临时文件权限失败，已中止传输：%w", err)
	}
	meta := metaFor(remote, info)
	meta.Identity = c.identity
	meta.Prefix = srcPrefix
	if err := scope.check(); err != nil {
		dst.Close()
		return err
	}
	if err := writeLocalMeta(part, meta); err != nil {
		dst.Close()
		return fmt.Errorf("写续传记录失败，已中止传输：%w", err)
	}
	scope.touch()
	if offset > 0 {
		if _, err := src.Seek(offset, io.SeekStart); err != nil {
			dst.Close()
			return err
		}
		if _, err := dst.Seek(offset, io.SeekStart); err != nil {
			dst.Close()
			return err
		}
	}
	if err := scope.check(); err != nil {
		dst.Close()
		return err
	}
	err = copyScope(scope, scope.ctx, dst, src, offset, info.Size(), progress)
	if err == nil {
		if cerr := scope.check(); cerr != nil {
			err = cerr
		} else {
			err = dst.Sync() // rename 前落盘，断电不留零长度目标
		}
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := scope.check(); err != nil {
		return err
	}
	// 结束复查源没变（含前缀哈希，与上传侧一致）：只比大小/mtime
	// 挡不住同大小同 mtime 的内容替换，拼出的文件会是新旧混合。
	if ni, err := src.Stat(); err != nil || ni.Size() != info.Size() || !ni.ModTime().Equal(info.ModTime()) ||
		prefixHashScope(scope, src) != srcPrefix {
		return fmt.Errorf("传输期间源文件发生变化，已保留已传部分，请重试")
	}
	if err := scope.check(); err != nil {
		return err
	}
	// 改名前校验 .part 大小：被外部截断/追加过就别改名覆盖。
	if pi, err := os.Lstat(part); err != nil || !pi.Mode().IsRegular() || pi.Size() != info.Size() {
		return fmt.Errorf("已传部分大小不对（应 %d 字节），已保留 %s，请重试", info.Size(), part)
	}
	// 套回远程权限位再改名（.part 先以 0600 建，敏感文件不放宽）。
	if err := os.Chmod(part, permOrDefault(info.Mode())); err != nil {
		return fmt.Errorf("设置本地文件权限失败，已中止覆盖：%w", err)
	}
	if err := scope.check(); err != nil {
		return err
	}
	if err := os.Rename(part, local); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(local)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	_ = os.Remove(part + ".meta")
	return nil
}

// UploadDirCtx 递归上传，ctx 取消即停；每个文件走 .part 续传。
func (c *Client) UploadDirCtx(ctx context.Context, local, remoteBase string, progress DirProgress, note NoteFunc) error {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return err
	}
	defer scope.close()
	release, err := scope.lockTree("up:"+scope.lockID, scope.remoteLockPath(RemoteTarget(remoteBase, local, local)))
	if err != nil {
		return scope.mapErr(err)
	}
	defer release()
	err = scope.client.uploadDir(scope, local, remoteBase, progress, note)
	c.invalidateTree(remoteBase)
	return scope.mapErr(err)
}

// DownloadDirCtx 递归下载，ctx 取消即停；每个文件走 .part 续传。
func (c *Client) DownloadDirCtx(ctx context.Context, remote, localBase string, progress DirProgress, note NoteFunc) error {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return err
	}
	defer scope.close()
	release, err := scope.lockTree("down", localLockPath(LocalTarget(localBase, remote, remote)))
	if err != nil {
		return scope.mapErr(err)
	}
	defer release()
	return scope.mapErr(scope.client.downloadDir(scope, remote, localBase, progress, note))
}
