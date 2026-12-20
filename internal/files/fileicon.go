package files

import (
	"os"
	"path"
	"strings"
)

// IconCategory 按扩展名给文件分图标类别，界面按类别着色。
func IconCategory(name string, isDir bool, mode os.FileMode) string {
	if isDir {
		return "folder"
	}
	lower := strings.ToLower(name)
	switch lower {
	case "dockerfile", ".env", ".gitignore", ".bashrc", ".profile":
		return "config"
	case "makefile":
		return "code"
	}
	if strings.HasPrefix(lower, "id_") || strings.HasSuffix(lower, "_rsa") ||
		strings.HasSuffix(lower, "_ed25519") || strings.HasSuffix(lower, "_ecdsa") {
		return "key"
	}
	ext := path.Ext(lower)
	// 双扩展名压缩包先认尾巴。
	for _, suf := range []string{".tar.gz", ".tar.xz", ".tar.bz2", ".tar.zst"} {
		if strings.HasSuffix(lower, suf) {
			return "archive"
		}
	}
	switch ext {
	case ".yaml", ".yml", ".json", ".toml", ".ini", ".conf", ".cfg", ".env", ".service", ".xml":
		return "config"
	case ".sh", ".bash", ".zsh", ".fish":
		return "script"
	case ".go", ".py", ".js", ".ts", ".html", ".css", ".c", ".h", ".cpp", ".rs", ".java", ".php", ".rb", ".lua", ".sql":
		return "code"
	case ".zip", ".tar", ".gz", ".xz", ".bz2", ".zst", ".7z", ".rar", ".deb", ".rpm", ".iso":
		return "archive"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".bmp":
		return "image"
	case ".md", ".txt", ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".csv":
		return "doc"
	case ".log":
		return "log"
	case ".pem", ".key", ".crt", ".cer", ".p12", ".pub":
		return "key"
	}
	if mode&0o111 != 0 {
		return "exec"
	}
	return "file"
}
