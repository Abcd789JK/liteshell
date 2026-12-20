package shellcwd

import "testing"

// stat 行：pid (comm) state ppid pgrp session tty_nr ...
func stat(pid int, comm string, ppid, session, tty int) string {
	return itoa(pid) + " (" + comm + ") S " + itoa(ppid) + " " + itoa(pid) + " " +
		itoa(session) + " " + itoa(tty) + " -1 4194304 100 0 0 0 0 0 0 0 20 0 1 0 12345"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func TestParseFindsShell(t *testing.T) {
	// sshd(100) 的子进程：终端 bash(200, 有 tty)、exec 的 sh(300, 无 tty, 自身)、sftp-server(400)。
	out := "SELF 300\n" +
		"100\t" + stat(100, "sshd", 1, 100, 0) + "\t/root\n" +
		"200\t" + stat(200, "bash", 100, 200, 34816) + "\t/etc\n" +
		"300\t" + stat(300, "sh", 100, 100, 0) + "\t/root\n" +
		"400\t" + stat(400, "sftp-server", 100, 100, 0) + "\t/root\n"
	cands := Parse(out)
	if len(cands) != 1 || cands[0].PID != 200 || cands[0].Cwd != "/etc" {
		t.Fatalf("候选 = %+v", cands)
	}
	if dir, pid, ok := Pick(cands, 0); !ok || dir != "/etc" || pid != 200 {
		t.Errorf("Pick = %q %d %v", dir, pid, ok)
	}
}

func TestParseMultipleShells(t *testing.T) {
	// 两个标签两个 bash，另有一个带 tty 的 vim 子进程（ppid 是 bash，不是 sshd 的孩子）。
	out := "SELF 300\n" +
		"200\t" + stat(200, "bash", 100, 200, 34816) + "\t/etc\n" +
		"201\t" + stat(201, "-bash", 100, 201, 34817) + "\t/root\n" +
		"250\t" + stat(250, "vim", 200, 200, 34816) + "\t/etc\n" +
		"300\t" + stat(300, "sh", 100, 100, 0) + "\t/root\n"
	cands := Parse(out)
	if len(cands) != 2 {
		t.Fatalf("候选数 = %d: %+v", len(cands), cands)
	}
	// 已知 pid 时认准它。
	if dir, _, ok := Pick(cands, 201); !ok || dir != "/root" {
		t.Errorf("Pick 已知 = %q %v", dir, ok)
	}
	// 不知道时选最新的 shell（pid 大的）。
	if dir, pid, ok := Pick(cands, 0); !ok || pid != 201 || dir != "/root" {
		t.Errorf("Pick 未知 = %q %d %v", dir, pid, ok)
	}
}

func TestParseCommWithParensAndNoShell(t *testing.T) {
	out := "SELF 300\n" +
		"300\t" + stat(300, "sh", 100, 100, 0) + "\t/root\n" +
		"400\t400 (weird (proc)) S 100 400 100 0 -1 0 0 0 0 0 0 0 0 20 0 1 0 999\t/tmp\n"
	if cands := Parse(out); len(cands) != 0 {
		t.Errorf("无 tty 不该是候选: %+v", cands)
	}
	if _, _, ok := Pick(nil, 0); ok {
		t.Error("空候选不该 ok")
	}
}
