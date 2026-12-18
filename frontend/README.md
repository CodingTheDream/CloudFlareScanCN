# frontend/dist 说明

这里**不是前端源码**，而是从上游官方 V5.0 发布包中取回的构建产物。

- **来源**：上游 Release [V5.0](https://github.com/xiaolin-007/CloudFlareScan/releases/tag/V5.0) 中的
  `CloudFlareScan-V5.0-windows-amd64.exe.zip`
  （SHA-256 `461807d105cea309467ead613d5eb5129e794f3f1341c277c6b6019b948e3fdb`，已与 GitHub 记录的摘要比对一致）。
  2026-12-18 按 Go `embed.FS` 文件表静态取出，全程未运行该程序。
- **内容**：`index.html`、`assets/index-814ff2ac.js`（Vue 3 + Vite 打包，已压缩）、`assets/index-e8c385c6.css`。
- **为什么没有源码**：上游仓库只上传了 Go 后端，`package.json` 和 `src/` 都不在仓库里，
  所以这里无法用 npm 重新构建；要改界面只能直接修改压缩后的 JS（很小，约 80KB，其中应用代码在后三分之一）。
- **许可**：上游仓库采用 MIT 协议（见根目录 `LICENSE`），本目录内容沿用同一协议，版权归上游作者。
- **完整性**：根目录 `.gitattributes` 对本目录关闭了换行符转换，保证文件与发布包逐字节一致。
