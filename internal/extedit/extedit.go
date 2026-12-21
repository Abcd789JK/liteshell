// Package extedit 是「用 VS Code 打开」的支撑逻辑：找 code、判断文件变没变。
package extedit

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Tracker 记住上次上传内容的哈希，判断本地文件有没有新改动。
type Tracker struct{ hash string }

func NewTracker(data []byte) *Tracker { return &Tracker{hash: hash(data)} }

// Changed 内容和上次上传的不一样。
func (t *Tracker) Changed(data []byte) bool { return hash(data) != t.hash }

// Dirty 同 Changed，关标签清理时判断有没有未上传改动。
func (t *Tracker) Dirty(data []byte) bool { return t.Changed(data) }

// MarkUploaded 上传成功后记住这份内容。
func (t *Tracker) MarkUploaded(data []byte) { t.hash = hash(data) }

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CodeCandidates Windows 上 VS Code 的常见安装位置。
func CodeCandidates(localAppData, programFiles string) []string {
	var out []string
	if localAppData != "" {
		out = append(out, localAppData+`\Programs\Microsoft VS Code\Code.exe`)
	}
	if programFiles != "" {
		out = append(out, programFiles+`\Microsoft VS Code\Code.exe`)
	}
	return out
}

// UnixCodeCandidates macOS/Linux 上 VS Code 的常见安装位置。
func UnixCodeCandidates(home string) []string {
	out := []string{
		"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code",
		"/usr/share/code/code",
		"/opt/visual-studio-code/code",
		"/snap/bin/code",
	}
	if home != "" {
		out = append(out, home+"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code")
	}
	return out
}

// ResolveCodePath 把 code.cmd/code.bat 推导成同安装目录的 Code.exe。
// 经 cmd.exe 传文件名时，远程文件名里的 & 等元字符可能被当命令分隔符，
// 直接启动 Code.exe 就没有这一层。推导不到时原样返回，靠文件名净化兜底。
func ResolveCodePath(codePath string, exists func(string) bool) string {
	ext := strings.ToLower(codePath)
	if !strings.HasSuffix(ext, ".cmd") && !strings.HasSuffix(ext, ".bat") {
		return codePath
	}
	sep := "/"
	if strings.Contains(codePath, `\`) {
		sep = `\`
	}
	dir := codePath[:strings.LastIndex(codePath, sep)]
	for _, cand := range []string{
		dir + sep + "Code.exe",
		dir[:strings.LastIndex(dir, sep)] + sep + "Code.exe", // bin\code.cmd -> 上级 Code.exe
	} {
		if exists(cand) {
			return cand
		}
	}
	return codePath
}

// FindCode 找 VS Code 可执行文件：先 PATH 里的 code（.cmd 推导成 Code.exe），
// 再常见安装位置。
func FindCode() string {
	if p, err := exec.LookPath("code"); err == nil {
		return ResolveCodePath(p, func(c string) bool {
			_, err := os.Stat(c)
			return err == nil
		})
	}
	home, _ := os.UserHomeDir()
	cands := append(CodeCandidates(os.Getenv("LOCALAPPDATA"), os.Getenv("ProgramFiles")),
		UnixCodeCandidates(home)...)
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// Command 拼启动 VS Code 的命令，.cmd/.bat 要经 cmd.exe。
func Command(codePath, file string) *exec.Cmd {
	ext := strings.ToLower(filepath.Ext(codePath))
	if ext == ".cmd" || ext == ".bat" {
		return exec.Command("cmd", "/c", codePath, file)
	}
	return exec.Command(codePath, file)
}
