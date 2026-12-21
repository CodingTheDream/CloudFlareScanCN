# CloudFlareScanCN 改进计划

> 本文档随开发进度更新。最后更新：2026-12-18

## 1. 背景

- 本仓库是 [CodingTheDream/CloudFlareScanCN](https://github.com/CodingTheDream/CloudFlareScanCN)，fork 自
  [xiaolin-007/CloudFlareScan](https://github.com/xiaolin-007/CloudFlareScan)（MIT 协议）。
- 目标：做**面向中国大陆用户**的 Cloudflare 优选 IP 体验。只改 Go/Wails 桌面版（V5.0）的后端；前端界面除品牌文字和设置面板里新增的两个输入项（3.6 节）外保持原样；Python 版不动。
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
2. **探测**：每个网块随机取 3 个 IP，测量可达性、机房与延迟；结果按端口缓存在内存里，默认 10 分钟
   （V5.0.4 起可在设置面板里调整，0 表示每次扫描都重新探测，见 3.6 节）。探测被停止时不写缓存，日志如实写「线路探测已中断」。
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
- 除设置面板新增的两个输入项（3.6 节）外，不修改前端的逻辑，界面布局保持原样。
- 不动 Python 版。

### 3.5 fork 的品牌信息

- 窗口标题带版本号，当前为 `CloudFlare Scan CN - V5.0.2`。`wails.json` 里的名称、作者、公司、产品名与版权改为本 fork 的信息，版权一行同时保留上游作者署名。CN 版基于上游 V5.0，版本号从 5.0.1 开始。
- 前端产物里与品牌有关的修改只有三处文字：页首链接指向本 fork（`CodingTheDream ⭐ GitHub`），页首标题加一个 `CN` 上标，页面标题改为 `CloudFlare Scan CN`。（设置面板新增的输入项见 3.6 节。）
- 应用图标换成中性的「CN」图标（`build/appicon.png`，可用 `build/make-icon.ps1` 重新绘制；`build/windows/icon.ico` 由 `wails build` 从它自动生成），不再使用上游作者的个人标志。
- 保持不变的：`LICENSE`（上游版权声明，MIT 协议要求保留）、文档里「fork 自上游」的出处说明、`CloudFlareScan.py`（上游的旧版脚本，原样保留，本 fork 不维护）。

### 3.6 按机房限制扫描范围（V5.0.2 起）

默认的邻近优先扫描除了十来个邻近网块，还会对其余一百多个可达网块做基础采样，这部分占了大约三分之二的测量量；而用户通常只关心东京、新加坡等少数机房。

1. **界面**：设置面板底部增加两行。「只扫描这些机房」是文本框，填三字机房码，逗号分隔（中英文逗号、分号、空白都可以）；
   「只扫前几个邻近机房（0=全部）」是数字框。前端是在压缩产物上打的补丁，明细见 `frontend/README.md`，定位锚点见附录。
2. **优先级**：名单非空时按名单（可以填任意机房码，例如 `LAX`）；名单为空且数字大于 0 时，从探测到的邻近机房里按中位延迟取前 N 个；
   都为空时不限制，行为与 V5.0.1 完全相同。
3. **限定模式下的扫描计划**：探测阶段不变（仍然探测全部网块，缓存里存的是原始探测结果，与设置无关，改设置不用重新探测）；
   探测样本落在选中机房的网块成为目标网块，按邻近网块的规则密集采样；其余可达网块（包括落在别的邻近机房的）全部跳过，
   没有普通网块，也不做兜底的全量随机采样。
4. **日志**：开始扫描前说明按设置只扫哪些机房（前 N 个模式先列出邻近机房的延迟排名）；计划为空时如实写「没有落到 … 的可达网块, 本次不扫描」；
   扫描结束只汇总选中机房的结果；设置的个数多于线路探测命中的邻近机房数时明说，
   例如「设置取前 2 个邻近机房，但线路探测只命中 1 个：HKG (香港)，其余机房跳过」（V5.0.3 起）。
5. **作用范围**：只影响 IPv4 扫描。IPv6 扫描沿用原方式，设置了限制时在日志里提示一句。
6. **后端接口**：`StartScan` 增加 `targetColos string, nearbyTopN int`（V5.0.2 起）和 `probeCacheMinutes int`（V5.0.4 起）三个参数；
   `NewScanner` 的签名不变，新增的 `TargetColos`、`NearbyTopN`、`ProbeCacheTTL` 是 `Scanner` 的可选字段。
7. **结果只含所选机房（V5.0.3 起）**：扫描范围按网块确定，被选中的网块里仍有少量 IP 实际落到别的机房。V5.0.2 及以前这些 IP 会进结果
   （实测名单 `NRT,SIN` 时约 4%，只扫香港的 22 个网块时约 1.4%；真机上出现过「只扫香港、结果里有 4 个地区」）。
   现在它们的测量照做，但不进结果列表、不发给页面、不计入「已发现」，扫描结束时（包括中途停止）写一行
   「所选机房之外的 IP 未计入结果：LAX 18 个，SJC 10 个，SEA 6 个，共 34 个」。不限定范围时行为不变。
8. **线路探测缓存可调（V5.0.4 起）**：缓存的是一份线路探测结果（每个 /20 网块的 3 个样本 IP 落在哪个机房、延迟多少），
   有效期内多次扫描复用的是同一份结果，所以「只扫前 N 个」选出的邻近机房排名和目标网块集合不变
   （网块里具体测哪些 IP 每次仍是随机抽取的）。设置面板增加「线路探测缓存（分钟，0=不缓存）」，
   默认 10 分钟，取值 0～1440；填 0 时每次扫描都重新探测（每次多约 20 秒），探测结果仍会写入缓存，之后把设置改回正数时可复用。
   缓存分钟数经 `probeCacheTTLFor` 换算并钳制，传给 `Scanner.ProbeCacheTTL`；`cachedProbe` 在有效期 ≤ 0 时直接视为未命中。

### 3.7 多平台构建（V5.0.2 起）

上游的 Release 有 Windows、Linux、macOS、Android 共 7 个安装包，但仓库里没有构建脚本，也没有 CI，包都是作者在本机手工构建的。
本 fork 的情况：

| 平台 | 状态 | 说明 |
|---|---|---|
| Windows amd64 / arm64 | 提供 | 在 Windows 上 `wails build` 与 `wails build -platform windows/arm64`，并用界面自动化验证 |
| Linux amd64 | 提供 | V5.0.3 起由 GitHub Actions 的 `ubuntu-22.04` runner 构建；V5.0.2 的包是在一台 Ubuntu 22.04 服务器的容器里构建的，见下文。只做过无头启动测试 |
| Linux arm64 | 提供 | GitHub Actions 的 `ubuntu-22.04-arm` runner 构建；只核对了文件结构、架构和依赖 |
| macOS | 提供 | GitHub Actions 的 `macos-15-intel` runner 构建 `darwin/universal` 通用包；只核对了文件结构和架构 |
| Android（arm64） | 提供（V5.0.3 起） | GitHub Actions 构建，用正式密钥签名，只保留核心功能、没有导出；在一台安卓真机上跑通了扫描流程。做法见 3.8 节 |

其余平台的安装包由 `.github/workflows/release.yml` 构建：推送 `v*` 标签时自动运行，或在 Actions 页面手动指定标签给已有的 Release 补包
（勾选「试运行」则只构建、不上传）。macOS 任务用的是 Intel 的 Mac runner，因为 2026-12 实测 GitHub 的 arm64 Mac runner 两次排队 15 分钟后被平台取消。

Linux amd64 在 V5.0.2 时的构建方式（2026-12-18；V5.0.3 起和 arm64 一样交给 GitHub Actions，构建矩阵里加了 `ubuntu-22.04` 一行，下面这段留作记录）：

- **构建机**：局域网里一台 1 核、1.9 GB 内存的 Ubuntu 22.04 服务器，上面还跑着别的服务。全程在带资源上限的 Docker 容器里进行
  （内存上限 1 GB、1 个 CPU），主机上不装任何开发库，构建完成后删除容器、镜像和工作目录。
- **环境**：底镜像 `ubuntu:22.04`（glibc 2.35、WebKitGTK 4.0），依赖 `build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.0-dev`，
  Go 1.26.3（SHA-256 与官方一致），Wails v2.15.0。
- **网络**：那台服务器直连不了 Docker Hub 和 GitHub。基础镜像从 Docker Hub 官方拉取，拉取时把服务器的默认路由和 DNS 临时指向旁路由，
  前后共 11 秒（新增一条 metric 更小的默认路由、换上独立的 `resolv.conf`，结束时恢复并核对），镜像摘要与 Docker Hub 官方摘要一致。
  其余依赖直连国内镜像源（阿里云、goproxy.cn）；源码用 git bundle 从开发机传过去。
- **验证**：`ldd` 没有缺失的库；在 `xvfb` 虚拟显示里启动 20 秒不崩溃，收到结束信号后正常退出；`readelf` 显示只要求 GLIBC 2.34，
  依赖 `libwebkit2gtk-4.0.so.37`，与上游的 Linux 包一致。
- **兼容性**：因为链接的是 WebKitGTK 4.0，只适用于带 4.0 的发行版（Ubuntu 22.04、Debian 12 等）。上游的 Linux 包有同样的限制。
  要支持只带 4.1 的新发行版，需要用 `-tags webkit2_41` 另外构建一份。

### 3.8 Android 版（V5.0.3 起）

Wails v2 不支持 Android。上游的 apk 是作者另外用 Kotlin 写的原生应用，源码未公开，没有可以照搬的代码。
这里的做法是让同一套后端和界面在 Android 上跑起来，只保留核心功能（扫描、停止、地区测速、完全测速、复制 IP），不做导出。

- **两个入口，按编译标签分开**：`main_desktop.go`（`!android`，Wails v2，内容就是原来的 `main.go`）和 `main_android.go`（`android`，Wails v3）。
  `app.go`、`scanner.go` 等后端代码两边共用。
- **与界面框架打交道的调用收口成两个方法**：`App.emit`（给前端发事件）和 `App.saveDialog`（另存为对话框），
  桌面与 Android 各有一份实现（`bridge_desktop.go`、`bridge_android.go`），`app.go` 里不再直接出现 Wails v2 的 `runtime` 包。
- **前端不重新打包**：桌面的前端产物按 Wails v2 的调用约定编写，只用到 `window.runtime.EventsOnMultiple`、`EventsOff`
  和 6 个 `window.go.main.App.*` 方法。Android 版在它上面叠三个文件（`android/web/`）：
  - `index.html`：桌面的入口页加上运行时脚本和兼容层，另有一段内联脚本在出错时把信息显示在页面底部（手机上看不到控制台，方便截图反馈）；
  - `shim.js`：用 v3 的运行时模拟出 v2 的 `window.go` 和 `window.runtime`；
  - `android.css`：隐藏「导出结果」按钮和设置里的「导出格式」；另外为手机屏幕做了几处适配（桌面版是按 430 像素宽的窗口设计的）：
    按钮行、页签和「地区码 / 测速数量 / 端口」一行按可用宽度平分（两个固定 180 像素的页签按钮在 360～393 像素宽的手机上会被裁掉）；
    窄于 400 像素时标题字号随宽度缩小（否则会和贴右的「设置」按钮叠在一起）；设置面板里的行和设置项放不下时换行，
    遮罩层可以滚动（面板最宽只有屏宽的 90%，软键盘弹出后高度更紧，否则「保存」按钮会点不到）。
- **事件参数**：v2 把事件参数逐个传给页面的监听函数，v3 在只有一个参数时会把它单独取出来。
  Android 版发事件时始终把参数切片当成一个参数传，兼容层再把数组展开，页面代码不用改。
- **按名调用**：v3 按名调用后端方法用的是「包路径.类型名.方法名」。包路径既不能写死，也不能靠包内测试推断：
  Go 工具链对 main 包固定用 `-p main` 编译，真正的程序里是 `main.App.<方法>`；而 `go test` 把被测包当库编译，
  测试里用反射看到的是模块路径 `cf-scanner.App.<方法>`。第一版按测试结果写死了后者，真机上所有按钮都调用失败。
  现在由程序启动时用反射算出前缀（算法与 v3 登记方法时的完全相同），经 `/service.js` 提供给页面，兼容层从它导入。
- **没有导出**：Android 没有系统的另存为对话框。界面上隐藏了入口，后端的 `saveDialog` 直接返回错误。
- **Gradle 工程**（`android/`）：取自 Wails v3.1.0 官方模板，去掉了 Taskfile 和辅助脚本。
  - Java 包名保持 `com.wails.app`（Wails 的 JNI 入口写死了这个名字），应用标识是 `com.codingthedream.cloudflarescancn`；
  - 只打包 `arm64-v8a`；版本号写在 `android/app/build.gradle` 的 `versionName` / `versionCode` 里，发版时要手动改；
  - `targetSdk` 停在 34：Android 15 起对 35 及以上的应用强制全面屏显示，内容会顶到状态栏和导航栏下面，这里没有做适配；
  - 清单里只声明联网、网络状态和前台服务四个权限（Wails 的桥接代码引用了 androidx.biometric，这个库会自动并入
    USE_BIOMETRIC、USE_FINGERPRINT 两个普通权限，不会弹窗）。
- **对模板的一处修改**：模板把 `/wails/` 路径下的请求一律按 `application/json` 返回。官方前端把运行时从 npm 包打进了脚本，不受影响；
  本项目的入口页要加载 `/wails/runtime.js`，而浏览器对 ES 模块脚本严格检查 MIME 类型，按 JSON 返回会被拒绝、页面白屏。
  所以在 `MainActivity.java` 里改成 `.js` 路径按 `application/javascript` 返回。
- **构建**：在 GitHub Actions 上完成（`release.yml` 的 `android` 任务）：用 NDK 执行
  `go build -buildmode=c-shared -tags production,android` 得到 `libwails.so`（按 16 KB 内存页对齐），再 `gradlew assembleRelease`。
  签名用的是正式密钥（2026-12-19 起）：密钥库是 PKCS12 格式（别名 `cfscan`，RSA 2048，有效期 100 年），以 base64 存在仓库 Secrets 的
  `ANDROID_KEYSTORE_BASE64` 里，口令和别名是另外三项（`ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`）；
  每次运行现解出来，通过工程已有的 `ANDROID_KEYSTORE_*` 环境变量交给 Gradle，日志里打印证书有效期和 SHA-256 指纹（正式证书的指纹是
  `9F:23:E7:E5:15:85:77:34:A0:3D:5D:0B:1E:DD:ED:AB:1B:66:0B:67:AD:D2:0B:40:3C:C6:C6:31:6C:5D:C3:4D`），用来核对发布用的是哪把密钥。
  没有配置这些 Secrets 时只有试运行能继续：退回一把测试密钥（第一次运行时用 `keytool` 生成，随 Gradle 缓存保存）；要上传到 Release 的运行直接失败，
  免得发出不能覆盖升级的包。本地构建没有设置这些环境变量时用调试证书签名。密钥库文件和口令的备份由仓库所有者在本机保管，不在仓库里。
  V5.0.3 之前的测试包是用测试密钥签名的，换到正式包要先卸载。
  Gradle 依赖用 `actions/cache` 缓存，打包最多重试 8 次。Maven Central 会按出口 IP 限流（429），缓存冷的时候要下载全部依赖，
  2026-12-19 发 V5.0.3 时连续 12 次都是 429。当时的缓存键把 `android/app/build.gradle` 算进了哈希，发版改版本号就让缓存失效，
  兜底前缀又写着旧的 `gradle-v2-`，等于每次发版都从头下载。现在的缓存键 `gradle-v4-` 只取决定依赖版本的四个文件（只改版本号时不变），
  `restore-keys` 依次找 `gradle-v4-`、`gradle-v3-`。另外 GitHub 的缓存按引用隔离，只能读到同一分支或默认分支上创建的缓存，
  所以从新标签触发的运行拿不到在开发分支上攒的缓存（V5.0.3 的标签运行就是冷缓存，这次没被限流，1 分 13 秒下完）。
  Android 任务因为 429 失败时：重跑失败的任务（会换一台 runner），或者从一个已经跑过 Android 任务的分支手动运行工作流并填上标签
  （非试运行检出的是标签指向的提交，上传会覆盖同名资产）。彻底的办法是给 Gradle 配一个 Maven Central 的镜像，这要用户决定。
  2026-12-21 发 V5.0.4 时的实际情况印证了一点：`main` 上第一次试运行也是冷缓存，8 次重试全部 429；`gh run rerun <run> --failed` 重跑一次
  （换到另一台 runner 的出口 IP）就成功了，并把缓存保存到了 `main`。此后标签触发的运行能从默认分支 `main` 的缓存恢复（打包 25 秒完成）。
  所以以后发版：先把 `main` 推上去并在 `main` 上试运行一次（失败就重跑），让 `main` 有一份 Gradle 缓存，再打标签。
- **依赖影响**：Wails v3 v3.1.0 要求 Go 1.26，`go.mod` 的版本要求随之从 1.25 提到 1.26；`x/net`、`x/sys`、`x/text`、`x/crypto` 被一并升级。
  升级后桌面版重新构建并做过界面回归（2026-12-19），Linux arm64 和 macOS 的 CI 构建也通过。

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

V5.0.2 限定扫描范围的实测（同一条线路、参数相同，用界面自动化操作正式构建的 exe）：

| 设置 | 测量的 IP 数 | 耗时 | 结果 |
|---|---|---|---|
| 两项留空（不限制） | 4524 | 36 秒 | 3126 个（新加坡 1253、东京 136） |
| 名单 `NRT,SIN` | 2042 | 16 秒 | 1468 个：新加坡 1273、东京 138，另有 57 个落在圣何塞、洛杉矶、圣迭戈 |
| 只填 2（前两个邻近机房） | 2042 | 15 秒 | 1463 个（新加坡 1276、东京 122） |
| 名单 `hkg, mfm`（这条线路上没有） | 0 | 约 1 秒 | 0 个，提示没有落到这些机房的可达网块，没有兜底 |

V5.0.3 起，限定模式下落在所选机房之外的 IP 不计入结果：上表两个限定用例的结果会分别少 57 个和 65 个，地区统计里只剩所选机房。
发布 V5.0.3 前用正式构建的 exe 复测（2026-12-19）：名单 `NRT,SIN` 时结果 1424 个（新加坡 1259、东京 165），另有 5 个落在洛杉矶，
日志写明未计入；个数填 9 时线路只探测到 2 个邻近机房，日志提示「设置取前 9 个邻近机房，但线路探测只命中 2 个」，结果只含这两个机房。
耗时不含首次扫描约 21 秒的线路探测（四次扫描都在探测缓存 10 分钟的有效期内）。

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
| 8 | 提交、推送到 fork | 已完成（2026-12-18，四笔提交已合并到 `main` 并推送，并发布了 GitHub Release V5.0.1） |
| 9 | 按机房限制扫描范围：设置面板两个输入项、后端限定模式、测试与界面验证 | 已完成（2026-12-18） |
| 10 | 发布 V5.0.2：提交、推送、GitHub Release | 已完成（2026-12-18） |
| 11 | 多平台：Linux amd64 构建、无头启动测试、追加到 V5.0.2 Release | 已完成（2026-12-18） |
| 12 | 发布工作流：GitHub Actions 构建 Linux arm64 与 macOS 通用包，追加到 V5.0.2 Release | 已完成（2026-12-18） |
| 13 | Android 版（Wails v3 加前端兼容层，见 3.8 节）：后端拆分、兼容层、Gradle 工程、CI 任务 | 已完成（2026-12-19，两轮真机测试后合并到 `main`） |
| 14 | 限定范围时结果只含所选机房，邻近机房不足时日志明说（V5.0.3，见 3.6 节） | 已完成（2026-12-19） |
| 15 | 发布 V5.0.3：Android 正式签名密钥、Linux amd64 改由 Actions 构建、合并 `android` 分支并打标签 | 已完成（2026-12-19，`main` 快进合并，Release 含六个包） |
| 16 | 线路探测缓存可在设置里调整（0=每次重新探测），发 V5.0.4（见 3.6 节第 8 项） | 已完成（2026-12-21，Release 含六个包） |

## 6. 验证方式

- `go vet ./...`、`gofmt -l .`、`go test ./...` 全部通过。
- 单元测试（不访问外部网络）：`TestParseColoFromBody`、`TestMeasureIP`、`TestIsTLSPort`、`TestSplitIPv4Blocks`、
  `TestClassifyBlock`、`TestBuildScanPlan`、`TestProbeCache`、`TestStopBeforeRun`、`TestIsNearbyColo`、
  `TestParseColoList`、`TestResolveScanScope`、`TestPlanIPsOrFallback`（分类与计划两个测试各含限定模式的子用例）；
  V5.0.3 新增 `TestHandleScanResultRestrictedScope`、`TestHandleScanResultUnrestricted`（限定模式下机房外的结果不进列表、不上报、不计数）、
  `TestFormatExcludedResults`、`TestFormatTopNScopeLine`、`TestLogScanScopeTopNMoreThanRanked`（两行日志的文案与排序）。
  V5.0.4 扩充 `TestProbeCache`（有效期为 0 或负数时不复用缓存），新增 `TestProbeCacheTTLFor`（分钟数换算与上下限）。
- 实测用例 `TestLiveIPv4Scan` 默认跳过，设置 `CFSCAN_LIVE=1` 后在真实线路上跑一次完整扫描并打印日志，
  供人工查看：`CFSCAN_LIVE=1 go test -count=1 -run TestLiveIPv4Scan -v .`。
- 构建与界面验证：`wails build` 后运行 `build/bin/CloudFlareScanCN.exe`。
- Linux 包的验证：在构建容器里用 `ldd` 确认动态库齐全，再用 `xvfb-run -a timeout 20 ./CloudFlareScanCN` 做无头启动测试
  （退出码 124 表示程序运行到超时被结束，没有崩溃）；另外用 `readelf -V` 确认 GLIBC 版本要求和 WebKitGTK 的 soname。
- CI 构建的包：下载后用 Python 的 zipfile 读出可执行文件做静态核对——ELF 头里的架构（x86-64 / AArch64）、GLIBC 版本、
  WebKitGTK 的 soname；macOS 包解析通用二进制头，确认同时含 x86_64 和 arm64 两个完整切片，并读取 `Info.plist` 的名称与版本。
- Android：本机没有 NDK，只做不依赖 cgo 的检查——`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go vet ./...` 和同样的 `go build`；
  带 cgo 的完整编译在 GitHub Actions 上完成。单元测试 `TestServiceScriptExposesBoundServiceName`、`TestAndroidShimUsesServiceScript` 核对
  `/service.js` 交出的方法全名前缀和兼容层的登记情况（只能核对算法，原因见 3.8 节），
  `TestAndroidIndexReferencesExistingFiles` 核对 Android 入口页引用的资源文件都存在。
  推送前还要跑 `GOOS=android GOARCH=arm64 CGO_ENABLED=0 go vet ./...`，它能在本机发现只影响 Android 的语法和类型错误。
- Android 页面的本机模拟（2026-12-19，第一轮真机测试之后补的）：用无头 Chrome 按手机尺寸打开一个本地服务器拼出来的页面——
  入口页、兼容层、样式取自 `android/web`，业务脚本取自 `frontend/dist`，`/service.js` 和 `/wails/runtime.js` 换成模拟实现，
  后端方法由模拟实现按真实的数据格式发事件。检查了 320～430 像素五种宽度下没有横向溢出、按钮都在屏幕内、标题不与「设置」重叠、
  设置面板每行不出界；模拟软键盘把可视高度压到 300～530 像素时「关闭」「保存」都点得到；
  并走了一遍扫描、地区测速、停止任务，确认兼容层转发的方法名和参数正确、事件能驱动界面更新。它覆盖不到的是
  Wails 在 Android 上的真实传输层（Java 桥接、事件下发）和系统行为，这些仍要真机确认。
  下载 apk 后用 Python 的 zipfile 静态核对：`lib/arm64-v8a/libwails.so`、`classes.dex`、`AndroidManifest.xml` 都在包里，
  并在共享库里搜索入口页和兼容层的内容；用 `keytool -printcert -jarfile` 读出签名证书的指纹，与 3.8 节的正式证书指纹比对。
  真机上两轮测试的结果见第 7 节。
- V5.0.3 发布后把 Release 上由 CI 构建的四个产物下载回来核对过：SHA-256 与 GitHub 记录的一致；apk 的签名证书指纹与正式证书一致，
  清单里的包名、versionCode 50003、versionName 5.0.3、targetSdk 34 都对，共享库按 16 KB 内存页对齐；Linux 两个包的架构（没有搞反）、
  GLIBC 2.34、WebKitGTK 4.0 和可执行位，macOS 包的两个架构切片和 Info.plist 里的版本 5.0.3 都符合。
- V5.0.4 的真实线路验证（2026-12-21，本机 x64 正式构建，界面自动化）：设置「线路探测缓存」为 0 后连续两次 IPv4 扫描，
  日志都出现「正在进行线路探测」和「线路探测完成」（耗时 17.3 秒、18.0 秒），没有「线路探测缓存命中」；
  改回 10 后再扫一次，日志为「线路探测缓存命中 (端口: 443, 0 分钟前探测), 直接复用探测结果」，没有重新探测。
  发布后把 Release 上由 CI 构建的四个产物下载回来核对：SHA-256 与 GitHub 记录一致；apk 的签名证书指纹与正式证书一致，
  包名、versionCode 50004、versionName 5.0.4、targetSdk 34 都对，共享库含 `probeCacheMinutes` 等字符串且按 16 KB 对齐；
  Linux 两个包的架构、GLIBC 2.34、WebKitGTK 4.0 和可执行位，macOS 包的两个架构切片与 Info.plist 里的版本 5.0.4 都符合。
- 设置面板的界面验证：正式构建不开放 WebView2 调试端口，改用 Windows 界面自动化（`UIAutomationClient`）操作真实窗口——
  打开设置、填入各个输入项、保存后重新打开核对是否持久化，再分别以「名单」「前 N 个」「两项留空」「名单不命中」四种设置各跑一次 IPv4 扫描并核对日志。
  V5.0.4 另外验证「线路探测缓存」填 0 时连续两次扫描都会重新探测、填 10 时第二次命中缓存。

## 7. 已知事项与后续可选项

- **竞态检测未运行**：`go test -race` 需要 C 编译器，本机未启用 cgo。并发部分经过独立代码审查，但没有用检测器实跑。
- **探测阶段进度条**：进度按阶段各自计数，探测结束、开始正式扫描时进度条会从 0 重新计。
- **邻近机房集合是固定的**：写在 `probe.go` 的 `nearbyColos` 里（21 个）。「只扫前几个」从这个集合里选；要扫集合之外的机房（例如洛杉矶），用名单方式。
  线路探测在邻近机房里只命中一个时，「前 N 个」就只取到这一个（手机流量线路上常见：只命中香港，其余都落到美国），日志会写明。
- **限定模式按网块取 IP**：一个 /20 网块里少量 IP 会落到别的机房（实测名单 `NRT,SIN` 时约 4% 落到美西）。V5.0.3 起这些 IP 不计入结果（见 3.6 节），但测量它们的时间仍然花掉。
- **Linux 包没有在真实桌面上验证过**：只做了无头启动测试（程序能启动、不崩溃），没有在真实的 Linux 桌面上打开界面操作。
- **Linux 包只支持 WebKitGTK 4.0**：Ubuntu 24.04、Debian 13、Arch、Fedora 等只带 4.1 的发行版不能运行，需要另构建一份 `webkit2_41` 版本。
- **Linux arm64 与 macOS 包没有运行验证**：只核对了文件结构、架构（通用二进制的两个切片都完整）和依赖版本，没有在真机上启动过。
- **Android 版只在一台真机上验证过**（2026-12-19，两轮）：第一轮暴露了后端方法全名写错的问题，已修复（见 3.8 节）；
  第二轮用户确认可以用了，并跑通了一次限定范围的 IPv4 扫描（探测 382 个网块、测量 2942 个 IP、得到 2408 个结果）。
  没有专门验证的：息屏或切到后台后扫描是否被系统暂停、复制 IP、软键盘弹出时设置面板的实际观感（界面排版和面板已在本机浏览器里按手机尺寸检查过）。
  Wails 官方对 Android 仍标注为实验性。
- **Android 版需要较新的系统 WebView**：运行时和前端用了可选链等较新的语法，老旧的 WebView 会白屏（入口页会显示「加载失败」或「错误」）。
- **Android 版的签名密钥要保管好**：正式密钥只在仓库 Secrets 和所有者的本机备份里各有一份。Secrets 在 GitHub 上读不回来，
  两份都丢了以后的新版本就不能覆盖安装。签名不同的包（例如 V5.0.3 之前的测试包）要先卸载才能装，应用里的设置会丢。
- **限制范围只对 IPv4 生效**：IPv6 扫描没有邻近优先，也不受这两个设置影响。
- **缓存只在内存里**：重启程序后首次扫描会重新探测（约 20 秒）。缓存有效期默认 10 分钟，可在设置里改为 0～1440 分钟，0 表示每次扫描都重新探测。
  重新探测后邻近机房的排名可能变化，但同一个网块落到哪个机房通常比较稳定，重探不一定换机房。
- **IPv6 没有做邻近优先**：只享受了新的度量方式。
- **测速部分基本未改**：地区测速与完全测速的逻辑保持原样，只修了 TLS 端口判断。
- **界面只能打补丁**：前端是取回的压缩产物，较大的界面改动需要重写带源码的前端（调用契约见附录）。
- **exe 文件属性里「产品名 / 产品版本」为空**：`wails build` 默认生成的版本信息在 Windows 属性对话框里只显示文件版本、公司、版权和描述，上游的官方 exe 也是如此，没有改动。
- 网段与机房的对应关系会随 Cloudflare 调度和运营商路由变化，所以采用「先探测再扫描」而不是写死网段表。

## 附录：前端与后端的调用契约

前端产物：`frontend/dist/assets/index-814ff2ac.js`（Vue 3 + Vite 打包，单行，约 80KB；运行时占前约 66K 字符，应用组件在其后）。本仓库的副本相对官方产物的修改见 3.5 节、3.6 节和 `frontend/README.md`；下面的锚点都仍然唯一。

**调用的后端方法**（均为 `app.go` 中 `App` 的导出方法；V5.0.2 起 `StartScan` 多了 `targetColos`、`nearbyTopN` 两个参数，
V5.0.4 起又多了 `probeCacheMinutes`，其余签名不变）：

| 方法 | 前端传入的实参 |
|---|---|
| `StartScan(version, port, maxWorkers, latencyThreshold, v4Sample, v6Sample, targetColos, nearbyTopN, probeCacheMinutes)` | `4` 或 `6`；端口下拉框（默认 443）；线程默认 150；延迟上限默认 220；V4 采样默认 1；V6 采样默认 100；机房名单（默认空字符串）；前 N 个（默认 0）；线路探测缓存分钟数（默认 10，0=每次重新探测）。设置持久化在 localStorage 的 `cf-scanner-settings` |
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
| 设置默认值 | `T={maxWorkers:150,latencyThreshold:220` |
| 保存设置时的写回 | `E.targetColos=`（V5.0.4 新增的缓存在 `E.nearbyTopN=` 之后） |
| 调用后端方法的包装函数 | `function Vl(e,t,s,n,i,o,r,a,u)` |
| 设置面板的页脚（新增设置行插在它之前） | `,w("div",Uc,` |
