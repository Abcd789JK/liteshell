package files

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// NoteFunc 续传附带提示（文件已变化从头传等），可空。
type NoteFunc func(string)

// copyCtx 分块拷贝，ctx 取消即停；progress 报含续传偏移的已传/总量。
func copyCtx(ctx context.Context, dst io.Writer, src io.Reader, offset, total int64, progress Progress) error {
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
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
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
	if partSize > srcSize || srcMod.After(partMod) {
		if note != nil {
			note("源文件已变化，已从头传输")
		}
		return 0
	}
	return partSize
}

// partMeta 记录 .part 来自哪个源文件，换源/源变化时不续传防拼错。
type partMeta struct {
	Source string `json:"source"`
	Size   int64  `json:"size"`
	Mod    int64  `json:"mod"` // 源 mtime，Unix 纳秒
}

func metaFor(source string, info os.FileInfo) partMeta {
	return partMeta{Source: source, Size: info.Size(), Mod: info.ModTime().UnixNano()}
}

func (m partMeta) matches(source string, info os.FileInfo) bool {
	return m == metaFor(source, info)
}

func readLocalMeta(part string) (partMeta, bool) {
	data, err := os.ReadFile(part + ".meta")
	if err != nil {
		return partMeta{}, false
	}
	var m partMeta
	if json.Unmarshal(data, &m) != nil {
		return partMeta{}, false
	}
	return m, true
}

func writeLocalMeta(part string, m partMeta) {
	data, _ := json.Marshal(m)
	_ = os.WriteFile(part+".meta", data, 0o600)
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

func (c *Client) writeRemoteMeta(part string, m partMeta) {
	data, _ := json.Marshal(m)
	f, err := c.c.Create(part + ".meta")
	if err != nil {
		return
	}
	_, _ = f.Write(data)
	_ = f.Close()
}

// 同一目标的 .part/.meta 只能一个传输在写：重复下载/上传同一目标、
// 连点重试时第二个排队等，等待中取消直接退出，不碰 .part。
var partLocks = struct {
	mu sync.Mutex
	m  map[string]*partLock
}{m: map[string]*partLock{}}

type partLock struct {
	sem  chan struct{}
	refs int
}

func lockPartTarget(ctx context.Context, key string) (func(), error) {
	partLocks.mu.Lock()
	l, ok := partLocks.m[key]
	if !ok {
		l = &partLock{sem: make(chan struct{}, 1)}
		partLocks.m[key] = l
	}
	l.refs++
	partLocks.mu.Unlock()
	release := func() {
		<-l.sem
		partLocks.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(partLocks.m, key)
		}
		partLocks.mu.Unlock()
	}
	select {
	case l.sem <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		partLocks.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(partLocks.m, key)
		}
		partLocks.mu.Unlock()
		return nil, ctx.Err()
	}
}

// downKey 下载锁键：同一目标的不同路径写法算同一把锁。
// Windows 路径不分大小写、两种斜杠都认，弹窗选的与默认目录拼的
// 可能写法不同，不归一就会绕过串行保护、共写同一 .part。
func downKey(local string) string {
	key := filepath.Clean(local)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(strings.ReplaceAll(key, "/", `\`))
	}
	return "down:" + key
}

type renamer interface {
	PosixRename(old, new string) error
	Rename(old, new string) error
	Remove(path string) error
}

// renameReplace 把临时文件改名覆盖目标。优先 POSIX rename；不支持时
// 先把原文件移去备份再替换，失败恢复原文件并保留临时文件，
// 绝不先删原文件、失败又删新内容。exists 为目标当前是否存在。
func renameReplace(r renamer, tmp, remote string, exists bool) error {
	if err := r.PosixRename(tmp, remote); err == nil {
		return nil
	}
	if !exists {
		if err := r.Rename(tmp, remote); err != nil {
			return fmt.Errorf("改名失败，新内容保留在 %s：%w", tmp, err)
		}
		return nil
	}
	backup := tmp + ".bak"
	if err := r.Rename(remote, backup); err != nil {
		return fmt.Errorf("替换失败，原文件未动，新内容保留在 %s：%w", tmp, err)
	}
	if err := r.Rename(tmp, remote); err != nil {
		if rerr := r.Rename(backup, remote); rerr != nil {
			return fmt.Errorf("替换失败且原文件恢复失败，原文件在 %s，新内容在 %s：%w", backup, tmp, err)
		}
		return fmt.Errorf("替换失败，原文件已恢复，新内容保留在 %s：%w", tmp, err)
	}
	_ = r.Remove(backup)
	return nil
}

// UploadCtx 上传到远程 .part 临时文件，支持取消与断点续传，完成改名覆盖目标。
// 取消/失败保留 .part，重试时从已传偏移继续；本地文件改过则从头传。
func (c *Client) UploadCtx(ctx context.Context, local, remote string, progress Progress, note NoteFunc) error {
	release, err := lockPartTarget(ctx, fmt.Sprintf("up:%p:%s", c.c, remote))
	if err != nil {
		return err
	}
	defer release()
	src, err := os.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	part := remote + ".part"
	var offset int64
	if pi, err := c.c.Stat(part); err == nil && pi.Size() > 0 {
		if m, ok := c.readRemoteMeta(part); ok && m.matches(local, info) {
			offset = resumeOffset(pi.Size(), pi.ModTime(), info.ModTime(), info.Size(), note)
		} else if note != nil {
			note("源文件已变化，已从头传输")
		}
	}
	c.writeRemoteMeta(part, metaFor(local, info))
	flag := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flag |= os.O_TRUNC
	}
	dst, err := c.c.OpenFile(part, flag)
	if err != nil {
		return err
	}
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
	err = copyCtx(ctx, dst, src, offset, info.Size(), progress)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err // .part 保留续传
	}
	// 改名覆盖：POSIX rename 优先，不支持时备份替换、失败恢复。
	_, statErr := c.c.Stat(remote)
	if err := renameReplace(c.c, part, remote, statErr == nil); err != nil {
		return err
	}
	_ = c.c.Remove(part + ".meta")
	c.Invalidate(Parent(remote))
	return nil
}

// DownloadCtx 下载到本地 .part 临时文件，支持取消与断点续传，完成改名覆盖目标。
func (c *Client) DownloadCtx(ctx context.Context, remote, local string, progress Progress, note NoteFunc) error {
	release, err := lockPartTarget(ctx, downKey(local))
	if err != nil {
		return err
	}
	defer release()
	src, err := c.c.Open(remote)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	part := local + ".part"
	var offset int64
	if pi, err := os.Stat(part); err == nil && pi.Size() > 0 {
		if m, ok := readLocalMeta(part); ok && m.matches(remote, info) {
			offset = resumeOffset(pi.Size(), pi.ModTime(), info.ModTime(), info.Size(), note)
		} else if note != nil {
			note("源文件已变化，已从头传输")
		}
	}
	writeLocalMeta(part, metaFor(remote, info))
	flag := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flag |= os.O_TRUNC
	}
	dst, err := os.OpenFile(part, flag, 0o644)
	if err != nil {
		return err
	}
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
	err = copyCtx(ctx, dst, src, offset, info.Size(), progress)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(part, local); err != nil {
		return err
	}
	_ = os.Remove(part + ".meta")
	return nil
}

// UploadDirCtx 递归上传，ctx 取消即停；每个文件走 .part 续传。
func (c *Client) UploadDirCtx(ctx context.Context, local, remoteBase string, progress DirProgress, note NoteFunc) error {
	return c.uploadDir(ctx, local, remoteBase, progress, note)
}

// DownloadDirCtx 递归下载，ctx 取消即停；每个文件走 .part 续传。
func (c *Client) DownloadDirCtx(ctx context.Context, remote, localBase string, progress DirProgress, note NoteFunc) error {
	return c.downloadDir(ctx, remote, localBase, progress, note)
}
