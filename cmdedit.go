// 快捷命令增删改：命令页签的表单弹窗，保存即写回 commands.json 并刷新。
package main

import (
	"strconv"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/commands"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const newGroupOption = "＋ 新建分类"

// persistCommands 写盘并刷新面板；commands.json 原本是坏的就不覆盖。
func (a *app) persistCommands(groups []commands.Group) bool {
	if a.cmdBroken {
		errorDialog("commands.json 是坏的",
			"文件里有读不懂的内容，先修好或删掉它再改命令，这里不会覆盖它。\n"+a.cmdPath)
		return false
	}
	if err := commands.Save(a.cmdPath, groups); err != nil {
		errorDialogRaw("保存快捷命令失败", errHuman, err.Error())
		return false
	}
	a.cmdGroupsSig.Set(groups)
	a.refreshGroupNames()
	a.fixCmdSelection()
	return true
}

func (a *app) refreshGroupNames() {
	names := []string{}
	for _, g := range a.cmdGroupsSig.Peek() {
		names = append(names, g.Name)
	}
	a.cmdGroupNames.Set(append(names, newGroupOption))
}

// fixCmdSelection 选中的分类没了就回「全部」。
func (a *app) fixCmdSelection() {
	sel := a.cmdSelGroup.Peek()
	if sel == "" {
		return
	}
	for _, g := range a.cmdGroupsSig.Peek() {
		if g.Name == sel {
			return
		}
	}
	a.cmdSelGroup.Set("")
}

// openCmdForm 新建（editName 空）或编辑一条命令。
func (a *app) openCmdForm(group string, c *commands.Command) {
	a.cmdEditGroup, a.cmdEditName = group, ""
	a.fCmdName.Set("")
	a.fCmdBody.Set("")
	a.fCmdConfirm.Set(false)
	a.fCmdNewGroup.Set("")
	if c != nil {
		a.cmdEditName = c.Name
		a.fCmdName.Set(commands.StripConfirm(c.Name))
		a.fCmdBody.Set(c.Command)
		a.fCmdConfirm.Set(commands.NeedsConfirm(c.Name))
	}
	if group == "" {
		if groups := a.cmdGroupsSig.Peek(); len(groups) > 0 {
			group = groups[0].Name
		} else {
			group = newGroupOption
		}
	}
	a.refreshGroupNames()
	a.fCmdGroup.Set(group)
	a.cmdFormOpen.Set(true)
}

func (a *app) saveCmdForm() {
	group := a.fCmdGroup.Peek()
	if group == newGroupOption {
		group = strings.TrimSpace(a.fCmdNewGroup.Peek())
	}
	c := commands.Command{
		Name:    commands.SetConfirm(a.fCmdName.Peek(), a.fCmdConfirm.Peek()),
		Command: a.fCmdBody.Peek(),
	}
	groups := a.cmdGroupsSig.Peek()
	var out []commands.Group
	var err error
	if a.cmdEditName == "" {
		out, err = commands.AddCommand(groups, group, c)
	} else {
		out, err = commands.UpdateCommand(groups, a.cmdEditGroup, a.cmdEditName, group, c)
	}
	if err != nil {
		errorDialog("保存不了", err.Error()+"，改好再保存。")
		return
	}
	if a.persistCommands(out) {
		a.cmdFormOpen.Set(false)
	}
}

// openGroupForm 新建（old 空）或重命名分类。
func (a *app) openGroupForm(old string) {
	a.groupEditOld = old
	a.fGroupName.Set(old)
	a.groupFormOpen.Set(true)
}

func (a *app) saveGroupForm() {
	groups := a.cmdGroupsSig.Peek()
	var out []commands.Group
	var err error
	if a.groupEditOld == "" {
		out, err = commands.AddGroup(groups, a.fGroupName.Peek())
	} else {
		out, err = commands.RenameGroup(groups, a.groupEditOld, a.fGroupName.Peek())
	}
	if err != nil {
		errorDialog("保存不了", err.Error()+"，改好再保存。")
		return
	}
	if a.persistCommands(out) {
		if a.groupEditOld != "" && a.cmdSelGroup.Peek() == a.groupEditOld {
			a.cmdSelGroup.Set(a.fGroupName.Peek())
		}
		a.groupFormOpen.Set(false)
	}
}

// duplicateCommand 在同一分类复制一条，名称加「 副本」，重名再加序号。
func (a *app) duplicateCommand(group string, c commands.Command) {
	groups := a.cmdGroupsSig.Peek()
	taken := map[string]bool{}
	for _, g := range groups {
		if g.Name == group {
			for _, x := range g.Commands {
				taken[x.Name] = true
			}
		}
	}
	name := c.Name + " 副本"
	for i := 2; taken[name]; i++ {
		name = c.Name + " 副本 " + strconv.Itoa(i)
	}
	out, err := commands.AddCommand(groups, group, commands.Command{Name: name, Command: c.Command})
	if err != nil {
		errorDialog("复制不了", err.Error()+"。")
		return
	}
	a.persistCommands(out)
}

// moveCommand 把命令移到另一个分类，目标已有同名就报错不覆盖。
func (a *app) moveCommand(group string, c commands.Command, target string) {
	out, err := commands.UpdateCommand(a.cmdGroupsSig.Peek(), group, c.Name, target, c)
	if err != nil {
		errorDialog("移动不了", err.Error()+"。")
		return
	}
	a.persistCommands(out)
}

func (a *app) askDeleteCommand(group, name string) {
	a.cmdDelGroup, a.cmdDelName = group, name
	a.cmdDelOpen.Set(true)
}

func (a *app) askDeleteGroup(name string) {
	a.groupDelName = name
	a.groupDelOpen.Set(true)
}

// cmdDialogs 命令/分类表单与删除确认，挂在主窗口 view 里。
func (a *app) cmdDialogs() {
	field := func(label string, build func()) {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(label).Style(s.Width(64), s.FontSize(textBody), s.TextColor(cMuted), s.MaxLines(1), s.NoShrink(true))
			build()
		})
	}
	ui.Dialog(a.cmdFormOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgL))
		ui.Text(func() string {
			if a.cmdEditName == "" {
				return "新建命令"
			}
			return "编辑命令"
		}).Style(dlgTitle)
		field("名称", func() {
			ui.TextInput(a.fCmdName).Placeholder("比如 磁盘占用").Label("命令名称").Style(inputStyle, s.Grow(1))
		})
		field("命令", func() {
			ui.TextArea(a.fCmdBody).Placeholder("发送到终端的命令，可多行").
				Lines(3, 8).Label("命令内容").Style(inputStyle, s.Grow(1), s.Height(88), s.Padding(8, 10), mono)
		})
		field("分类", func() {
			ui.Select(a.fCmdGroup, a.cmdGroupNames).Label("分类").Style(inputStyle, s.Grow(1), s.MinWidth(0))
		})
		ui.Show(func() bool { return a.fCmdGroup.Get() == newGroupOption }, func() {
			field("新分类", func() {
				ui.TextInput(a.fCmdNewGroup).Placeholder("分类名").Label("新分类").Style(inputStyle, s.Grow(1))
			})
		})
		field("确认", func() {
			ui.Switch(a.fCmdConfirm, "危险命令，发送前先确认")
		})
		ui.Row().Style(s.Gap(space5)).Children(func() {
			ui.Spacer()
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.cmdFormOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveCmdForm)
		})
	})
	ui.Dialog(a.groupFormOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgS))
		ui.Text(func() string {
			if a.groupEditOld == "" {
				return "新建分类"
			}
			return "重命名分类"
		}).Style(dlgTitle)
		field("分类名", func() {
			ui.TextInput(a.fGroupName).Placeholder("比如 Docker").
				OnSubmit(a.saveGroupForm).Label("分类名").Style(inputStyle, s.Grow(1))
		})
		ui.Row().Style(s.Gap(space5)).Children(func() {
			ui.Spacer()
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.groupFormOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveGroupForm)
		})
	})
	alertDialog(a.cmdDelOpen, "删除这条命令？",
		func() string { return "「" + a.cmdDelName + "」会从快捷命令里删掉，删了找不回来。" },
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: func() {
			out, err := commands.DeleteCommand(a.cmdGroupsSig.Peek(), a.cmdDelGroup, a.cmdDelName)
			if err != nil {
				errorDialogRaw("删除失败", errHuman, err.Error())
				return
			}
			a.persistCommands(out)
		}})
	alertDialog(a.groupDelOpen, "删除这个分类？",
		func() string {
			for _, g := range a.cmdGroupsSig.Peek() {
				if g.Name == a.groupDelName && len(g.Commands) > 0 {
					return "分类「" + g.Name + "」里有 " + strconv.Itoa(len(g.Commands)) +
						" 条命令，会一并删掉，删了找不回来。"
				}
			}
			return "分类「" + a.groupDelName + "」是空的，删掉它。"
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: func() {
			out, err := commands.DeleteGroup(a.cmdGroupsSig.Peek(), a.groupDelName)
			if err != nil {
				errorDialogRaw("删除失败", errHuman, err.Error())
				return
			}
			a.persistCommands(out)
		}})
}
