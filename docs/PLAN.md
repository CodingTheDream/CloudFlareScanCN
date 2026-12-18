# CloudFlareScanCN 改进计划

> 本文档随开发进度更新。最后更新：2026-12-18

## 1. 背景

- 本仓库是 [CodingTheDream/CloudFlareScanCN](https://github.com/CodingTheDream/CloudFlareScanCN)，fork 自
  [xiaolin-007/CloudFlareScan](https://github.com/xiaolin-007/CloudFlareScan)（MIT 协议）。
- 目标：做**面向中国大陆用户**的 Cloudflare 优选 IP 体验。只改 Go/Wails 桌面版（V5.0）的后端；前端界面除品牌文字外保持原样；Python 版不动。
- 现状问题：
  1. 仓库缺少前端源码，`go build` 直接失败（`main.go` 的 `//go:embed all:frontend/dist` 找不到文件）。
  2. 扫描对所有网段**平均取样**（把网段拆成约 6000 个 /24，每个取相同数量的随机 IP），
     落在邻近机房的网段只占极小比例，很难扫到；大量时间浪费在不可达的网段上。
  3. 延迟用 TCP 建连耗时度量，在存在透明代理或中间设备的网络上不反映真实链路。

## 2. 实测结论（2026-12-18，本机，Cloudflare 识别来源地为 CN）

对 27 个 Cloudflare IPv4 网段按 /16 分块，每块随机采样 16 个 IP，共 688 个：

| 观察项 | 结果 |
|---|---|
| 真正可达 | 248 / 688（36%） |
| 机房分布 | 新加坡 53、洛杉矶 51、圣何塞 48、法兰克福 47、阿姆斯特丹 30、东京 14、丹佛 5、**香港 0** |
| 机房由网段决定 | `172.64.229.0/24` → 东京（14/14）；`8.35.211.0/24`、`188.164.248.0/24`、`172.64.128.0/18` → 新加坡；`104.16`–`104.19` → 美西；`104.21`、`104.24`–`104.27`、`172.65`–`172.67` → 欧洲 |
| 延迟迟失真 | TCP 建连一律 1–12 ms；ICMP 实测新加坡 65 ms、洛杉矶 147 ms、法兰克福 176 ms、阿姆斯特丹 200 ms |

由此得到两个判断：

- **「地区里没有香港」不是软件缺陷**：界面上的地区来自扫描结果，这条线路上没有 IP 落到香港机房。
- **可以直接找邻近 IP**：既然机房由网段决定，先探测出「本线路的网段→机房」关系，再只对邻近网段密集扫描即可。

## 3. 方案

### 3.1 恢复可构建

- 把从官方 V5.0 发布包静态取出的前端产物放回 `frontend/dist/`，并替换其中的上游品牌信息（来源、原始哈希与修改明细见 `frontend/README.md`）。
- `wails.json` 去掉 npm 相关命令（仓库里没有 `package.json`），输出文件名改为 `CloudFlareScanCN` 以便与官方 exe 区分。
- `.gitattributes`：Go 文件固定 LF；`frontend/dist` 关闭换行符转换，保持字节原样。
- `.gitignore`：忽略构建产物与 `wails build` 自动生成的 `frontend/wailsjs/`。

### 3.2 扫描器改造（`measure.go`、`scanner.go`、`app.go`、`speedtest.go`）

1. **真实延迟**：`measureIP` 依次完成建连（2 秒超时）→ TLS 握手（3 秒）→ 请求 `/cdn-cgi/trace`（3 秒），
   延迟 = 发出请求到读完响应头的往返毫秒数，约等于 ping 往返，并包含丢包重传的影响。
2. **剔除不可达**：任一步失败、超时，或状态码不是 200，或响应体里没有 `colo=`，该 IP 直接丢弃，不进入结果。
3. **并发模型**：固定 worker 池；`Stop()` 取消 context，进行中的连接立即中断。
   context 在构造 `Scanner` 时创建，扫描开始前调用 `Stop()` 也不会被吞掉。
4. **进度回调节流**：至少间隔 200 毫秒上报一次，阶段结束时上报最终值。
5. **`app.go` 加锁**：互斥锁保护 `scanning`、`speedTesting`、`lastScanResults`、`currentScanner` 等状态字段。
6. **`speedtest.go` 小修**：地址拼接用 `net.JoinHostPort`；TLS 端口集合补全为 443/2053/2083/2087/2096/8443。
7. **提示**：选到 Cloudflare 的明文端口时，扫描开始前在日志里说明度量依赖 TLS、可能扫不到结果。

### 3.3 邻近优先扫描（`probe.go`、`ipgen.go`）

1. **网块**：把 IPv4 网段按 /20 切成 382 个网块（比 /20 更小的网段保持原样）。
2. **探测**：每个网块随机取 3 个 IP，测量可达性、机房与延迟；结果按端口缓存在内存里 10 分钟。
   探测被停止时不写缓存，日志如实写「线路探测已中断」。
3. **网块分类**：可达数为 0 → 跳过；命中邻近机房的探测数 ≥ 1 → 邻近；其余 → 普通。
   邻近机房集合：HKG、MFM、TPE、KHH、NRT、HND、KIX、NGO、FUK、CTS、OKA、ICN、SIN、KUL、BKK、DMK、MNL、SGN、HAN、CGK、DPS。
4. **扫描计划**（纯函数）：
   - 邻近网块取 `max(128, 8 × v4Sample × /24 数)` 个 IP，不超过网块容量；容量不超过一个 /24 的小网块直接全量扫描；
   - 普通网块取 `v4Sample × /24 数` 个，与原来每个 /24 取 `v4Sample` 个的总量一致；
   - 邻近 IP 总量上限 20000，超过时按比例缩减（每个网块至少 1 个）；
   - 先扫邻近网块、后扫普通网块，同类内部打乱顺序；
   - 没有任何可达网块时，兜底退回原来的全量随机采样。
5. **日志**：输出线路探测摘要（各邻近机房的网块数与中位延迟、其余机房合并一行、跳过的网块数）、扫描计划，
   扫描结束后输出各邻近机房的结果数与中位延迟。
6. **IPv6** 沿用原来的单阶段流程，但同样使用新的度量方式。

### 3.4 不做的事

- 不放开扫描/测速数量上限——上游作者在 issue #20 说明 Cloudflare 对频繁扫描会封控来源 IP。
- 不修改前端的逻辑，界面布局保持原样。
- 不动 Python 版。

### 3.5 fork 的品牌信息

- 窗口标题为 `CloudFlare Scan CN - V5.0.1`。`wails.json` 里的名称、作者、公司、产品名与版权改为本 fork 的信息，版权一行同时保留上游作者署名。CN 版基于上游 V5.0，版本号从 5.0.1 开始。
- 前端产物只改了三处文字：页首链接指向本 fork（`CodingTheDream ⭐ GitHub`），页首标题加一个 `CN` 上标，页面标题改为 `CloudFlare Scan CN`。
- 应用图标换成中性的「CN」图标（`build/appicon.png`，可用 `build/make-icon.ps1` 重新绘制；`build/windows/icon.ico` 由 `wails build` 从它自动生成），不再使用上游作者的个人标志。
- 保持不变的：`LICENSE`（上游版权声明，MIT 协议要求保留）、文档里「fork 自上游」的出处说明、`CloudFlareScan.py`（上游的旧版脚本，原样保留，本 fork 不维护）。

## 4. 实测对比

同一条大陆线路、相同参数（IPv4、端口 443、并发 150、延迟上限 220、V4 采样 1）。原版为上游 `main` 的代码，新版为本分支。

| 指标 | 原版 | 新版·首次扫描（含探测） | 新版·10 分钟内再次扫描 |
|---|---|---|---|
| 耗时 | 134.6 秒 | 59.6 秒 | 42.7 秒 |
| 进入结果的 IP | 5953 个 | 2824 个 | 2799 个 |
| 其中实际不可达（原版记为「未知地区」） | 3682 个 | 0 | 0 |
| 东京 NRT | 3 个 | 98 个 | 122 个 |
| 新加坡 SIN | 101 个 | 1178 个 | 1174 个 |
| 延迟数值 | 全是几毫秒（失真） | 新加坡 118 ms、东京 136 ms | 新加坡 102 ms、东京 137 ms |

另外两项验证：

- **停止响应**：在扫描进行到第 5 秒、第 15 秒时调用停止，`Run()` 都在 0.00 秒内返回，并保留已扫到的结果（610 个 / 1516 个）。
- **界面端到端**：用 `wails build` 产出的 exe，通过 Windows 界面自动化点击「IPv4 扫描」，
  探测 21.4 秒，跳过 212 个不可达网块，扫描 4632 个 IP，找到 3078 个可用 IP（新加坡 1275 个、东京 120 个），结果中没有「未知地区」。

## 5. 步骤与状态

| # | 步骤 | 状态 |
|---|---|---|
| 1 | 建分支、取回前端、补 `.gitignore` / `.gitattributes`、调整 `wails.json`、验证可编译 | 已完成 |
| 2 | 扫描器改造：真实延迟、剔除不可达、worker 池与停止、进度节流、状态加锁 | 已完成 |
| 3 | 邻近优先扫描：探测 → 计划 → 扫描，含缓存与日志 | 已完成 |
| 4 | 独立代码审查并处理发现 | 已完成（无高危问题；1 个中等、3 个低级问题均已处理） |
| 5 | 本机实测并与原版对比 | 已完成 |
| 6 | `wails build` 正式构建与界面端到端验证，更新 README 与本文档 | 已完成 |
| 7 | fork 收尾：替换品牌信息（界面、窗口标题、图标、文件属性），重写 README，更新前端说明 | 已完成（新构建已截图验证） |
| 8 | 提交、推送到 fork | 已完成（2026-12-18，四笔提交已合并到 `main` 并推送） |

## 6. 验证方式

- `go vet ./...`、`gofmt -l .`、`go test ./...` 全部通过。
- 单元测试（不访问外部网络）：`TestParseColoFromBody`、`TestMeasureIP`、`TestIsTLSPort`、`TestSplitIPv4Blocks`、
  `TestClassifyBlock`、`TestBuildScanPlan`、`TestProbeCache`、`TestStopBeforeRun`、`TestIsNearbyColo`。
- 实测用例 `TestLiveIPv4Scan` 默认跳过，设置 `CFSCAN_LIVE=1` 后在真实线路上跑一次完整扫描并打印日志，
  供人工查看：`CFSCAN_LIVE=1 go test -count=1 -run TestLiveIPv4Scan -v .`。
- 构建与界面验证：`wails build` 后运行 `build/bin/CloudFlareScanCN.exe`。

## 7. 已知事项与后续可选项

- **竞态检测未运行**：`go test -race` 需要 C 编译器，本机未启用 cgo。并发部分经过独立代码审查，但没有用检测器实跑。
- **探测阶段进度条**：进度按阶段各自计数，探测结束、开始正式扫描时进度条会从 0 重新计。
- **邻近机房集合是固定的**：写在 `probe.go` 的 `nearbyColos` 里，界面上不能调整。
- **缓存只在内存里**：重启程序后首次扫描会重新探测（约 20 秒）。
- **IPv6 没有做邻近优先**：只享受了新的度量方式。
- **测速部分基本未改**：地区测速与完全测速的逻辑保持原样，只修了 TLS 端口判断。
- **界面只能打补丁**：前端是取回的压缩产物，较大的界面改动需要重写带源码的前端（调用契约见附录）。
- **exe 文件属性里「产品名 / 产品版本」为空**：`wails build` 默认生成的版本信息在 Windows 属性对话框里只显示文件版本、公司、版权和描述，上游的官方 exe 也是如此，没有改动。
- 网段与机房的对应关系会随 Cloudflare 调度和运营商路由变化，所以采用「先探测再扫描」而不是写死网段表。

## 附录：前端与后端的调用契约

前端产物：`frontend/dist/assets/index-814ff2ac.js`（Vue 3 + Vite 打包，单行，约 80KB；运行时占前约 66K 字符，应用组件在其后）。本仓库的副本只比官方产物多了 3.5 节列出的三处文字修改，下面的锚点均不受影响。

**调用的后端方法**（均为 `app.go` 中 `App` 的导出方法，本次全部保持签名不变）：

| 方法 | 前端传入的实参 |
|---|---|
| `StartScan(version, port, maxWorkers, latencyThreshold, v4Sample, v6Sample)` | `4` 或 `6`；端口下拉框（默认 443）；线程默认 150；延迟上限默认 220；V4 采样默认 1；V6 采样默认 100。设置持久化在 localStorage 的 `cf-scanner-settings` |
| `StartRegionSpeedTest(regionCode, maxCount, port)` | 地区码（去空格并转大写）；测速数量（默认 10，界面限制 1–50）；端口 |
| `StartFullSpeedTest(maxCount, port)` | 测速数量；端口 |
| `ExportResults(results, mode)` | 测速结果数组；`"csv"` 或 `"cm"` |
| `StopScan()` / `StopSpeedTest()` | 停止按钮确认后两者都调用 |

**监听的事件**：`log-message(msg)`、`scan-progress(current, total, found, speed)`、`scan-result(result)`、
`scan-completed(results)`、`speed-progress(current, total)`、`speed-completed(results)`。

**地区下拉的来源**：最近一次 `scan-completed` 的结果中 `iataCode` 非空且不为 `UNKNOWN` 的
`code (chineseName)` 去重集合，按输入内容过滤。前端没有写死任何地区列表。

**结果表格**：直接按 `speed-completed` 载荷的顺序渲染（后端已按下载速度降序），用到 `ip`、`chineseName`、
`latencyMs`、`downloadSpeed`、`iataCode`；「复制」是 `navigator.clipboard.writeText(ip)`。

**打补丁时的定位锚点**（在 JS 中均唯一）：

| 位置 | 锚点子串 |
|---|---|
| 地区码输入框 | `placeholder:"输入地区码",class:"input-small"` |
| 「IPv4/IPv6 扫描」调用后端的实参 | `Vl(A,f.value,N.maxWorkers,N.latencyThreshold` |
| 「地区测速」的调用处 | `Ll(A,D,f.value)` |
| 日志里的地区统计 | `地区统计（共 $` |
| 新增按钮的插入位置（第二行按钮开头） | `w("div",Xl,[w("button"` |
