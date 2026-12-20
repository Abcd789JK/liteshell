# 第三方许可

## Lucide

`icons_lucide.go` 中的图标取自 Lucide 官方仓库
<https://github.com/lucide-icons/lucide> 的 `icons/` 目录
（`https://raw.githubusercontent.com/lucide-icons/lucide/main/icons/<name>.svg`），
只保留所用图标的路径数据，未做图形修改。所用图标如下：

| 变量 | Lucide 图标 |
| --- | --- |
| `iconBack` | `arrow-left` |
| `iconForward` | `arrow-right` |
| `iconUp` | `arrow-up` |
| `iconRefresh` | `refresh-cw` |
| `iconHome` | `house` |
| `iconUpload` | `upload` |
| `iconDownload` | `download` |
| `iconNewFile` | `file-plus` |
| `iconNewDir` | `folder-plus` |
| `iconRename` | `pencil` |
| `iconTrash` | `trash` |
| `iconCopy` | `copy` |
| `iconFolder` | `folder` |
| `iconFile` | `file` |
| `iconGear` | `settings` |
| `iconSearch` | `search` |
| `iconServer` | `server` |
| `iconPlus` | `plus` |
| `iconClose` | `x` |
| `iconSortAsc` | `arrow-up-narrow-wide` |
| `iconSortDesc` | `arrow-down-wide-narrow` |
| `iconKey` | `key-round` |
| `iconChevR` | `chevron-right` |
| `iconChevD` | `chevron-down` |
| `iconRestore` | `rotate-ccw` |
| `iconConnect` | `play` |
| `iconEnter` | `corner-down-left` |
| `iconHistory` | `history` |
| `iconPlug` | `plug` |
| `iconUnplug` | `unplug` |

Lucide 许可全文（取自官方仓库 `LICENSE`；其中部分图标源自 Feather 项目，
附带 MIT 许可一并保留）：

```text
ISC License

Copyright (c) 2026 Lucide Icons and Contributors

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

---

The following Lucide icons are derived from the Feather project:

airplay, alert-circle, alert-octagon, alert-triangle, aperture, arrow-down-circle, arrow-down-left, arrow-down-right, arrow-down, arrow-left-circle, arrow-left, arrow-right-circle, arrow-right, arrow-up-circle, arrow-up-left, arrow-up-right, arrow-up, at-sign, calendar, cast, check, chevron-down, chevron-left, chevron-right, chevron-up, chevrons-down, chevrons-left, chevrons-right, chevrons-up, circle, clipboard, clock, code, columns, command, compass, corner-down-left, corner-down-right, corner-left-down, corner-left-up, corner-right-down, corner-right-up, corner-up-left, corner-up-right, crosshair, database, divide-circle, divide-square, dollar-sign, download, external-link, feather, frown, hash, headphones, help-circle, info, italic, key, layout, life-buoy, link-2, link, loader, lock, log-in, log-out, maximize, meh, minimize, minimize-2, minus-circle, minus-square, minus, monitor, moon, more-horizontal, more-vertical, move, music, navigation-2, navigation, octagon, pause-circle, percent, plus-circle, plus-square, plus, power, radio, rss, search, server, share, shopping-bag, sidebar, smartphone, smile, square, table-2, tablet, target, terminal, trash-2, trash, triangle, tv, type, upload, x-circle, x-octagon, x-square, x, zoom-in, zoom-out

The MIT License (MIT) (for the icons listed above)

Copyright (c) 2013-present Cole Bemis

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## 字体

LiteShell 不打包、不分发任何字体文件（仓库与发布包内无 ttf/otf/woff，
框架 MyGo 亦未内嵌字体）。界面、终端、编辑器全部使用操作系统自带字体：
界面为系统默认字体，等宽文字用系统 `monospace` 别名解析到的本机等宽字体，
终端默认同样是系统等宽字体。设置里终端字体是自由填写的字体名，
只是按名字引用用户本机已安装的字体（如 Windows 自带的 Consolas、
Cascadia Mono），不随程序分发，商用无字体授权问题。
以后若打包开源字体，必须是 OFL/Apache 等可商用许可并在此登记。
