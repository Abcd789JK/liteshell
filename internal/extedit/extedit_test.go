package extedit

import "testing"

func TestTracker(t *testing.T) {
	tr := NewTracker([]byte("v1"))
	if tr.Changed([]byte("v1")) {
		t.Error("内容没变不该报变化")
	}
	if !tr.Changed([]byte("v2")) {
		t.Error("内容变了应报变化")
	}
	// 上传成功后标记，同一内容不再重复上传。
	tr.MarkUploaded([]byte("v2"))
	if tr.Changed([]byte("v2")) {
		t.Error("已上传内容不该再报变化")
	}
	if !tr.Dirty([]byte("v3")) || tr.Dirty([]byte("v2")) {
		t.Error("Dirty 判断不对")
	}
}

func TestCodeCandidates(t *testing.T) {
	cands := CodeCandidates(`C:\Users\u\AppData\Local`, `C:\Program Files`)
	if len(cands) < 2 {
		t.Fatalf("候选太少: %v", cands)
	}
	found := false
	for _, c := range cands {
		if c == `C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe` {
			found = true
		}
	}
	if !found {
		t.Errorf("缺用户安装路径: %v", cands)
	}
	if got := CodeCandidates("", ""); len(got) != 0 {
		t.Errorf("空环境应无候选: %v", got)
	}
}

func TestUnixCodeCandidates(t *testing.T) {
	cands := UnixCodeCandidates("/Users/u")
	want := map[string]bool{
		"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code":         true,
		"/Users/u/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code": true,
		"/usr/share/code/code": true,
		"/snap/bin/code":       true,
	}
	for _, c := range cands {
		delete(want, c)
	}
	if len(want) > 0 {
		t.Errorf("缺候选路径: %v（全部 %v）", want, cands)
	}
}

// code.cmd 要能推导到同目录上级的 Code.exe，避免经 cmd.exe 传文件名。
func TestResolveCodePath(t *testing.T) {
	exists := func(p string) bool {
		return p == `C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe`
	}
	got := ResolveCodePath(`C:\Users\u\AppData\Local\Programs\Microsoft VS Code\bin\code.cmd`, exists)
	if got != `C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe` {
		t.Errorf("ResolveCodePath = %q", got)
	}
	// 推导不到 Code.exe 时原样返回，靠文件名净化兜底。
	if got := ResolveCodePath(`D:\tools\code.cmd`, func(string) bool { return false }); got != `D:\tools\code.cmd` {
		t.Errorf("无 Code.exe 应原样返回: %q", got)
	}
	// 非 .cmd/.bat 不动。
	if got := ResolveCodePath("/usr/bin/code", exists); got != "/usr/bin/code" {
		t.Errorf("非批处理应原样返回: %q", got)
	}
}
