// Package dirtree 是文件页签左侧目录树的懒加载模型：逐层加载、缓存，
// 隐藏目录按「显示隐藏文件」设置决定进不进树。只管结构，列目录的网络操作由调用方做。
package dirtree

import (
	"path"
	"slices"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/textfold"
)

type node struct {
	children []string // 子目录完整路径，含隐藏目录，显示时再过滤
	loaded   bool
	expanded bool
}

// Tree 一棵远程目录树，根是 /，默认展开但未加载。
type Tree struct {
	nodes      map[string]*node
	rows       []Row // 缓存，结构变化时失效
	showHidden bool
}

func New(showHidden bool) *Tree {
	return &Tree{nodes: map[string]*node{"/": {expanded: true}}, showHidden: showHidden}
}

// SetShowHidden 跟随「显示隐藏文件」设置；已缓存的层不用重新加载。
func (t *Tree) SetShowHidden(showHidden bool) {
	if t.showHidden != showHidden {
		t.showHidden = showHidden
		t.rows = nil
	}
}

func (t *Tree) get(p string) *node {
	n, ok := t.nodes[p]
	if !ok {
		n = &node{}
		t.nodes[p] = n
	}
	return n
}

// SetChildren 记下某目录的子目录名（只传目录名），按名排序。
// 隐藏目录也记下，Rows 按 showHidden 过滤，切换设置不用重列。
func (t *Tree) SetChildren(dir string, names []string) {
	dir = path.Clean(dir)
	prefix := dir + "/"
	if dir == "/" {
		prefix = "/"
	}
	type kid struct{ name, full string }
	list := make([]kid, 0, len(names))
	for _, name := range names {
		// 含 / 的不是单段名（恶意/坏服务器数据），拼进去会伪造层级。
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			continue
		}
		list = append(list, kid{name, prefix + name})
	}
	slices.SortStableFunc(list, func(a, b kid) int {
		return textfold.CompareFold(a.name, b.name)
	})
	kids := make([]string, len(list))
	for i, k := range list {
		kids[i] = k.full
	}
	n := t.get(dir)
	if n.loaded && slices.Equal(n.children, kids) {
		return // 没变不失效行缓存
	}
	// 消失的子目录连同后代一起回收，存活的保留展开/加载状态。
	if len(n.children) > 0 {
		keep := make(map[string]bool, len(kids))
		for _, k := range kids {
			keep[k] = true
		}
		for _, old := range n.children {
			if !keep[old] {
				t.dropSubtree(old)
			}
		}
	}
	t.rows = nil
	n.children = kids
	n.loaded = true
	for _, k := range kids {
		t.get(k)
	}
}

// dropSubtree 删节点及全部后代。
func (t *Tree) dropSubtree(p string) {
	if n, ok := t.nodes[p]; ok {
		for _, k := range n.children {
			t.dropSubtree(k)
		}
		delete(t.nodes, p)
	}
}

// Toggle 展开/收起，返回展开后是否需要加载这一层。
func (t *Tree) Toggle(p string) bool {
	t.rows = nil
	n := t.get(path.Clean(p))
	n.expanded = !n.expanded
	return n.expanded && !n.loaded
}

// Invalidate 让某层缓存失效，下次展开/确保祖先时重新加载。
func (t *Tree) Invalidate(p string) {
	if n, ok := t.nodes[path.Clean(p)]; ok {
		t.rows = nil
		n.loaded = false
	}
}

// VisibleAncestor 当前目录在树里对应的节点：不显示隐藏时，
// 含隐藏段的目录落到最近的可见祖先；显示隐藏时就是它自己。
func VisibleAncestor(showHidden bool, dir string) string {
	dir = path.Clean(dir)
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	cur := "/"
	for _, part := range parts {
		if part == "" || (!showHidden && strings.HasPrefix(part, ".")) {
			break
		}
		cur = path.Join(cur, part)
	}
	return cur
}

// EnsureAncestors 展开 dir 的祖先链（不含 dir 本身，当前目录保持收起、
// 只高亮，和 FinalShell 一致；dir 为根时展开根），
// 返回其中还没加载、需要调用方去列的目录（浅到深）。
func (t *Tree) EnsureAncestors(dir string) []string {
	target := VisibleAncestor(t.showHidden, dir)
	if target != "/" {
		target = path.Dir(target)
	}
	var chain []string
	for p := target; ; p = path.Dir(p) {
		chain = append(chain, p)
		if p == "/" {
			break
		}
	}
	slices.Reverse(chain)
	var need []string
	for _, p := range chain {
		n := t.get(p)
		if !n.expanded {
			n.expanded = true
			t.rows = nil // 真变了才失效，重复 syncTree 不重摊平
		}
		if !n.loaded {
			need = append(need, p)
		}
	}
	return need
}

// Row 树里可见的一行。
type Row struct {
	Path     string
	Name     string
	Depth    int
	Expanded bool
	Loaded   bool
}

// Rows 按展开状态摊平可见行，根在第一行。
func (t *Tree) Rows() []Row {
	if t.rows != nil {
		return t.rows
	}
	rows := make([]Row, 0, len(t.nodes))
	var walk func(p string, depth int)
	walk = func(p string, depth int) {
		n := t.nodes[p]
		name := path.Base(p)
		if p == "/" {
			name = "/"
		}
		rows = append(rows, Row{Path: p, Name: name, Depth: depth,
			Expanded: n.expanded, Loaded: n.loaded})
		if n.expanded {
			for _, k := range n.children {
				if !t.showHidden && strings.HasPrefix(path.Base(k), ".") {
					continue
				}
				walk(k, depth+1)
			}
		}
	}
	walk("/", 0)
	t.rows = rows
	return rows
}
