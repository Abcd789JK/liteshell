// LiteShell 入口：图标与许可全文嵌入在这里（都在仓库根），界面在 internal/app。
// 许可不做松散文件随包，设置「关于」里查看全文。
package main

import (
	_ "embed"

	"github.com/Abcd789JK/liteshell/internal/app"
)

//go:embed assets/icon-256.png
var iconPNG []byte

//go:embed LICENSE
var licenseText string

//go:embed THIRD_PARTY_LICENSES.md
var thirdPartyLicenses string

func main() {
	app.Run(iconPNG, "LiteShell（MIT）\n\n"+licenseText+"\n\n"+thirdPartyLicenses)
}
