package store

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Find 按 ID 找连接，没有返回 nil。
func (c *Config) Find(id string) *Connection {
	for i := range c.Connections {
		if c.Connections[i].ID == id {
			return &c.Connections[i]
		}
	}
	return nil
}

// SoftDelete 软删除：只标记，默认隐藏，密码和最近记录都保留，可恢复。
func (c *Config) SoftDelete(id string) bool {
	if conn := c.Find(id); conn != nil && !conn.Deleted {
		conn.Deleted = true
		return true
	}
	return false
}

// Restore 恢复软删除的连接。
func (c *Config) Restore(id string) bool {
	if conn := c.Find(id); conn != nil && conn.Deleted {
		conn.Deleted = false
		return true
	}
	return false
}

// GroupNames 全部文件夹名：登记清单加上连接上实际用的，去重排序。
// 旧配置没有清单时靠连接的 Group 字段也能列出来。
func (c *Config) GroupNames() []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range c.Groups {
		if g = strings.TrimSpace(g); g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	for _, conn := range c.Connections {
		if g := strings.TrimSpace(conn.Group); g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

// AddGroup 新建文件夹（空的也能存），重名报错。
func (c *Config) AddGroup(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("文件夹名不能为空")
	}
	for _, g := range c.GroupNames() {
		if g == name {
			return fmt.Errorf("已经有文件夹「%s」了", name)
		}
	}
	c.Groups = append(c.Groups, name)
	return nil
}

// RenameGroup 文件夹改名，里面连接的分组一起改。
func (c *Config) RenameGroup(old, name string) error {
	old = strings.TrimSpace(old)
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("文件夹名不能为空")
	}
	if name == old {
		return nil
	}
	for _, g := range c.GroupNames() {
		if g == name {
			return fmt.Errorf("已经有文件夹「%s」了", name)
		}
	}
	found := false
	for i, g := range c.Groups {
		if strings.TrimSpace(g) == old {
			c.Groups[i] = name
			found = true
		}
	}
	for i := range c.Connections {
		if strings.TrimSpace(c.Connections[i].Group) == old {
			c.Connections[i].Group = name
			found = true
		}
	}
	if !found {
		return fmt.Errorf("没有文件夹「%s」", old)
	}
	if !contains(c.Groups, name) {
		c.Groups = append(c.Groups, name)
	}
	return nil
}

// DeleteGroup 删文件夹，里面的连接移到未分组，返回移了几条。
func (c *Config) DeleteGroup(name string) int {
	name = strings.TrimSpace(name)
	moved := 0
	for i := range c.Connections {
		if strings.TrimSpace(c.Connections[i].Group) == name {
			c.Connections[i].Group = ""
			moved++
		}
	}
	out := make([]string, 0, len(c.Groups))
	for _, g := range c.Groups {
		if strings.TrimSpace(g) != name {
			out = append(out, g)
		}
	}
	c.Groups = out
	return moved
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if strings.TrimSpace(s) == strings.TrimSpace(v) {
			return true
		}
	}
	return false
}

// FindKey 按 ID 找登记的私钥。
func (c *Config) FindKey(id string) *KeyEntry {
	for i := range c.Keys {
		if c.Keys[i].ID == id {
			return &c.Keys[i]
		}
	}
	return nil
}

// AddKey 登记一把私钥，同路径重复登记报错。
func (c *Config) AddKey(k KeyEntry) error {
	k.Name = strings.TrimSpace(k.Name)
	k.Path = strings.TrimSpace(k.Path)
	if k.Name == "" || k.Path == "" {
		return errors.New("密钥名称和路径都要填")
	}
	for _, old := range c.Keys {
		if old.Path == k.Path {
			return fmt.Errorf("这个私钥已经登记过了（「%s」）", old.Name)
		}
	}
	c.Keys = append(c.Keys, k)
	return nil
}

// DeleteKey 只删登记，不动用户文件；返回有几条连接在用它。
func (c *Config) DeleteKey(id string) (used int, ok bool) {
	for i := range c.Keys {
		if c.Keys[i].ID == id {
			c.Keys = append(c.Keys[:i], c.Keys[i+1:]...)
			ok = true
			break
		}
	}
	if !ok {
		return 0, false
	}
	for _, conn := range c.Connections {
		if conn.KeyID == id {
			used++
		}
	}
	return used, true
}

// CopyName 给复制的连接起不重名的名字：原名 副本、原名 副本 2……
func (c *Config) CopyName(name string) string {
	taken := map[string]bool{}
	for _, conn := range c.Connections {
		taken[conn.Name] = true
	}
	if cand := name + " 副本"; !taken[cand] {
		return cand
	}
	for i := 2; ; i++ {
		if cand := fmt.Sprintf("%s 副本 %d", name, i); !taken[cand] {
			return cand
		}
	}
}

// Filter 是连接管理的过滤条件。GroupSet 为假表示全部文件夹，
// 为真且 Group 为空表示只看未分组。
type Filter struct {
	Query       string
	Group       string
	GroupSet    bool
	ShowDeleted bool
}

// MatchQuery 名称/主机/用户名/备注/文件夹名模糊匹配（不分大小写）。
func MatchQuery(conn Connection, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join(
		[]string{conn.Name, conn.Host, conn.User, conn.Note, conn.Group}, " "))
	return strings.Contains(hay, q)
}

func (f Filter) visible(conn Connection) bool {
	if conn.Deleted && !f.ShowDeleted {
		return false
	}
	if f.GroupSet && strings.TrimSpace(conn.Group) != strings.TrimSpace(f.Group) {
		return false
	}
	return MatchQuery(conn, f.Query)
}

func sortConns(conns []Connection) {
	sort.Slice(conns, func(i, j int) bool {
		a, b := strings.ToLower(conns[i].Name), strings.ToLower(conns[j].Name)
		if a == b {
			return conns[i].ID < conns[j].ID
		}
		return a < b
	})
}

// Row 是连接管理表格的一行：文件夹行或连接行。
type Row struct {
	Folder bool
	Group  string     // 文件夹行是文件夹名，连接行是所属文件夹
	Conn   Connection // 连接行有效
	Count  int        // 文件夹行：里面可见连接数
}

// Rows 按过滤条件组装表格行：文件夹在前（可展开收起），未分组在后；
// 搜索或只看某个文件夹/未分组时平铺连接。expanded 缺省视为展开。
func (c *Config) Rows(f Filter, expanded map[string]bool) []Row {
	f.Group = strings.TrimSpace(f.Group)
	var visible []Connection
	for _, conn := range c.Connections {
		conn.Group = strings.TrimSpace(conn.Group) // 副本规范化，不改原配置
		if f.visible(conn) {
			visible = append(visible, conn)
		}
	}
	flat := func(conns []Connection) []Row {
		sortConns(conns)
		rows := make([]Row, len(conns))
		for i, conn := range conns {
			rows[i] = Row{Group: conn.Group, Conn: conn}
		}
		return rows
	}
	if strings.TrimSpace(f.Query) != "" {
		return flat(visible)
	}
	if f.GroupSet {
		if f.Group == "" {
			return flat(visible)
		}
		rows := []Row{{Folder: true, Group: f.Group, Count: len(visible)}}
		return append(rows, flat(visible)...)
	}
	byGroup := map[string][]Connection{}
	var ungrouped []Connection
	for _, conn := range visible {
		if conn.Group == "" {
			ungrouped = append(ungrouped, conn)
		} else {
			byGroup[conn.Group] = append(byGroup[conn.Group], conn)
		}
	}
	groups := c.GroupNames()
	var rows []Row
	for _, g := range groups {
		children := byGroup[g]
		// 只剩已删除连接、又没勾显示已删除的文件夹不占行；
		// 登记过的空文件夹照常显示。
		if len(children) == 0 && !contains(c.Groups, g) {
			continue
		}
		rows = append(rows, Row{Folder: true, Group: g, Count: len(children)})
		if exp, ok := expanded[g]; !ok || exp {
			rows = append(rows, flat(children)...)
		}
	}
	return append(rows, flat(ungrouped)...)
}
