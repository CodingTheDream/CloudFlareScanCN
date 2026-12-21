# frontend 目录说明

这里**不是前端源码**。`frontend/dist` 是从上游官方 V5.0 发布包中取回的构建产物，再加上本 fork 的几处小修改。

## 来源

- 上游 Release [V5.0](https://github.com/xiaolin-007/CloudFlareScan/releases/tag/V5.0) 中的
  `CloudFlareScan-V5.0-windows-amd64.exe.zip`
  （SHA-256 `461807d105cea309467ead613d5eb5129e794f3f1341c277c6b6019b948e3fdb`，已与 GitHub 记录的摘要比对一致）。
- 2026-12-18 按 Go `embed.FS` 文件表静态取出，全程未运行该程序。
- 取出时的原始文件（应用下面的修改之前）：

  | 文件 | 大小 | SHA-256 |
  |---|---|---|
  | `index.html` | 735 字节 | `5a49872a136e0e84cbb6e6bad170b51efc8b4797c49645758ce6dff74ac7f9ab` |
  | `assets/index-814ff2ac.js` | 80487 字节 | `8a4731f7023eca0612619dd0fb3f56c5cfd8194cfac1cab82db40a051a579615` |
  | `assets/index-e8c385c6.css` | 8478 字节 | `e8c385c65bb630c0fc92cce0f083efb65ac3f3193417dedfdca15f633fa9cd63` |

- **为什么没有源码**：上游仓库只上传了 Go 后端，`package.json` 和 `src/` 都不在仓库里，所以无法用 npm 重新构建。
  `index-814ff2ac.js` 是 Vue 3 + Vite 的打包产物（已压缩，运行时占前约 66K 字符，应用组件在其后），
  文件名里的哈希对应上游的原始内容，本仓库的文件已在下方位置做过修改。

## 本 fork 的修改

品牌信息（三处文字，字节级替换，不涉及逻辑）：

| 位置 | 原内容 | 现内容 |
|---|---|---|
| `index-814ff2ac.js` 页首链接 | `https://github.com/xiaolin-007/CloudFlareScan`，文字「小琳解说 ⭐ GitHub」 | `https://github.com/CodingTheDream/CloudFlareScanCN`，文字「CodingTheDream ⭐ GitHub」 |
| `index-814ff2ac.js` 页首标题 | `CloudFlare` + ` Scan` | 追加一个上标小字号的 `CN` |
| `index.html` | `<title>CloudFlare Scan</title>` | `<title>CloudFlare Scan CN</title>` |

功能（V5.0.2 起）：设置面板增加「只扫描这些机房」和「只扫前几个邻近机房」两个输入项。改动都在设置组件内部，共五处替换加一条样式规则：

| 位置 | 修改 |
|---|---|
| 设置默认值 | 增加 `targetColos: ""`、`nearbyTopN: 0` |
| 保存设置 | 机房名单去掉首尾空白；「前 N 个」留空或不是数字时按 0 |
| 调用后端 | `StartScan` 的包装函数和调用处多传两个参数 `N.targetColos`、`N.nearbyTopN` |
| 设置面板 | 在「导出格式」一行之后插入两行：名单用文本框，「前 N 个」用带 `number` 修饰的输入框，写法与现有的「线程」等输入框一致 |
| 样式 | `index-e8c385c6.css` 末尾追加 `.settings-input-wide`，让名单输入框占满整行 |

老用户保存在浏览器里的设置没有这两个键，读取时会沿用上面的默认值，行为与之前相同。

功能（V5.0.4 起）：设置面板增加「线路探测缓存（分钟，0=不缓存）」，传给 `StartScan` 的第 9 个参数 `probeCacheMinutes`，共五处替换：

| 位置 | 修改 |
|---|---|
| 设置默认值 | 增加 `probeCacheMinutes: 10` |
| 保存设置 | 取整并限制在 0～1440，留空或不是数字时按 0（与「前 N 个」的写法一致） |
| 调用后端 | `StartScan` 的包装函数和调用处多传一个参数 `N.probeCacheMinutes` |
| 设置面板 | 在「只扫前几个邻近机房」一行之后插入一行，同样用带 `number` 修饰的输入框 |

老用户保存的设置没有 `probeCacheMinutes` 这个键，读取时沿用默认值 10（与之前的缓存行为一致）。

## 修改方法

文件是单行长文本，用脚本做「匹配次数必须恰好为 1」的字节级替换最稳妥，不要手工编辑。
改完后用 `node --input-type=module --check < 文件` 只解析不执行地校验语法，再 `wails build` 实际看效果。
`.gitattributes` 对本目录关闭了换行符转换，换行符不会被动改变。

## 许可

上游仓库采用 MIT 协议（见根目录 `LICENSE`），本目录内容沿用同一协议，版权归上游作者。

界面与后端的调用契约（按钮 ↔ `app.go` 方法、事件名、可打补丁的锚点）见 [`docs/PLAN.md`](../docs/PLAN.md) 的附录。
