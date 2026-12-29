package dirtree

import "testing"

func paths(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Path
	}
	return out
}

func TestLazyExpand(t *testing.T) {
	tr := New(false)
	rows := tr.Rows()
	if len(rows) != 1 || rows[0].Path != "/" || !rows[0].Expanded {
		t.Fatalf("初始只有展开的根: %+v", rows)
	}
	if need := tr.EnsureAncestors("/"); len(need) != 1 || need[0] != "/" {
		t.Fatalf("根未加载应报需加载: %v", need)
	}
	tr.SetChildren("/", []string{"root", "etc", ".hidden", "mnt"})
	rows = tr.Rows()
	want := []string{"/", "/etc", "/mnt", "/root"}
	got := paths(rows)
	if len(got) != len(want) {
		t.Fatalf("隐藏目录不进树且按名排: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("行序不对: %v", got)
		}
	}
	if rows[3].Depth != 1 || rows[3].Expanded {
		t.Fatalf("子目录默认收起: %+v", rows[3])
	}
	// 展开未加载的目录要加载，加载后不再报。
	if !tr.Toggle("/root") {
		t.Fatal("展开未加载目录应返回需加载")
	}
	tr.SetChildren("/root", []string{"app", ".ssh"})
	if tr.Toggle("/root") {
		t.Fatal("收起不应返回需加载")
	}
	if tr.Toggle("/root") {
		t.Fatal("已加载再展开不应重复加载")
	}
	got = paths(tr.Rows())
	want = []string{"/", "/etc", "/mnt", "/root", "/root/app"}
	if len(got) != len(want) || got[4] != want[4] {
		t.Fatalf("展开后子目录出现: %v", got)
	}
}

func TestEnsureAncestors(t *testing.T) {
	tr := New(false)
	tr.SetChildren("/", []string{"root", "etc"})
	need := tr.EnsureAncestors("/root/app/conf")
	if len(need) != 2 || need[0] != "/root" || need[1] != "/root/app" {
		t.Fatalf("祖先链未加载的要报出来: %v", need)
	}
	tr.SetChildren("/root", []string{"app"})
	tr.SetChildren("/root/app", []string{"conf"})
	rows := tr.Rows()
	// etc 收起不展开，root/app 展开，conf 可见但自身收起。
	found := map[string]Row{}
	for _, r := range rows {
		found[r.Path] = r
	}
	if !found["/root"].Expanded || !found["/root/app"].Expanded {
		t.Fatalf("祖先应自动展开: %+v", rows)
	}
	if found["/root/app/conf"].Expanded {
		t.Fatalf("当前目录自身保持收起: %+v", rows)
	}
	if _, ok := found["/root/app/conf"]; !ok {
		t.Fatalf("当前目录应在树中可见: %v", paths(rows))
	}
	if need := tr.EnsureAncestors("/root/app/conf"); len(need) != 0 {
		t.Fatalf("都加载了不应再报: %v", need)
	}
}

func TestHiddenAncestor(t *testing.T) {
	if got := VisibleAncestor(false, "/root/.config/app"); got != "/root" {
		t.Fatalf("隐藏目录的高亮落到可见祖先: %s", got)
	}
	if got := VisibleAncestor(false, "/root/app"); got != "/root/app" {
		t.Fatalf("普通目录就是自己: %s", got)
	}
	if got := VisibleAncestor(false, "/"); got != "/" {
		t.Fatalf("根: %s", got)
	}
	tr := New(false)
	tr.SetChildren("/", []string{"root"})
	need := tr.EnsureAncestors("/root/.config")
	if len(need) != 0 {
		t.Fatalf("隐藏目录只确保可见祖先的祖先: %v", need)
	}
	if rows := tr.Rows(); len(rows) != 2 || rows[1].Path != "/root" {
		t.Fatalf("高亮目标 /root 应可见: %v", paths(rows))
	}
}

func TestInvalidate(t *testing.T) {
	tr := New(false)
	tr.SetChildren("/", []string{"root"})
	tr.Toggle("/root")
	tr.SetChildren("/root", []string{"old"})
	tr.Invalidate("/root")
	need := tr.EnsureAncestors("/root/old")
	if len(need) != 1 || need[0] != "/root" {
		t.Fatalf("失效后应重新加载: %v", need)
	}
	tr.SetChildren("/root", []string{"new"})
	got := paths(tr.Rows())
	for _, p := range got {
		if p == "/root/old" {
			t.Fatalf("旧子目录应被替换: %v", got)
		}
	}
}

// 显示隐藏文件时，.mmm 这类隐藏目录也要进树并能对应展开到当前目录；
// 关掉后隐藏行消失，打开后不用重新加载已缓存的层。
func TestShowHiddenDirs(t *testing.T) {
	tr := New(true)
	tr.SetChildren("/", []string{"root", ".mmm"})
	tr.SetChildren("/root", []string{".mmm", "app"})
	if got := VisibleAncestor(true, "/root/.mmm/sub"); got != "/root/.mmm/sub" {
		t.Fatalf("显示隐藏时当前目录就是自己: %s", got)
	}
	need := tr.EnsureAncestors("/root/.mmm/sub")
	if len(need) != 1 || need[0] != "/root/.mmm" {
		t.Fatalf("应展开到 .mmm 并报它未加载: %v", need)
	}
	tr.SetChildren("/root/.mmm", []string{"sub"})
	found := map[string]Row{}
	for _, r := range tr.Rows() {
		found[r.Path] = r
	}
	if _, ok := found["/.mmm"]; !ok {
		t.Fatalf("根下隐藏目录应进树: %v", paths(tr.Rows()))
	}
	if !found["/root"].Expanded || !found["/root/.mmm"].Expanded {
		t.Fatalf(".mmm 的祖先链应展开: %+v", tr.Rows())
	}
	if _, ok := found["/root/.mmm/sub"]; !ok {
		t.Fatalf("当前目录应在树中可见: %v", paths(tr.Rows()))
	}
	tr.SetShowHidden(false)
	for _, r := range tr.Rows() {
		if r.Path == "/.mmm" || r.Path == "/root/.mmm" || r.Path == "/root/.mmm/sub" {
			t.Fatalf("关掉显示隐藏后不应有隐藏行: %v", paths(tr.Rows()))
		}
	}
	tr.SetShowHidden(true)
	found = map[string]Row{}
	for _, r := range tr.Rows() {
		found[r.Path] = r
	}
	if _, ok := found["/root/.mmm/sub"]; !ok {
		t.Fatalf("重新打开显示隐藏应恢复缓存的隐藏行: %v", paths(tr.Rows()))
	}
}

func TestSetChildrenDropsVanishedSubtree(t *testing.T) {
	tr := New(false)
	tr.SetChildren("/", []string{"keep", "gone"})
	tr.Toggle("/keep")
	tr.SetChildren("/keep", []string{"sub"})
	tr.Toggle("/gone")
	tr.SetChildren("/gone", []string{"deep"})
	tr.SetChildren("/", []string{"keep"})
	if _, ok := tr.nodes["/gone"]; ok {
		t.Fatal("消失目录节点应回收")
	}
	if _, ok := tr.nodes["/gone/deep"]; ok {
		t.Fatal("消失目录后代应回收")
	}
	if n := tr.nodes["/keep"]; n == nil || !n.expanded || !n.loaded {
		t.Fatalf("存活目录状态应保留: %+v", n)
	}
	// 相同子目录重复 SetChildren 不失效行缓存。
	rows := tr.Rows()
	tr.SetChildren("/", []string{"keep"})
	if &tr.Rows()[0] != &rows[0] {
		t.Fatal("无变化 SetChildren 不应重摊平")
	}
	// 祖先已展开时重复 EnsureAncestors 不失效行缓存。
	tr.EnsureAncestors("/keep/sub")
	rows = tr.Rows()
	tr.EnsureAncestors("/keep/sub")
	if &tr.Rows()[0] != &rows[0] {
		t.Fatal("无变化 EnsureAncestors 不应重摊平")
	}
}

// 疑8：含 / 的子目录名不是单段名，跳过不伪造层级。
func TestSetChildrenSkipsSlashNames(t *testing.T) {
	tr := New(true)
	tr.SetChildren("/", []string{"etc", "a/b", "../x", "root"})
	got := paths(tr.Rows())
	want := []string{"/", "/etc", "/root"}
	if len(got) != len(want) {
		t.Fatalf("含 / 的名字应跳过: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("行序不对: %v", got)
		}
	}
}
