package app

import "github.com/egoist/mygo"

// 软件图标（源文件 assets/icon.svg，生成脚本 assets/gen-icon.py）。
// exe 文件图标由 mygo.json 的 icon 字段在构建时嵌入，这里管窗口/任务栏。

// appIconPNG 由入口 main 嵌入后经 Run 传入（embed 不能跨目录引用 assets/）。
var appIconPNG []byte

func setWindowIcon(w *mygo.Window) {
	_ = w.SetIcon(appIconPNG)
}
