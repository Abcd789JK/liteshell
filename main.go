// LiteShell 入口：图标嵌入在这里（assets/ 在仓库根），界面在 internal/app。
package main

import (
	_ "embed"

	"github.com/Abcd789JK/liteshell/internal/app"
)

//go:embed assets/icon-256.png
var iconPNG []byte

func main() {
	app.Run(iconPNG)
}
