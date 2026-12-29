// Package commands 存快捷命令模板，存在配置目录 commands.json，用户自己维护。
package commands

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/configfile"
)

// Command 是一条快捷命令。
type Command struct {
	Name    string           `json:"name"`
	Command string           `json:"command"`
	extra   configfile.Extra // 未知字段原文，写回时带上
}

// Group 是一个分类。
type Group struct {
	Name     string    `json:"name"`
	Commands []Command `json:"commands"`
	extra    configfile.Extra
}

func (c *Command) UnmarshalJSON(data []byte) error {
	type alias Command
	extra, err := configfile.Decode(data, (*alias)(c))
	c.extra = extra
	return err
}

func (c Command) MarshalJSON() ([]byte, error) {
	type alias Command
	return configfile.Encode((*alias)(&c), c.extra)
}

func (g *Group) UnmarshalJSON(data []byte) error {
	type alias Group
	extra, err := configfile.Decode(data, (*alias)(g))
	g.extra = extra
	return err
}

func (g Group) MarshalJSON() ([]byte, error) {
	type alias Group
	return configfile.Encode((*alias)(&g), g.extra)
}

// NeedsConfirm 名字带 ⚠️ 的命令发送前要确认。
func NeedsConfirm(name string) bool { return strings.Contains(name, "⚠") }

// Default 不带任何命令，快捷命令由用户自己写进 commands.json。
func Default() []Group { return []Group{} }

// LoadOrCreate 读模板；文件不存在就写默认的，坏 JSON 报错不覆盖。
// 首次创建走 IfAbsent：检查与写入之间别的实例建了文件就读它的，
// 不把人家的模板冲成空默认。
func LoadOrCreate(path string) ([]Group, error) {
	data, err := configfile.ReadLimited(path, 16<<20)
	if errors.Is(err, fs.ErrNotExist) {
		groups := Default()
		out, merr := json.MarshalIndent(groups, "", "  ")
		if merr != nil {
			return nil, merr
		}
		werr := configfile.WriteAtomicIfAbsent(path, append(out, '\n'))
		if werr == nil {
			return groups, nil
		}
		if !errors.Is(werr, fs.ErrExist) {
			return nil, werr
		}
		data, err = configfile.ReadLimited(path, 16<<20)
		if err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	groups, err := Parse(data)
	if err != nil {
		return nil, configfile.WithBrokenBackup(path, data, err)
	}
	return groups, nil
}

// Parse 解析并校验 commands.json 原文。
func Parse(data []byte) ([]Group, error) {
	var groups []Group
	if err := json.Unmarshal(data, &groups); err != nil {
		return nil, err
	}
	if groups == nil {
		groups = []Group{}
	}
	groups = normalize(groups)
	if err := Validate(groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// normalize 规范化：分类名/命令名/命令内容去首尾空格，
// Commands nil 归一为空切片。返回新切片不改入参的底层。
func normalize(groups []Group) []Group {
	out := clone(groups)
	if out == nil {
		out = []Group{}
	}
	for i := range out {
		out[i].Name = strings.TrimSpace(out[i].Name)
		if out[i].Commands == nil {
			out[i].Commands = []Command{}
		}
		for j := range out[i].Commands {
			out[i].Commands[j].Name = strings.TrimSpace(out[i].Commands[j].Name)
			out[i].Commands[j].Command = strings.TrimSpace(out[i].Commands[j].Command)
		}
	}
	return out
}

// Validate 检查分类/命令重名与空字段。
func Validate(groups []Group) error {
	if len(groups) > 1000 {
		return errors.New("分类太多了（上限 1000）")
	}
	seenGroup := map[string]bool{}
	for _, g := range groups {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			return errors.New("有分类名是空的")
		}
		if seenGroup[name] {
			return errors.New("分类「" + name + "」重复了")
		}
		seenGroup[name] = true
		if len(g.Name) > 512 {
			return errors.New("分类名太长了")
		}
		if len(g.Commands) > 10000 {
			return errors.New("分类「" + name + "」里命令太多了（上限 10000）")
		}
		seenCmd := map[string]bool{}
		for _, c := range g.Commands {
			if len(c.Name) > 512 || len(c.Command) > 256<<10 {
				return errors.New("分类「" + name + "」里有命令名或内容太长")
			}
			if _, err := validateCommand(c); err != nil {
				return errors.New("分类「" + name + "」里：" + err.Error())
			}
			if seenCmd[strings.TrimSpace(c.Name)] {
				return errors.New("分类「" + name + "」里命令「" + c.Name + "」重复了")
			}
			seenCmd[strings.TrimSpace(c.Name)] = true
		}
	}
	return nil
}

// Save 原子写模板，未知字段一并带上。写前规范化副本并校验，
// 不把空名/重名/带首尾空格的数据落盘，也不改调用方的切片。
func Save(path string, groups []Group) error {
	groups = normalize(groups)
	if err := Validate(groups); err != nil {
		return err
	}
	data, err := json.MarshalIndent(groups, "", "  ")
	if err != nil {
		return err
	}
	return configfile.WriteAtomic(path, append(data, '\n'))
}

// StripConfirm 去掉名字上的 ⚠️/⚠ 标记（编辑表单里显示用）。
// 带变体选择符的先去，再去裸 ⚠，两种写法都认。
func StripConfirm(name string) string {
	name = strings.ReplaceAll(name, "⚠️", "")
	name = strings.ReplaceAll(name, "⚠", "")
	return strings.TrimSpace(name)
}

// SetConfirm 按开关给名字加/去 ⚠️ 标记。
func SetConfirm(name string, confirm bool) string {
	name = StripConfirm(name)
	if confirm {
		return "⚠️ " + name
	}
	return name
}

func clone(groups []Group) []Group {
	out := make([]Group, len(groups))
	for i, g := range groups {
		out[i] = g // 连未知字段一起拷
		out[i].Commands = append([]Command(nil), g.Commands...)
	}
	return out
}

func findGroup(groups []Group, name string) int {
	for i, g := range groups {
		if g.Name == name {
			return i
		}
	}
	return -1
}

// AddGroup 新建分类，同名或空名报错。返回新切片，不改入参。
func AddGroup(groups []Group, name string) ([]Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("分类名不能为空")
	}
	if findGroup(groups, name) >= 0 {
		return nil, errors.New("已有同名分类「" + name + "」")
	}
	return append(clone(groups), Group{Name: name, Commands: []Command{}}), nil
}

// RenameGroup 分类改名。
func RenameGroup(groups []Group, old, name string) ([]Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("分类名不能为空")
	}
	i := findGroup(groups, old)
	if i < 0 {
		return nil, errors.New("分类「" + old + "」不存在")
	}
	if name != old && findGroup(groups, name) >= 0 {
		return nil, errors.New("已有同名分类「" + name + "」")
	}
	out := clone(groups)
	out[i].Name = name
	return out, nil
}

// DeleteGroup 删除分类，连同里面的命令。
func DeleteGroup(groups []Group, name string) ([]Group, error) {
	i := findGroup(groups, name)
	if i < 0 {
		return nil, errors.New("分类「" + name + "」不存在")
	}
	out := clone(groups)
	return append(out[:i], out[i+1:]...), nil
}

func validateCommand(c Command) (Command, error) {
	c.Name = strings.TrimSpace(c.Name)
	c.Command = strings.TrimSpace(c.Command)
	if StripConfirm(c.Name) == "" {
		return c, errors.New("命令名称不能为空")
	}
	if c.Command == "" {
		return c, errors.New("命令内容不能为空")
	}
	return c, nil
}

// AddCommand 往分类里加命令，分类不存在自动建；同分类同名报错。
func AddCommand(groups []Group, group string, c Command) ([]Group, error) {
	group = strings.TrimSpace(group)
	if group == "" {
		return nil, errors.New("所属分类不能为空")
	}
	c, err := validateCommand(c)
	if err != nil {
		return nil, err
	}
	out := clone(groups)
	i := findGroup(out, group)
	if i < 0 {
		out = append(out, Group{Name: group})
		i = len(out) - 1
	}
	for _, x := range out[i].Commands {
		if x.Name == c.Name {
			return nil, errors.New("分类「" + group + "」里已有同名命令「" + c.Name + "」")
		}
	}
	out[i].Commands = append(out[i].Commands, c)
	return out, nil
}

// UpdateCommand 编辑命令，可同时换分类（目标分类不存在自动建）。
func UpdateCommand(groups []Group, group, name, newGroup string, c Command) ([]Group, error) {
	newGroup = strings.TrimSpace(newGroup)
	if newGroup == "" {
		return nil, errors.New("所属分类不能为空")
	}
	c, err := validateCommand(c)
	if err != nil {
		return nil, err
	}
	out := clone(groups)
	i := findGroup(out, group)
	if i < 0 {
		return nil, errors.New("分类「" + group + "」不存在")
	}
	j := -1
	for k, x := range out[i].Commands {
		if x.Name == name {
			j = k
		}
	}
	if j < 0 {
		return nil, errors.New("命令「" + name + "」不存在")
	}
	if c.extra == "" {
		c.extra = out[i].Commands[j].extra // 表单新建的命令继承旧未知字段
	}
	if newGroup == group {
		for k, x := range out[i].Commands {
			if k != j && x.Name == c.Name {
				return nil, errors.New("分类「" + group + "」里已有同名命令「" + c.Name + "」")
			}
		}
		out[i].Commands[j] = c
		return out, nil
	}
	out[i].Commands = append(out[i].Commands[:j], out[i].Commands[j+1:]...)
	return AddCommand(out, newGroup, c)
}

// DeleteCommand 删除一条命令。
func DeleteCommand(groups []Group, group, name string) ([]Group, error) {
	out := clone(groups)
	i := findGroup(out, group)
	if i < 0 {
		return nil, errors.New("分类「" + group + "」不存在")
	}
	for j, x := range out[i].Commands {
		if x.Name == name {
			out[i].Commands = append(out[i].Commands[:j], out[i].Commands[j+1:]...)
			return out, nil
		}
	}
	return nil, errors.New("命令「" + name + "」不存在")
}
