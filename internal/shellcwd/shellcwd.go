// Package shellcwd 不改服务器配置，靠 /proc 找终端 shell 的当前目录。
// exec 通道的进程和终端 shell 是兄弟进程（父进程都是 sshd 会话进程），
// shell 带控制终端（tty_nr 非 0），exec 和 sftp-server 不带，靠这个区分。
package shellcwd

import (
	"encoding/hex"
	"strconv"
	"strings"
)

// Command 一次 exec 拿全部进程的 stat 和 cwd，tab 分隔：pid、stat 原文、
// cwd 的 hex 编码（hex: 前缀）。路径可含空格/tab/换行/首尾空格，
// 原文传输会被分隔符和 trim 破坏，hex 往返保真。od 不可用时该行
// cwd 为空、候选被跳过，不回退有损原文。
const Command = `echo "SELF $$"; for d in /proc/[0-9]*; do p=${d#/proc/}; ` +
	`s=$(cat "$d/stat" 2>/dev/null) || continue; ` +
	`c=$(readlink "$d/cwd" 2>/dev/null | od -An -v -tx1 2>/dev/null | tr -d ' \n'); ` +
	`printf '%s\t%s\thex:%s\n' "$p" "$s" "$c"; done`

// Candidate 是一个可能的终端 shell。
type Candidate struct {
	PID   int
	Comm  string
	Cwd   string
	Shell bool // comm 是常见 shell
}

var shells = map[string]bool{
	"bash": true, "zsh": true, "fish": true, "sh": true,
	"dash": true, "ash": true, "ksh": true, "tcsh": true, "csh": true,
}

// Parse 解析 Command 输出，返回终端 shell 候选（与 exec 同父、带 tty、不是自己）。
func Parse(out string) []Candidate {
	type proc struct {
		pid, ppid, tty int
		comm, cwd      string
	}
	var procs []proc
	self := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "SELF ") {
			self, _ = strconv.Atoi(strings.TrimSpace(line[5:]))
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 2 {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		comm, ppid, tty, ok := parseStat(parts[1])
		if !ok {
			continue
		}
		cwd := ""
		if len(parts) == 3 {
			cwd = decodeCwd(parts[2])
		}
		if strings.HasSuffix(cwd, " (deleted)") {
			continue // 目录已删：路径已不存在，跳过不拿假目录
		}
		procs = append(procs, proc{pid, ppid, tty, comm, cwd})
	}
	selfPPID := 0
	for _, p := range procs {
		if p.pid == self {
			selfPPID = p.ppid
		}
	}
	if selfPPID == 0 {
		return nil
	}
	var cands []Candidate
	for _, p := range procs {
		if p.pid == self || p.ppid != selfPPID || p.tty == 0 || p.cwd == "" {
			continue
		}
		name := strings.TrimPrefix(p.comm, "-") // 登录 shell 的 comm 带 -
		cands = append(cands, Candidate{PID: p.pid, Comm: p.comm, Cwd: p.cwd, Shell: shells[name]})
	}
	return cands
}

// parseStat 解析 /proc/<pid>/stat：comm 在括号里可能带空格和括号，取最后一个 ) 之后。
// ) 后字段依次是 state、ppid、pgrp、session、tty_nr。
func parseStat(s string) (comm string, ppid, tty int, ok bool) {
	open := strings.Index(s, "(")
	close := strings.LastIndex(s, ")")
	if open < 0 || close < open {
		return "", 0, 0, false
	}
	comm = s[open+1 : close]
	f := strings.Fields(s[close+1:])
	if len(f) < 5 {
		return "", 0, 0, false
	}
	ppid, err1 := strconv.Atoi(f[1])
	tty, err2 := strconv.Atoi(f[4])
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	return comm, ppid, tty, true
}

// Pick 从候选里选终端 shell 的目录。knownPID 是之前认准的 shell，优先它；
// 不知道时优先 shell 类进程里 pid 最大的（最新开的标签）。
func Pick(cands []Candidate, knownPID int) (cwd string, pid int, ok bool) {
	for _, c := range cands {
		if c.PID == knownPID {
			return c.Cwd, c.PID, true
		}
	}
	best := -1
	for i, c := range cands {
		if best < 0 || (c.Shell && !cands[best].Shell) ||
			(c.Shell == cands[best].Shell && c.PID > cands[best].PID) {
			best = i
		}
	}
	if best < 0 {
		return "", 0, false
	}
	return cands[best].Cwd, cands[best].PID, true
}

// decodeCwd 解 Command 的 hex: 编码，不 trim（首尾空格是路径一部分）。
// 无前缀按旧版原文处理（兼容旧输出/测试数据），只去掉行尾 \r。
func decodeCwd(field string) string {
	field = strings.TrimSuffix(field, "\r")
	if rest, ok := strings.CutPrefix(field, "hex:"); ok {
		data, err := hex.DecodeString(rest)
		if err != nil {
			return ""
		}
		// readlink 输出带一个尾随换行，去掉恰好一个；
		// 路径本身以换行结尾时还剩一个，往返保真。
		return strings.TrimSuffix(string(data), "\n")
	}
	return field
}
