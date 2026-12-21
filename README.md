# CloudFlareScanCN

[![License](https://img.shields.io/github/license/CodingTheDream/CloudFlareScanCN?style=flat-square)](https://github.com/CodingTheDream/CloudFlareScanCN/blob/main/LICENSE)
[![upstream](https://img.shields.io/badge/upstream-xiaolin--007%2FCloudFlareScan%20V5.0-blue?style=flat-square)](https://github.com/xiaolin-007/CloudFlareScan)

Cloudflare 优选 IP 扫描测速工具（IPv4 / IPv6）的大陆版。基于 [xiaolin-007/CloudFlareScan](https://github.com/xiaolin-007/CloudFlareScan) V5.0 桌面版（Go + Wails），界面与操作方式基本不变，改动主要在后端；设置面板多了两个限制扫描范围的输入项。另有 Android 版（arm64），与桌面版共用同一套后端和界面，只保留扫描、测速这些核心功能。

## 与上游的区别

- **邻近优先扫描**：点「IPv4 扫描」后先用约 20 秒探测各个 Cloudflare 网段在你的线路上落到哪个机房，再对落在邻近机房（香港、澳门、台北、东京、大阪、首尔、新加坡、曼谷、吉隆坡等）的网段密集扫描，直接跳过不可达的网段。探测结果缓存 10 分钟，期间重复扫描不再探测；缓存时长可以在「设置」里调整，填 0 表示每次扫描都重新探测。
- **可以只扫指定机房**：在「设置」里填机房码名单（如 `NRT,SIN`），或者填「只扫前几个邻近机房」的个数。扫描只对落在这些机房的网段密集采样，其余网段直接跳过，扫描本身的耗时因此明显缩短。两项都留空时扫描全部可达网段。结果也只包含这些机房的 IP：被选中的网段里少数实际落到别的机房的 IP 不计入结果，日志里会写明各有几个（V5.0.3 起）。
- **真实延迟**：延迟改为一次请求的真实往返时间。即使路由器或代理在本地提前应答了 TCP 握手，数值仍然反映真实链路；连不上的 IP 不会再以「未知地区」混进结果。
- **扫描更快、可随时停止**：固定并发池，点「停止任务」立即生效，已扫到的结果保留。
- **仓库可以重新编译**：上游缺少前端源码，本仓库补回了官方 V5.0 发布包中的前端构建产物并做了少量修改（见 [frontend/README.md](frontend/README.md)）。
- **品牌信息**：界面、图标、窗口标题与文件属性是本 fork 的信息；上游的版权声明保留在 `LICENSE` 中。

在同一条大陆线路上、相同参数（并发 150、延迟上限 220、V4 采样 1）的实测对比：

| 指标 | 上游原版 | CN 版·首次扫描 | CN 版·10 分钟内再次扫描 |
|---|---|---|---|
| 耗时 | 134.6 秒 | 59.6 秒 | 42.7 秒 |
| 进入结果的 IP | 5953 个，其中 3682 个实际不可达 | 2824 个，全部可达 | 2799 个，全部可达 |
| 东京 NRT | 3 个 | 98 个 | 122 个 |
| 新加坡 SIN | 101 个 | 1178 个 | 1174 个 |

限定扫描范围的效果（V5.0.2，同一条线路）：两项留空时测量 4524 个 IP、用时 36 秒；名单填 `NRT,SIN` 时只测量 2042 个 IP、
用时 16 秒，找到的 1468 个 IP 里新加坡 1273 个、东京 138 个（另有 57 个落到美西，V5.0.3 起不再计入结果）。

## 下载与平台支持

到 [Releases](https://github.com/CodingTheDream/CloudFlareScanCN/releases) 下载对应平台的压缩包，解压后直接运行，无需安装。

| 平台 | 是否提供 | 说明 |
|---|---|---|
| Windows x64 / ARM64 | 提供 | 运行 `CloudFlareScanCN.exe` |
| Linux x86-64 / arm64 | 提供（V5.0.2 起） | 单个可执行文件，`chmod +x CloudFlareScanCN` 后运行。需要系统带有 WebKitGTK 4.0（Ubuntu 22.04、Debian 12、Linux Mint 21 等）；只带 WebKitGTK 4.1 的发行版（Ubuntu 24.04、Debian 13、Arch、Fedora）暂不支持 |
| macOS（Intel 与 Apple 芯片通用） | 提供（V5.0.2 起） | 解压出 `CloudFlareScanCN.app`。应用没有经过 Apple 公证，首次打开会被拦截，处理方法见发布说明 |
| Android（arm64） | 提供（V5.0.3 起） | 下载 apk 直接安装（Android 5.0 及以上，需要较新的系统 WebView）。扫描、停止、地区测速、完全测速、复制 IP 都可用，没有「导出结果」。桌面版用的 Wails v2 不支持 Android，Android 版改用 Wails v3 加一层前端兼容层实现；已在一台安卓真机上跑通扫描流程，息屏或切到后台时的表现还没有专门验证 |

## 使用方法

1. （可选）点右上角「设置」，限制扫描范围：
   - 「只扫描这些机房」：填三字机房码，逗号分隔，例如 `NRT,SIN`。常见机房码：HKG 香港、MFM 澳门、TPE 台北、NRT 东京、KIX 大阪、ICN 首尔、SIN 新加坡、BKK 曼谷、KUL 吉隆坡；完整列表可以在扫描后的「输入地区码」下拉框里看到。
   - 「只扫前几个邻近机房」：填一个数字，例如 2 表示只扫延迟最低的两个邻近机房。「邻近机房」是固定的一组亚洲机房（香港、东京、新加坡、首尔等），线路探测实际命中几个就只扫几个，日志会写明，例如「设置取前 2 个邻近机房，但线路探测只命中 1 个」。名单有内容时以名单为准；两项都留空则扫描全部。
   - 「线路探测缓存（分钟，0=不缓存）」：默认 10，表示 10 分钟内重复扫描复用同一次线路探测的结果（选出的机房排名和网段集合不变，网段里具体测哪些 IP 每次仍随机抽取）。填 0（不缓存）则每次扫描都重新探测（每次多约 20 秒），适合想每次看到最新线路结果的情况。
2. 点「IPv4 扫描」（或「IPv6 扫描」）。日志里会先显示线路探测结果：各机房命中了几个网段、中位延迟多少、跳过了多少个不可达网块。
3. 扫描结束后，日志底部有地区统计；限定了范围时，前面还会有一行「所选机房之外的 IP 未计入结果」，说明有多少 IP 因为落在所选机房之外被排除。在「输入地区码」下拉框里选择地区，例如 `NRT (东京)`、`SIN (新加坡)`，点「地区测速」。
4. 「完全测速」对所有结果测速；「测速结果」页签按下载速度排序，点「复制」可复制 IP；「导出结果」导出 CSV 或 CM 格式（仅桌面版，Android 版没有导出）。

首次扫描包含约 20 秒的线路探测；默认 10 分钟内再次扫描会直接复用探测结果，改了扫描范围设置也不用重新探测；把「线路探测缓存」设为 0 则每次都重新探测。限制扫描范围只对 IPv4 扫描生效。

**关于「地区里没有香港」**：界面上的地区来自扫描结果，软件本身认识香港（HKG）。大陆多数线路访问 Cloudflare 时不会落到香港机房（实测线路 688 个采样里香港为 0），所以扫不到。如果你的线路出现香港 IP，它会自动显示为「HKG (香港)」。

## 从源码构建（Go 桌面版）

需要 Go 1.26 或更高版本，以及 Wails 命令行工具 v2.15。前端产物已随仓库提供，不需要 Node.js。

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.15.0
wails build
```

- **Windows**：产物是 `build/bin/CloudFlareScanCN.exe`；ARM64 用 `wails build -platform windows/arm64`。
- **Linux**：先装编译依赖（Debian / Ubuntu：`sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.0-dev`），
  产物是单个可执行文件 `build/bin/CloudFlareScanCN`。在只有 WebKitGTK 4.1 的发行版（Ubuntu 24.04 等）上改装 `libwebkit2gtk-4.1-dev`，
  并执行 `wails build -tags webkit2_41`；这样编出来的程序只能在这类较新的发行版上运行。
- **macOS**：需要在装有 Xcode 命令行工具的 Mac 上执行 `wails build`，产物是 `build/bin/<名称>.app`。
- **Android**：需要 JDK 17 及以上、Android SDK（platform 36、build-tools 36.0.0）和 NDK。后端先编成共享库，再由 Gradle 打成 apk：
  ```bash
  export ANDROID_NDK_HOME=<NDK 目录>
  # <主机类型>：Linux 是 linux-x86_64，Windows 是 windows-x86_64，macOS 是 darwin-x86_64
  export CC="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/<主机类型>/bin/aarch64-linux-android21-clang"
  export CGO_ENABLED=1 GOOS=android GOARCH=arm64 CGO_LDFLAGS="-Wl,-z,max-page-size=16384"
  mkdir -p android/app/src/main/jniLibs/arm64-v8a
  go build -buildmode=c-shared -tags production,android -trimpath -buildvcs=false \
    -ldflags="-w -s" -o android/app/src/main/jniLibs/arm64-v8a/libwails.so .
  (cd android && ./gradlew assembleRelease)
  ```
  产物是 `android/app/build/outputs/apk/release/app-release.apk`。签名通过四个环境变量交给 Gradle：`ANDROID_KEYSTORE_FILE`（密钥库文件，JKS 或 PKCS12）、
  `ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`。没有设置时用调试证书签名，可以直接安装，但和正式包的签名不同。
  GitHub Actions 构建的包用正式密钥签名，密钥和口令保存在仓库 Secrets 里（`ANDROID_KEYSTORE_BASE64`、`ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`）；
  没有配置这些 Secrets 时，试运行会退回一把测试密钥，要上传到 Release 的运行直接失败。
  签名不同的包不能覆盖安装：从测试密钥签名的包换到正式包（或反过来）要先卸载旧版，应用里的设置会丢。
  前端改了文件名之后要同步修改 `android/web/index.html` 里的引用，`go test` 会检查。

发布包的来源：Windows 的两个包在本机构建；Linux 的两个包、macOS 通用包与 Android 的 apk 由 [GitHub Actions](.github/workflows/release.yml) 构建
（Linux 在 Ubuntu 22.04 环境里构建，只要求 GLIBC 2.34，依赖 WebKitGTK 4.0）——推送 `v*` 标签时自动运行，也可以在 Actions 页面手动运行给已有的 Release 补包。
详细过程记录在 [docs/PLAN.md](docs/PLAN.md) 的 3.7、3.8 节。

产物在 `build/bin/CloudFlareScanCN`。CN 版基于上游 V5.0，版本号从 5.0.1 开始。

## 开发

- `go vet ./...`、`go test ./...`：静态检查与单元测试。
- `CFSCAN_LIVE=1 go test -count=1 -run TestLiveIPv4Scan -v .`：在真实线路上跑一次完整扫描并打印日志，供人工查看（默认跳过）。
- 设计说明、实测数据与前端调用契约见 [docs/PLAN.md](docs/PLAN.md)。
- 仓库根目录的 `CloudFlareScan.py` 是上游的旧版脚本（PySide6 界面），本 fork 没有修改，也不维护。

## 上游项目与许可

- 上游项目：[xiaolin-007/CloudFlareScan](https://github.com/xiaolin-007/CloudFlareScan)。演示视频、各平台安装包与原始使用说明见上游 README。
- 本项目沿用 MIT 协议，版权归上游作者所有，见 [LICENSE](LICENSE)。

> 免责声明：本程序仅供学习与研究使用，请遵守所在地区的法律法规以及 Cloudflare 的服务条款。Cloudflare 可能对频繁扫描进行限制，请不要把扫描、测速数量设置得过高。使用本程序所产生的后果由使用者自行承担。
