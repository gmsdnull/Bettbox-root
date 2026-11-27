# Bettbox Android Root / Magisk

## 架构与权威状态

Android 默认沿用 **VPN**（VpnService + JNI）。**Root** 走独立的 `bettboxd`：同仓库 Go core 和内嵌 Mihomo，自有控制监听，不依赖 App 进程、VPN 服务引擎或 `VpnService.protect()`。App 保留原始订阅、草稿和覆写，执行配置合成后提交 YAML；需要原有原生配置工具时只惰性加载 App 内的离线工具入口，不启动 VPN 内核，不把 App 路径交给 Root 进程。重新打开 App 只读握手/状态，不自行覆盖上次配置。Root 工具箱、分应用名单、VPN 通知/磁贴自动启停不沿用。

`/data/adb/bettbox` 仅 Root 可读。`state/active.json` 是最后成功修订、手动策略和运行意图；`config/<slot>/` 是该修订的 YAML、文件型 provider 和 HTTP provider 缓存。App 侧编辑出的文件 provider 必须以 `providers/` 或 `rules/` 相对路径连同内容提交；内置 MRS 规则包由模块提供，HTTP 缓存路径由 daemon 指派。模块自带校验过的 GeoSite/MMDB/ASN/MRS，不需要读取 App 私有目录。切换配置先校验/初始化 provider，再检查必要监听与已运行的接管，最后原子替换状态文件；失败尝试还原旧修订、策略、接管，无法恢复时撤销接管。显式停止先保存停止意图，随后撤销捕获并关闭代理监听；控制服务仍可查询。已有连接、流量瞬时采样、自动组选路统计不跨进程恢复。

## 控制及安全范围

- TCP `127.0.0.1:17979`，4 字节小端长度 + UTF-8 JSON，帧上限 12 MiB。协议 v1 用双方随机 nonce、HMAC-SHA256 请求鉴权和带序号的回复；凭据不经套接字发送。单连接一个请求，日志订阅有心跳、连接数量/写入时限和消息缓冲上限。
- App 只在明确点击配对后用用户批准的 su 执行固定 `/system/bin/sh /data/adb/bettbox/bootstrap.sh pair`。凭据放在 App 私有的非备份目录。管理员可在设备 Root shell 执行 `/system/bin/sh /data/adb/bettbox/bootstrap.sh rotate >/dev/null` 后重新配对；无需把 token 复制到报告、终端历史或 URL。
- `hello` 返回 ABI、协议、版本和方法能力；`status` 区分控制存活、核心就绪、网络接管、运行意图、实例、修订、当前捕获模式（`networkMode`）和最近一次落盘配置结果（`dropin`）。仅支持明确允许的 `applyConfig`、`validateConfig`、`start`、`stop`、`setMode`、`setNetwork`、策略、流量、连接和日志等方法。拒绝任意 Action、homeDir、文件/命令、状态型 overlay 节点、代理的自定义路由标记和外部证书/私钥路径。Root 模式不会启用配置中的外部控制器、监听器、时间写入或自带 iptables 接管；配置里的 `tun:` 段同样被丢弃，TUN 参数只由 daemon 决定。
- Root 管理是管理员操作，不要为未知 App 批准 su。模块不刷启动镜像、不修改 SELinux、不执行全表清理。实际设备可能受 ROM/SELinux 约束，需要本机验证。

## 网络模型

- 支持两种捕获策略，**运行时可切**，二者互斥：`tproxy`（默认）与 `tun`。两者的策略路由骨架相同：表 `17979`、优先级 `9900`、捕获位 `0x20000000`、代理出站位 `0x40000000`，只增删 `BBX1_*` 专用链与自身规则。
  - `tproxy`：`ip rule fwmark 0x20000000 lookup 17979` + 表内 `local default dev lo`，两族 TCP/UDP 透明监听在 `17981`（IPv4/IPv6 loopback），PREROUTING 把回环上带标记的连接送进 `BBX1_INPUT` 做 TPROXY。不占用 Android VPN 通道，因此不需要 VPN 授权、也不会出现 `tun0`。
  - `tun`：daemon 以 gvisor 栈创建固定设备 `bbx0`（MTU 9000，`198.18.0.1/30` 与 `fdfe:dcba:9876::1/126`，不启用 sing-tun 自带 auto-route/auto-redirect），路由改由脚本写成表内 `default dev bbx0`；同一条标记规则把 App 流量送进该设备。DNS 仍走 `17982` 重定向，两种模式共用同一条已验收的解析路径。
  - 切换由 `setNetwork` 执行：先撤销旧接管（规则、链路、设备/监听），再写入新意图并重新接管；新策略启动失败会回退到旧策略并尽力恢复。选择随 `state/active.json` 持久化，重启后按上次模式恢复。
- 捕获主用户普通 App（UID `10000–99999`）非本地 TCP/UDP；保留 loopback、常用局域网/链路本地/组播及非 DNS 系统流量。TCP/UDP 53（App、netd root/1051）先转到本地 Mihomo DNS，Mihomo 出站标记绕过捕获，不以全 UID 0 绕过 DNS。热点、工作资料、多用户、ICMP、系统专用 UID 流量首版不接管。TUN 模式下 `bbx0` 只承接被标记的 App 流量，daemon 自身出站仍走主表。
- 严格 Private DNS 模式拒绝启动，不替用户更改设置。Automatic/Off 可使用；加密 DNS（App DoH/DoT、系统机会型 DoT）不能改写为明文 DNS，按其普通流量及 UID 边界处理。是否使用指定 resolver 取决于配置；不能把一次 DNS 响应当作通用无泄漏承诺。建议用支持 Root 的规则配置与 `redir-host`；使用 `fake-ip` 时自定义 range 必须落在本模块可捕获范围内（例如常见 IPv4 `198.18/16`；本地/ULA 绕过范围内的 fake IP 不适用）。IPv6 不会被全局禁用。
- 仅 `--explicit-only=true` 诊断模式打开 `127.0.0.1:17980` HTTP/SOCKS 端口，不安装规则；生产模块不打开该端口。诊断服务只供本地受控测试，不作为访问控制代理。
- supervisor 不以 PID 判定真实接管。进程退出前/后和下次启动都尝试清理；正常信号保留运行意图，意外退出有限回拉（短期最多 4 次启动，1/2/4 秒退避，稳定 120 秒重置计数）。运行时核验规则，必要时修复一次，无法修复则撤销。设备重启时内核规则重置，模块重新按保存意图挂载。

## KernelSU 图形面板

在 KernelSU 的「模块」列表点开 `Bettbox Root` 卡片进入 WebUI。把 Mihomo YAML 放入 Android「下载」目录，在底部「配置」页选择并导入；回到「仪表盘」可查看运行状态、启停代理，以及切换 TUN / TPROXY。配色、底部导航和总开关沿用 Bettbox App 的设计，模块面板不包含完整 App 的其它页面。WebUI 已在 MuMu 的 KernelSU 3.2.5 上验证。

## 无 App 的落盘配置（headless）

模块不内置任何订阅、节点或凭据；装完但未提交配置时 `revision:0`、不接管任何流量。除了 App，管理员可以直接用 Root shell 投递配置：

```sh
su
BASE=/data/adb/bettbox

# 1) 投递配置（绝对路径；daemon 会做完整校验后再激活）
$BASE/bin/bettboxd import --data-dir $BASE /data/local/tmp/my-profile.yml

# 2) 约 4 秒内自动生效；确认状态
$BASE/bin/bettboxd ctl --data-dir $BASE status </dev/null
```

- 监视路径是 `config/incoming.yml`。推荐用 `bettboxd import` 原子替换 YAML，避免在 daemon 读取时写入。文件型 provider 放在 `config/incoming.d/providers/...` 或 `config/incoming.d/rules/...`，随配置一起提交。
- 指纹覆盖 YAML 与 `incoming.d` 全部内容：内容变化才重新应用，且需连续两次轮询稳定（约 2–4 秒）才开始解析，避免读到写了一半的文件。**重启不会重复应用**已经生效的指纹。
- 应用成功后默认自动启动（等价于点一次 `Start`）。若只想提交不启动，创建 `config/no-autostart` 标记文件；删除标记后下一次文件变化会重新自动启动。
- 失败不改动线上状态：保留上一修订与接管，错误写入 `status.dropin.errorCode`、`state/dropin.json` 与 `logs/daemon.log`；同一份失败内容不会反复重试，改动后才会重试。
- 切换捕获策略：`printf '"tun"' | $BASE/bin/bettboxd ctl --data-dir $BASE setNetwork`（`'"tproxy"'` 切回）。策略随 `state/active.json` 持久化。
- 停止：`$BASE/bin/bettboxd ctl --data-dir $BASE stop </dev/null`。Magisk 模块 Action 按钮只做启停切换，不能改配置。
- 走这条路要有设备 Root shell；`state/token` 只对本机 root 可读，不要外传或写入日志。
## 构建与产物

依赖为 Go 1.25.x、Python 3.10+、Flutter 3.50.1、JDK 21、Android SDK 36、Build Tools 36.0.0、NDK 28.2.13676358 和 Rust。APK 构建还用到上游插件的 SDK 34/35、CMake 3.22.1 与 Rust Android targets（x86_64、aarch64、i686、armv7）。设置 `ANDROID_HOME` 和 `JAVA_HOME`，并将 `go`、`flutter`、`cargo` 加到 PATH。

Windows 上让 `LIBCLANG_PATH` 指向包含 `libclang.dll` 的 LLVM 库目录，实测使用 18.1.1。脚本向 bindgen 传入 NDK sysroot 和目标头文件，并为 GNU Rust host 提供 NDK 的 LLVM `dlltool`。如果任务缓存遇到 `AccessDeniedException`，可在本机构建用的 `GRADLE_USER_HOME/gradle.properties` 设置 `org.gradle.caching=false`。构建脚本校验素材固定 SHA256。上游素材更新后可使用匹配摘要的本地副本，交付 ZIP 和 APK 内也包含这些素材。

```powershell
python .\scripts\build_android_root.py --fetch-assets       # daemon 和 Magisk ZIP
python .\scripts\build_android_root.py --fetch-assets --apk # 另构建并验证旁装 APK
```

默认在 `dist/root/` 输出两种 ABI、ZIP、`build.json`、`SHA256SUMS`；加 `--apk` 还要求 APK 的两个目标 ABI 都含有 `libmeta.so`、`libflutter.so`、`libcode_forge.so` 并通过 `apksigner verify`，缺失即失败而不是静默产出残缺包。独立目标是 `GOOS=android CGO_ENABLED=1 -buildmode=pie -tags bettboxd,...`，实际 NDK clang 以 Android API 24 为目标，不是改名的 `.so`。VPN 继续 `-buildmode=c-shared`。`sourceCommit` 为上游基线 SHA，`workingTreeSha256` 是构建时的源码树快照（含未跟踪文件）；本地构建不是官方 Release，Docs/脚本文本如有改动请以其后的实际哈希重新构建。

该 APK 是 **debug 签名**、应用 ID `com.appshub.bettbox.debug`。可与官方 `com.appshub.bettbox` 并存；若已经装了其他签名的同 ID debug 包，切勿用卸载覆盖用户数据。使用匹配签名或不同测试实例测试。运行 Root 前先停掉同设备的其他 VPN（包括并存的官方 App）。

## 安装 / 启停 / 升级 / 回滚

1. 在 KernelSU 或 Magisk v26+ 管理器中从本地安装同一个 ZIP，再重启。要求 Android API 24+ 与原生 `x86_64` 或 `arm64-v8a`。先核对 ZIP SHA256；安装脚本校验文件、空间和 daemon ABI。MuMu 的 KernelSU 3.2.5 模块安装与生命周期已实测，真实 Magisk 仍待验收。
2. 在 Root shell 中按无 App 章节执行 `bettboxd import`，用 `ctl status` 和 `setNetwork` 查状态和选模式。首次未配置时不接管。Bettbox App 不是必需；也可选择用支持 Root 协议的 Bettbox App 配对管理。
3. 用 App 停止或在经验证设备的 Root shell 执行 `/data/adb/bettbox/bin/bettboxd ctl stop </dev/null`，确认 `coreReady:false` 和 `networkReady:false`。Magisk 模块 Action 在启停之间切换，不能代替状态检查。App 退出/强停不等于停止。
4. 升级前先停止并备份 `/data/adb/bettbox/config`、`state/active.json`（其中可能有私人订阅凭据；仅保存在受信任位置）。安装新版并重启后再重新启动。若协议不匹配，升级配套 App/模块；不要强制 init 或修改状态文件。回滚时先停止，新版卸载后重启，再装已知兼容的旧版和对应备份。
5. 禁用/卸载前先停止，再在 Magisk 中禁用/移除并重启；不依赖即时卸载回调。若 App 不能管理，Root shell 执行 `/system/bin/sh /data/adb/modules/bettbox/scripts/network.sh down` 后禁用模块并重启；不要 flush 全局链或路由。卸载会移除可执行入口与凭据，默认保留配置/缓存和日志；确认备份后才手动删除仅属于本模块的 `/data/adb/bettbox`。

### 分发说明

Bettbox 与内嵌 Mihomo 遵循仓库 GPL-3.0 许可；转发二进制时应同时提供对应源码（基线、此工作树改动和构建脚本）及许可证。模块使用 Magisk v29.0 的 `scripts/module_installer.sh` 原文件作为 `update-binary`，同为 GPL；对应来源是 `topjohnwu/Magisk` 的 `v29.0` 标签。规则/数据来自 `appshubcc/bett-rules` 和 App 上游所用的 Zashboard，版本/数据哈希见构建脚本；数据保留各自上游授权。未发布或上传任何产物。

设备证据与未验证项见 `root-mode-test-report.md`。
