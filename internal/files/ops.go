// 远程命令拼装：打包传输、服务器内复制、快速删除走 SSH exec。
// 所有路径一律单引号转义，防文件名里的空格、引号、$() 注入。
package files

import (
	"path"
	"strings"
)

// ShellQuote 把字符串包成 POSIX shell 单引号字面量。
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// protectedPaths 快速删除直接拒绝的系统关键目录（精确匹配清理后的路径）。
var protectedPaths = map[string]bool{
	"/": true, "/bin": true, "/boot": true, "/dev": true, "/etc": true,
	"/home": true, "/lib": true, "/lib64": true, "/opt": true,
	"/proc": true, "/root": true, "/run": true, "/sbin": true,
	"/srv": true, "/sys": true, "/usr": true, "/var": true,
}

// IsProtectedPath 路径是不是系统关键目录本身（子目录不算，如 /etc/nginx 可以删）。
func IsProtectedPath(p string) bool {
	return protectedPaths[path.Clean(p)]
}

// NoTarMarker 打包命令在服务器没 tar 时输出的标记，调用方据此给人话。
const NoTarMarker = "__LITESHELL_NO_TAR__"

// TarPackCmd 在 dir 里把 name 打成 tmp 处的 tar.gz。没 tar 时输出
// NoTarMarker 并以 127 退出。name 用 -- 隔开，防 - 开头的名字被当选项。
// umask 077：临时包在 /tmp 也不世界可读。
func TarPackCmd(dir, name, tmp string) string {
	return "command -v tar >/dev/null 2>&1 || { echo " + NoTarMarker + "; exit 127; }; " +
		"umask 077; tar -czf " + ShellQuote(tmp) + " -C " + ShellQuote(dir) + " -- " + ShellQuote(name)
}

// TarExtractCmd 把 tmp 处的压缩包解到 dir：先解到 dir 下每次任务独立的
// 随机 staging 目录（mktemp 独占创建，不删用户同名目录、并发不互踩），
// 成功再经中间 tar 文件合并进 dir（目标侧已有目录符号链接会被真实目录
// 替换，不跟随写到目录外），失败清理 staging 不留半解压。不用管道：
// POSIX sh 无 pipefail，管道只取后一个 tar 的 rc 会掩盖前者失败。
// 结论（tar 包内容）：不额外校验包内条目。打包上传的包是用户自己
// 选的本地文件，威胁模型是自伤；但恶意包的符号/硬链接条目在部分
// tar 实现下仍可能把后续条目写出 staging，解来路不明的包前应先
// 自行审查（GNU tar 默认剥绝对路径与 ..，链接条目不在此列）。
func TarExtractCmd(dir, tmp string) string {
	return tarExtractCmd(dir, tmp, "", true)
}

// validTarToken token 只认 hex（调用方随机生成）：它会拼进 staging
// 路径与清理命令的 rm -rf，含 /、.. 或 shell 元字符的 token 能把
// 清理范围带出 dir，必须在拼命令前挡下。
func validTarToken(token string) bool {
	if len(token) < 8 || len(token) > 64 {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func tarExtractCmd(dir, tmp, token string, gzip bool) string {
	extract := "tar -xof "
	if gzip {
		extract = "tar -xozf "
	}
	if token != "" && !validTarToken(token) {
		return "echo 'invalid tar token' >&2; exit 1"
	}
	if token != "" {
		staging := dir + "/.liteshell-staging-" + token
		return "command -v tar >/dev/null 2>&1 || { echo " + NoTarMarker + "; exit 127; }; " +
			"umask 077; staging=" + ShellQuote(staging) + "; mkdir -- \"$staging\" || exit 1; " +
			"merge=$(mktemp " + ShellQuote(dir+"/.liteshell-merge-"+token+".XXXXXX") + ") || { rm -rf -- \"$staging\"; exit 1; }; " +
			extract + ShellQuote(tmp) + " -C \"$staging\" && " +
			"tar -cf \"$merge\" -C \"$staging\" . && " +
			"tar -xof \"$merge\" -C " + ShellQuote(dir) +
			"; rc=$?; rm -rf -- \"$staging\"; rm -f -- \"$merge\"; exit $rc"
	}
	return "command -v tar >/dev/null 2>&1 || { echo " + NoTarMarker + "; exit 127; }; " +
		"umask 077; staging=$(mktemp -d " + ShellQuote(dir+"/.liteshell-staging.XXXXXX") + ") || exit 1; " +
		"merge=$(mktemp " + ShellQuote(dir+"/.liteshell-merge.XXXXXX") + ") || { rm -rf -- \"$staging\"; exit 1; }; " +
		extract + ShellQuote(tmp) + " -C \"$staging\" && " +
		"tar -cf \"$merge\" -C \"$staging\" . && " +
		"tar -xof \"$merge\" -C " + ShellQuote(dir) +
		"; rc=$?; rm -rf -- \"$staging\"; rm -f -- \"$merge\"; exit $rc"
}

// TarExtractCmdToken 同 TarExtractCmd，staging 带任务 token，
// 取消时可用 TarCleanupCmd 精确清理。gzip 按包魔数判定传入，
// 普通 .tar 不带 z。
func TarExtractCmdToken(dir, tmp, token string, gzip bool) string {
	return tarExtractCmd(dir, tmp, token, gzip)
}

// TarCleanupCmd 清理取消解压残留的 staging/merge/临时包。
// token 非 hex 时不拼 rm -rf（防 ../ 带出 dir），只删临时包本身。
func TarCleanupCmd(dir, tmp, token string) string {
	if !validTarToken(token) {
		return "rm -f -- " + ShellQuote(tmp)
	}
	return "rm -rf -- " + ShellQuote(dir+"/.liteshell-staging-"+token) +
		"; rm -f -- " + ShellQuote(dir) + "/.liteshell-merge-" + token + ".* " + ShellQuote(tmp)
}

// CopyCmd 服务器内复制，目录递归。-- 防 - 开头的路径被当选项。
func CopyCmd(src, dst string) string {
	return "cp -r -- " + ShellQuote(src) + " " + ShellQuote(dst)
}

// RmCmd 快速删除。调用方先过 IsProtectedPath，这里只拼命令。
func RmCmd(p string) string {
	return "rm -rf -- " + ShellQuote(p)
}

// IsArchiveName 本地选的文件是不是能解的压缩包（打包上传用）。
func IsArchiveName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz") ||
		strings.HasSuffix(lower, ".tar")
}

// PasteName 粘贴重名时自动改名：name、name 副本、name 副本 2…
// 扩展名保留在最后（config.yaml → config 副本.yaml），
// 点开头文件不拆扩展名（.bashrc → .bashrc 副本）。
func PasteName(name string, exists func(string) bool) string {
	if !exists(name) {
		return name
	}
	base, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		base, ext = name[:i], name[i:]
	}
	cand := base + " 副本" + ext
	for n := 2; exists(cand); n++ {
		cand = base + " 副本 " + itoa(n) + ext
	}
	return cand
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// Stat 查远程路径信息（目录树右键改权限时拿当前权限位）。
func (c *Client) Stat(p string) (Entry, error) {
	info, err := c.c.Stat(p)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{
		Name: info.Name(), Size: info.Size(),
		ModTime: info.ModTime(), IsDir: info.IsDir(), Mode: info.Mode(),
	}
	if e.Name == "" || e.Name == "/" {
		e.Name = p
	}
	return e, nil
}

// Lstat 查远程路径本身（不跟随链接），覆盖确认判类型用。
func (c *Client) Lstat(p string) (Entry, error) {
	info, err := c.c.Lstat(p)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Name: info.Name(), Size: info.Size(), ModTime: info.ModTime(),
		IsDir: info.IsDir(), Mode: info.Mode()}
	if e.Name == "" || e.Name == "/" {
		e.Name = p
	}
	return e, nil
}
