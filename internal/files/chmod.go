package files

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// PermBits 从 os.FileMode 取权限位（含 setuid/setgid/sticky），0–07777。
func PermBits(m os.FileMode) uint32 {
	p := uint32(m.Perm())
	if m&os.ModeSetuid != 0 {
		p |= 0o4000
	}
	if m&os.ModeSetgid != 0 {
		p |= 0o2000
	}
	if m&os.ModeSticky != 0 {
		p |= 0o1000
	}
	return p
}

// ModeFromPerm 权限位（0–07777）转 os.FileMode，特殊位不丢。
func ModeFromPerm(p uint32) os.FileMode {
	m := os.FileMode(p & 0o777)
	if p&0o4000 != 0 {
		m |= os.ModeSetuid
	}
	if p&0o2000 != 0 {
		m |= os.ModeSetgid
	}
	if p&0o1000 != 0 {
		m |= os.ModeSticky
	}
	return m
}

// ParseOctal 解析八进制权限，如 "755"、"4755"、"0644"。
func ParseOctal(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if len(s) < 3 || len(s) > 4 {
		return 0, fmt.Errorf("权限要是 3–4 位八进制数字，如 755")
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o7777 {
		return 0, fmt.Errorf("权限要是 3–4 位八进制数字，如 755")
	}
	return uint32(v), nil
}

// FormatOctal 权限位转八进制文本：无特殊位三位，有特殊位四位。
func FormatOctal(p uint32) string {
	if p > 0o777 {
		return fmt.Sprintf("%04o", p)
	}
	return fmt.Sprintf("%03o", p)
}

// Chmod 改单个远程路径权限（perm 0–07777，含特殊位）。
// 符号链接拒绝：SFTP chmod 跟随链接会改到目标文件。
// Lstat 出错也拒绝（fail-closed）：查不清是不是链接时不能赌，
// 权限/网络错误当「不是链接」会把 chmod 打到链接目标上。
func (c *Client) Chmod(p string, perm uint32) error {
	li, err := c.c.Lstat(p)
	if err != nil {
		return fmt.Errorf("检查 %s 失败，拒绝改权限：%w", p, err)
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s 是符号链接，改权限会改到链接目标，已拒绝", p)
	}
	err = c.c.Chmod(p, ModeFromPerm(perm))
	c.Invalidate(Parent(p))
	return err
}

// collectRecursiveCtx 收集 root 及全部子项路径（目录在前、子项在后）；
// 符号链接不跟进（只收它本身，递归时跳过改权限，免得改到目标）。
// modes 记每项原权限位，递归时保留各自特殊位。
func (c *Client) collectRecursiveCtx(scope *transferScope, root string) (paths []string, links map[string]bool, modes map[string]uint32, err error) {
	ctx := scope.ctx
	links = map[string]bool{}
	modes = map[string]uint32{}
	var walk func(dir string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := c.ListFresh(dir) // 递归计数/改权限要真数，不吃缓存
		if err != nil {
			return err
		}
		scope.touch()
		for _, e := range entries {
			scope.touch()
			if len(paths) >= maxTreeEntries {
				return fmt.Errorf("目录条目太多（超过 %d 项），拒绝递归操作", maxTreeEntries)
			}
			p := Join(dir, e.Name)
			paths = append(paths, p)
			modes[p] = PermBits(e.Mode)
			if e.Mode&os.ModeSymlink != 0 {
				links[p] = true
				continue
			}
			if e.IsDir {
				if err := walk(p); err != nil {
					return err
				}
			}
		}
		return nil
	}
	paths = append(paths, root)
	st, err := c.c.Lstat(root)
	if err != nil {
		return nil, nil, nil, err // 查不清根是不是链接就不递归，防跟进目标树
	}
	modes[root] = PermBits(st.Mode())
	if st.Mode()&os.ModeSymlink != 0 {
		links[root] = true
		return paths, links, modes, nil // 根是链接不跟进目标树
	}
	if !st.IsDir() {
		return paths, links, modes, nil // 文件根就它一项，不当目录列
	}
	if err := walk(root); err != nil {
		return nil, nil, nil, err
	}
	return paths, links, modes, nil
}

// CountRecursive 递归项数（含 root 本身），确认提示用。
func (c *Client) CountRecursive(root string) (int, error) {
	return c.CountRecursiveCtx(context.Background(), root)
}

// CountRecursiveCtx 同 CountRecursive，带 ctx 与条目上限。
func (c *Client) CountRecursiveCtx(ctx context.Context, root string) (int, error) {
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return 0, err
	}
	defer scope.close()
	paths, _, _, err := scope.client.collectRecursiveCtx(scope, root)
	if err != nil {
		return 0, scope.mapErr(err)
	}
	return len(paths), nil
}

// ChmodRecursive 把 perm 递归应用到 root 及全部子项。
// 先收集再逆序改（子项先、目录后），免得目录先被改掉执行位进不去；
// 符号链接跳过。失败不中断其余项，返回失败项数与第一处失败路径。
func (c *Client) ChmodRecursive(root string, perm uint32) (int, error) {
	return c.ChmodRecursiveCtx(context.Background(), root, perm)
}

// ChmodRecursiveCtx 同 ChmodRecursive，带 ctx 与条目上限。
func (c *Client) ChmodRecursiveCtx(ctx context.Context, root string, perm uint32) (int, error) {
	if IsProtectedPath(root) {
		return 0, fmt.Errorf("%s 是系统关键目录，拒绝递归修改权限", root)
	}
	scope, err := c.beginTransfer(ctx)
	if err != nil {
		return 0, err
	}
	defer scope.close()
	changed, err := scope.client.chmodRecursiveCtx(scope, root, perm)
	c.invalidateTree(root)
	return changed, scope.mapErr(err)
}

func (c *Client) chmodRecursiveCtx(scope *transferScope, root string, perm uint32) (int, error) {
	paths, links, modes, err := c.collectRecursiveCtx(scope, root)
	if err != nil {
		return 0, err
	}
	failed, changed := 0, 0
	var firstErr error
	for i := len(paths) - 1; i >= 0; i-- {
		if err := scope.check(); err != nil {
			return changed, err
		}
		scope.touch()
		if links[paths[i]] {
			continue
		}
		// 子项只套 rwx 位、各自保留特殊位；根目录特殊位按所选。
		p := perm&0o777 | modes[paths[i]]&0o7000
		if paths[i] == root {
			p = perm
		}
		if err := c.Chmod(paths[i], p); err != nil {
			if cerr := scope.check(); cerr != nil {
				return changed, cerr
			}
			failed++
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%w", paths[i], err)
			}
		} else {
			changed++
		}
	}
	if failed > 0 {
		return changed, fmt.Errorf("%d 项改权限失败，第一处 %v", failed, firstErr)
	}
	return changed, nil
}
