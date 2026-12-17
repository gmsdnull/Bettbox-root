# Bettbox Root

基于 [Bettbox](https://github.com/appshubcc/Bettbox) 与 [Mihomo](https://github.com/MetaCubeX/mihomo) 的 Android 网络分流客户端，重点提供 **无需安装模块的 App Root 模式**。

在已取得 Root 权限的设备上，Bettbox 可以直接通过 `su` 部署、启动和管理独立的 `bettboxd` 后台，以 TPROXY 或 TUN 方式接管应用流量，同时保留原有的 Android VPN 模式。

> 本仓库是 Bettbox 的个人维护分支，当前开发重点是 Android App Root。仓库保留上游多平台代码，但这里的 Root 使用方式和构建说明仅适用于本分支；本分支构建不代表上游官方发行版，也不继承上游的签名或审核背书。

当前代码已同步上游 **v1.20.4**（`5ddc7f0f`），Root 后台版本为 **1.20.4-root.1**。上游功能说明保留在 [Bettbox 中文说明](readme/README_zh.md)。

## 主要功能

- **App 自主管理 Root 后台**：APK 内置双架构后台程序、网络脚本和规则数据，可在 App 内部署、更新、修复与卸载，无需刷入 Bettbox 模块，部署后无需重启设备。
- **VPN / Root 切换**：保留 Android VPN 后端，切换前确认旧后端已停止，避免两种后端同时接管流量。
- **TPROXY / TUN 接管**：Root 模式支持切换两种接管方式，不占用 Android 的 `VpnService` 通道。
- **沿用配置管理界面**：导入订阅或 Mihomo YAML，管理节点、策略组、规则与覆写，并向 Root 后台提交配置，保留订阅节点的前置代理设置。
- **独立网络设置**：Root 模式提供私有网络绕过、TUN MTU、协议栈及应用允许/拒绝名单，不直接套用 VPN 的网络参数。
- **运行状态与诊断**：在 App 中查看 Root 内核及网络接管状态、连接、流量与日志，并使用节点测速等功能。
- **独立后台生命周期**：退出 App 界面后，Root 后台可以继续运行；重新打开 App 时连接已有后台，保留其已生效配置。
- **部署与配置校验**：部署时校验内置文件的 SHA-256；配置应用失败时尝试恢复上一修订与接管状态。

## VPN 与 Root 有什么区别？

| 项目 | Android VPN 模式 | App Root 模式 |
| --- | --- | --- |
| 权限 | Android VPN 授权 | 为 Bettbox 授予 `su` 权限 |
| 运行方式 | `VpnService` 与 App 内核 | 独立的 `bettboxd` 后台 |
| Android VPN 通道 | 占用 | 不占用 |
| 流量接管 | Android VPN 虚拟网络 | Root TPROXY 或 TUN |
| Bettbox Root 模块 | 不需要 | 不需要 |

Root 管理器仅用于授予 `su` 权限。使用 Magisk、KernelSU 或 APatch，并不意味着需要额外安装 Bettbox 模块；实际能否接管流量还取决于设备内核、ROM 与 SELinux 限制。

## 快速开始

### 环境要求

- Android 7.0 / API 24 及以上。
- `arm64-v8a` 或 `x86_64` 设备；当前 App Root 构建不包含 32 位 ABI。
- 使用 Root 模式时，需要可工作的 `su`，并在 Root 管理器中明确授权 Bettbox。
- 自行准备订阅或兼容的 Mihomo YAML；本项目不提供代理节点或订阅服务。

### 部署与启动

旧版 [App Root root.5 预发布版](https://github.com/gmsdnull/Bettbox-root/releases/tag/app-root-1.19.10-root.5) 仍可查阅，但不包含本次上游同步。新版需使用当前源码构建；本地默认产物位于 `dist/app-root/`。

1. 安装本分支构建的 `Bettbox-Android-<版本>-app-root-debug.apk`，并导入自己的订阅或配置。
2. 在 Root 管理器中为 Bettbox 授予 Root 权限。使用 KernelSU 时，请先在其管理器中手动授权。
3. 打开 Bettbox「设置 → 应用 → Android 连接方式」，点击「部署 App Root 服务」并确认。覆盖升级旧版时，应执行更新或修复，确认已安装后台版本为 `1.20.4-root.1`。
4. 部署成功后，打开「启用 Root 模式」，点击「已授权，连接服务」，确认后台已连接。
5. 返回首页，通过原有启动开关启动 Root 内核，检查配置、内核与网络接管状态。Root 接管方式可在网络设置中选择 TPROXY 或 TUN。

首次部署无需重启设备。完整的部署、更新、修复与卸载说明见 [App Root 管理指南](docs/App-Root-管理.md)。

### 配置与覆写

- 原始订阅或 YAML 是配置来源；启用覆写后，App 会将对应覆写内容参与配置合成。
- **关闭「启用覆写」表示不应用该项覆写，仍按原配置中的规则分流，不等于强制直连。**
- 「规则 / 全局 / 直连」是内核出站模式，与是否启用覆写是不同设置。
- 修改覆写后，需要保存并成功应用到当前后台，才能确认运行中的配置已更新；无需重启设备。
- Root 模式的接管方式、MTU、协议栈等由 Root 独立设置管理，不能只靠修改订阅中的 `tun:` 段控制。

## 使用须知

- **退出界面不等于停止代理**：需要停止时，请使用首页开关，并确认 Root 内核和网络接管已停止。
- **重启后按保存的运行意图恢复**：部署或修复 App Root 服务会注册通用 Root 开机脚本；在执行该脚本的 Root 环境中，无需打开 Bettbox 即可恢复控制后台。重启前代理正在运行时自动恢复接管，手动停止后保持停止。若 Root 环境未执行脚本且 Android 启动广播受限，请打开 Bettbox，点击「已授权，连接服务」恢复后台。
- **避免接管冲突**：运行前先停止其他 VPN 或透明代理。如果装过旧版 Bettbox 模块，请自行停用或卸载；App 不会代为操作旧模块。
- **Private DNS**：系统使用严格的私人 DNS（指定主机名）时，Root 接管会拒绝启动。请自行选择「自动」或「关闭」后重试，App 不会替你修改该设置。
- **应用分流的 DNS 边界**：共享 UID 的应用一起生效；启用应用允许/拒绝名单时，共享系统 DNS 会保守直连，可能绕过内核 DNS 规则。不要据此认定所有应用的 DNS 都经过代理。
- **覆盖范围**：当前透明接管主要处理应用 TCP/UDP。热点转发、ICMP 等不属于当前接管范围；多用户、工作资料和不同 ROM 的兼容性需在实际设备验证。
- **签名与共存**：下述构建脚本输出 debug 签名 APK，应用 ID 为 `com.appshub.bettbox.debug`，可与上游正式包并存；两者应避免同时接管网络。若已有相同应用 ID、不同签名的安装包，请先备份数据并确认迁移方式。

## 从源码构建

### 工具链

准备以下环境，并将 `python`、`go`、`flutter`、`cargo` 加入 `PATH`：

- Python 3.10+。
- Flutter SDK，需满足 [pubspec.yaml](pubspec.yaml) 中的 Dart SDK 约束。
- Go，需满足 [core/go.mod](core/go.mod) 及其依赖的版本要求。
- JDK 21、Android SDK 36、Build Tools 36.0.0、NDK `28.2.13676358`。
- Rust / Cargo 及 Android 编译目标；编辑器插件构建还会用到 SDK 34/35 和 CMake 3.22.1。
- Windows 构建还需 LLVM，并将 `LIBCLANG_PATH` 指向包含 `libclang.dll` 的目录；安装 Visual Studio 2022 Build Tools 的「使用 C++ 的桌面开发」工作负载（含 MSVC 和 Windows SDK），因为 Scoop 稳定版 Rust 使用 MSVC host toolchain，构建依赖 `link.exe`。

设置 `ANDROID_HOME`（或 `ANDROID_SDK_ROOT`）与 `JAVA_HOME`。本分支的构建入口是 [scripts/build_android_root.py](scripts/build_android_root.py)：

```powershell
git clone https://github.com/gmsdnull/Bettbox-root.git
cd Bettbox-root

# 构建双 ABI Root 后台、内置运行包与 APK
python .\scripts\build_android_root.py --fetch-assets --apk
```

### Windows 当前终端环境

已安装 Scoop Rust、LLVM（含 `libclang.dll`）、JDK、Flutter 和 Android SDK 后，可在新终端或尚未继承新环境变量的 Codex 终端中，先运行 [scripts/android_env.ps1](scripts/android_env.ps1)：

```powershell
. .\scripts\android_env.ps1
# 可显式选择与 .fvmrc 一致的 Flutter 3.47.9 和已有 Android SDK：
. .\scripts\android_env.ps1 -FlutterSdk 'C:\SDKs\flutter-3.47.9\flutter' -AndroidSdk 'C:\Android\Sdk'
python .\scripts\build_android_root.py --fetch-assets --apk
```

脚本从当前进程、用户环境变量及 Scoop 安装目录加载 Rust/JDK/Flutter/LLVM 路径，将所选 SDK 同时设为当前进程的 `ANDROID_HOME` 和 `ANDROID_SDK_ROOT`，并检查 NDK `28.2.13676358`、Build Tools `36.0.0` 和 `libclang.dll`；不安装组件，也不修改用户/系统环境变量。`LIBCLANG_PATH` 按当前进程、用户变量、Scoop `apps/llvm/current/bin` 的顺序选择，该目录也加入当前进程 `PATH` 供 DLL 依赖加载。Android SDK 优先使用 `-AndroidSdk`，否则按 `ANDROID_HOME`、用户变量、`ANDROID_SDK_ROOT`、Scoop `android-clt` 的顺序查找。Flutter 持久化的 `android-sdk` 设置可能覆盖环境变量；脚本只对不一致发出警告。可选择与该设置一致的 `-AndroidSdk`，或在确实需要时自行执行 `flutter config --android-sdk <SDK目录>` 修改该持久设置。

如只需 Root 后台与内置运行包，可去掉 `--apk`。`--fetch-assets` 只下载缺失的资源，并校验脚本固定的 SHA-256；已有文件摘要不匹配或上游资源发生变化时会报错，需要提供摘要匹配的资源。

默认输出目录为 `dist/app-root/`：

| 产物 | 用途 |
| --- | --- |
| `Bettbox-Android-<版本>-app-root-debug.apk` | 包含 App Root 运行文件的 Android 安装包，使用 `--apk` 时生成 |
| `bettbox-root-payload-<版本>.zip` | 供 App 部署的内置运行包，不是可刷入的 Root 模块 |
| `bettboxd-arm64-v8a` / `bettboxd-x86_64` | 两种 ABI 的独立后台程序 |
| `build.json` | 源码版本、构建信息与产物摘要 |
| `SHA256SUMS` | 构建产物的 SHA-256 校验清单 |

构建脚本会校验 APK 内的 Root 运行包、目标 ABI 原生库与 APK 签名。仓库中的 `magisk/bettbox/` 保留早期模块模板及复用的网络脚本，**当前构建入口不生成 Magisk、KernelSU 或 APatch 模块包**。

## 代码结构

| 路径 | 内容 |
| --- | --- |
| `lib/` | Flutter 界面、配置管理与 Root 控制客户端 |
| `android/` | Android 平台集成、`su` 部署与服务控制 |
| `core/` | Mihomo 集成及独立的 `bettboxd` 后台 |
| `scripts/build_android_root.py` | App Root 运行包与 APK 构建入口 |
| `magisk/bettbox/` | 早期模块模板与当前复用的网络脚本 |
| [docs/App-Root-管理.md](docs/App-Root-管理.md) | 当前 App Root 使用与管理指南 |
| `test/`、`core/*_test.go` | Flutter / Dart 与 Go 回归测试 |

## 上游与致谢

本分支保留 Bettbox 上游历史，感谢原项目及相关开源项目的工作：

- [Bettbox](https://github.com/appshubcc/Bettbox)：客户端与界面基础。
- [FlClash](https://github.com/chen08209/FlClash)：Bettbox 的项目起源。
- [Mihomo](https://github.com/MetaCubeX/mihomo)：代理内核。
- [bett-rules](https://github.com/appshubcc/bett-rules)、[Zashboard](https://github.com/Zephyruso/zashboard)：构建使用的规则、数据及面板资源。

## 开源协议

本项目采用 [GPL-3.0 License](LICENSE)。分发修改版二进制时，应同时提供对应源码与许可证；第三方组件和资源遵循各自的授权条款。
