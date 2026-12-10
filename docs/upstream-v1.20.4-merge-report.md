# Bettbox v1.20.4 合并与 MuMu 验证报告

## 结论与版本

已将当前 Root 分支从 **1.19.10** 合并到本次获取的上游最新稳定版 **v1.20.4**，保留 App Root、模块/Root 后端、普通 VPN、前置代理和网络/DNS 恢复相关定制。已构建双 ABI 调试 APK，并在 MuMu 完成覆盖升级及 Root/VPN 网络验证。

**最终交付更新**：继续验证后，完整 Flutter 套件已达到 696 通过、2 个 macOS 专用测试跳过、0 失败；最终 APK 为 [final APK](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/Bettbox-Android-1.20.4-root.1-app-root-debug.apk)，源码提交 `f495137f`。原始产物和 follow-up 产物保留用于追溯，最终交付以文末 final 构建为准。

| 项目 | 结果 |
| --- | --- |
| 工作分支 | `feat/app-root` |
| 原始提交 | `a8f0339d0f684f5bd510c0f9dcb8670d9abb296d` |
| 上游 | `https://github.com/appshubcc/Bettbox.git` |
| 上游 tag / main | `v1.20.4` / `5ddc7f0f8d041179435c34584c7caf422c345044` |
| 合并提交 / APK 源码 | `2207e1592eed505de48dd8691bece731bb2e87b4` |
| 合并规模 | 140 个上游提交，24 个冲突已解决 |
| App / Root 版本 | `1.20.4+2026120901` / `1.20.4-root.1` |
| 回退分支 | `backup/pre-upstream-v1.20.4-a8f0339d` |
| 远端操作 | 已推送至 `origin/feat/app-root`；远端分支已核对与本地提交 `27dce91856ca327659c88e30a71944f5fd7cfdbe` 一致 |

`git merge-base --is-ancestor v1.20.4 HEAD` 返回 0。合并提交 2207e159 保留产品合并历史；05b97f5e 提交测试/报告补强；f495137f 修复 chip 在受限高度下的内容布局并完成 Windows 全量回归。最终 APK 基于干净的 f495137f 提交构建，后续文档提交不改变产品源码。

## 关键适配与保留功能

- 适配上游直接 native FFI 和 Android ColdStart 架构；Root 与 Android VPN 生命周期保持隔离，切换模式先停止旧后端，关闭原生内核时解绑消息端口。
- 保留 App 通过 su 部署/更新 Root daemon、Root/模块后端、TPROXY/TUN 接管、后台独立运行、配置与节点选择。
- 保留 Root 离线配置工具所需的最小原生调用桥接，而非继续依赖已废弃的双 Flutter 引擎 IPC 生命周期。
- 冷启动通过原生 `Service().isVpnBlocked()` 门禁，覆盖通知、快捷方式、小部件和开机入口的 Root/VPN 隔离逻辑；这些入口未全部逐一进行设备端触发验证。
- 保留前置代理与订阅 dialer、DNS policy transport / bootstrap cache 恢复逻辑；合并模型、providers、本地化及新版配置字段。
- 消除 `bettboxd` 与平台内存回收实现的重复定义。
- 回归测试适配新版配置、Root 界面和冷启动服务门禁；两处 Go 测试使用已有的有界临时目录清理函数，解决 Windows 通知句柄延后释放造成的偶发清理失败，持续泄漏仍会使测试失败。
- 网络探针新增普通 VPN 的固定 DNS 地址用例，不为迎合错误探针而修改 VPN 产品策略。

## 构建产物

产物为双 ABI **debug APK**，不是正式发布签名包。已校验 APK 签名、内置 Root payload、ABI 和产物 SHA-256。

- [Android APK](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/Bettbox-Android-1.20.4-root.1-app-root-debug.apk)
- [Root payload](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/bettbox-root-payload-1.20.4-root.1.zip)
- [x86_64 daemon](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/bettboxd-x86_64)
- [arm64-v8a daemon](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/bettboxd-arm64-v8a)
- [构建清单与完整哈希](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/build.json)
- [不含订阅密钥的最终验证摘要](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/verification.json)

```text
APK SHA-256
5deca0b927e9349dbcb9b7ccd6cdc6d03a774503da7228090979f392f20c3319

x86_64 daemon SHA-256
e77392c6ce9798e4fa44cedd9c93ae12be23242533e4cf6781fbb01cbebe4f8a

arm64-v8a daemon SHA-256
309d71191c9c9da4b4312f3658b1a56ab4a091397aa9a82b4ad66c082c084483
```

构建命令：`python scripts/build_android_root.py --apk --out dist/upstream-v1.20.4`，返回 0。工具链为 Go 1.25.5、Flutter 3.50.2 / Dart 3.14.2、JDK 21、SDK 36、NDK 28.2.13676358。构建日志保存在产物目录的 test-logs 中。

## 自动化检查

| 检查 | 实际结果 | 证据 |
| --- | --- | --- |
| `flutter analyze --no-pub` | No issues found | [分析日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/flutter-analyze-final.log) |
| Root、配置、网络检测、服务和工具箱等 Flutter 回归 | 110 项通过 | [回归日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/flutter-root-regression.log) |
| 语法快照、批量选择和列表压力等补测 | 9 项通过 | [补测日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/flutter-fixtures-regression-final.log) |
| Go 普通 core `./...` | 返回 0，3 个有测试的包通过 | [普通 Go 日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/go-core-final.log) |
| Go Root `bettboxd` core `./...` | 返回 0，3 个有测试的包通过；7 项网络 shell 顶层测试均实际执行并通过 | [Root Go 日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/go-core-bettboxd-count1.log) |
| Go Root `vet ./...` | 返回 0，无诊断 | [vet 日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/go-vet-bettboxd.log) |
| 嵌套 Mihomo 9 个目标包 | 7 个测试包通过，2 个无测试文件 | [Mihomo 日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/go-clash-final.log) |
| 测试补强最终复测 | `TestPreloadBundledRuleSets` 与 `TestProxyDialersValidateExternalProviderBeforeSave` 均通过 | [最终定向日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4/test-logs/go-followup-tests.log) |

Go 普通最终命令在 core 下执行：

```text
go test -p 1 -tags with_gvisor,no_easytier,no_tailscale,no_zerotier -count=1 -timeout=180s ./...
```

Root 全套与 vet 使用同样 tags 并增加 `bettboxd`。Root 全套有两项明确跳过：Windows 不支持的 Unix 权限测试，以及未设置 `BETTBOX_BUNDLE_MRS` 的真实 MRS 实包测试。网络 shell 的 7 项测试没有被跳过。

Mihomo 最终复测目标为 dns、adapter、adapter/provider、component/proxydialer、config、listener/tproxy、component/sniffer、transport/xhttp、transport/hysteria/core；此前并发负载下出现过一次 DoQ 超时，独立复测及最终整组复测均通过。

首次额外全量运行发现 Windows 原生 code_forge DLL 缺失、异步图标测试等待不足、受限高度 chip 绘制差异和并发负载下 SVG 测试等待不足。已通过 SHA-256 校验的临时 MinGW 工具链构建 `code_forge.dll`，修复测试等待与 chip 自然高度布局，并保留原有颜色/像素断言；最终完整 Flutter 复跑为 **696 项通过、2 项跳过、0 项失败**，详见 follow-up 日志。

## MuMu 设备验证

仅操作 MuMu 实例 0：`127.0.0.1:16384`、Android 15、x86_64、su uid=0。没有操作已连接的实体手机。

- 对 `com.appshub.bettbox.debug` 覆盖安装本次 APK，版本从 1.19.10 升级至 1.20.4，保留原数据。
- 通过 App 内更新 Root 服务至 1.20.4-root.1；实际运行 daemon 的源码提交与 x86_64 SHA-256 和本次构建一致。
- 使用独立配置 `Merge-1.20.4-E2E` 与受控 loopback HTTP / SOCKS / DNS / UDP fixture，不覆盖用户原订阅。文档地址 `203.0.113.9`、`2001:db8::9` 经 fixture 映射到本机服务，测试结论是路由、透明接管及 DNS 行为，而不是公开代理节点的可用性。
- 独立探针以普通应用 UID 发送流量，明确检查响应内容；不以 ADB 命令退出码 0 代替断言检查。

| 场景 | 通过断言数 | 实际覆盖 |
| --- | ---: | --- |
| Root TPROXY | 12 | IPv4/IPv6 TCP、UDP、UDP/TCP DNS、系统 DNS、私网 DNS、回环直连 |
| 强停 App 后 Root 后台继续运行 | 3 | TCP、UDP、系统 DNS；重开 App 后 instanceId、修订号和 runningSince 均未变化 |
| Root 停止对照 | 2 | 不再接管目标流量，回环直连仍可用 |
| Root TUN | 10 | IPv4/IPv6 TCP、UDP、DNS、系统 DNS、回环直连；coreReady/networkReady 均为 true |
| 普通 Android VPN | 8 | IPv4/IPv6 TCP、UDP、固定内部 DNS 的 UDP/TCP、系统 DNS、回环直连 |
| VPN 停止对照 | 2 | 不再接管目标流量，回环直连仍可用 |
| **合计** | **37** | 全部通过，按每轮用例计数，不重复计算日志里的进度/汇总输出 |

Root → VPN 切换后，Root 的 coreReady、networkReady、desiredRunning 均为 false；App 成功请求 Android VPN 授权，dumpsys 确认 VPN CONNECTED。切回 Root 后 VPN 断开，未出现双后端并行接管。

首轮普通 VPN 探针对任意外部 DNS 地址的 4 项查询超时。源码确认普通 VPN 只劫持固定内部 DNS 地址 `198.51.100.2`，与 Root 的接管范围不同。新增 `vpnDnsUdp` / `vpnDnsTcp` 按实际策略补测后，最终 8 项全部通过；没有修改 VPN 产品逻辑来扩大接管范围。首轮失败与最终通过的探针日志均保存在 test-logs。

## 测试结束后的状态

最终自动核对 **40 项全部通过**，详见 verification.json：

- 已选回原 `Root-Parity-Check` 订阅，Root TPROXY 正在运行，原节点选择、运行策略及 App 自动启动/自动运行等设置与备份一致。
- 原订阅 YAML 与升级前备份的 SHA-256 完全一致；未恢复旧 Root 运行目录，避免降级新 daemon。
- 本次测试配置与文件已删除，测试 probe 已卸载，fixture 进程、二进制和日志已移除。
- 仅移除了本次 `tcp:18380` ADB reverse，临时主机 HTTP 服务已停止。
- MuMu 显示已恢复为物理 DPI 240、无 density override、user-rotation free、accelerometer_rotation=1、user_rotation=0。
- 升级前 App/Root 数据备份仅保留在本次私有 scratch 中；没有把订阅内容、凭据或完整设备备份放入代码库或交付报告。

## 明确的验证边界

1. MuMu x86_64 已实际安装运行；arm64-v8a 仅完成构建与校验，未在 ARM 真机运行。
2. 模块/Root 后端代码与 shell 回归通过，但没有在真实 Magisk 环境安装模块。
3. 未穷举开机、快捷方式、小部件、通知等所有冷启动入口的设备端触发场景。
4. 完整 Flutter 测试已在 follow-up 阶段最终通过：696 项通过、2 项跳过、0 项失败。跳过项均来自 `test/common/process_icon_test.dart`，为仅在 macOS 上执行的 app bundle/WebKit 图标映射测试。
5. 当前交付是便于覆盖原调试安装和验证的 debug APK；正式对外发布仍需采用项目的正式签名流程。

## Follow-up 完整回归与新产物

在上一版报告之后继续完成了以下修复和验证：

- Windows 原生编辑器库已构建：`plugins/code_forge/rust/target/release/code_forge.dll`。构建依赖的临时 MinGW 压缩包经过官方 SHA-256 校验，仅用于本机测试，不写入项目。
- `ConnectionProcessIcon` 测试改为有界异步轮询，验证真实 `AppIcon` fallback；`CommonChip` 在父级固定高度和 1.3 倍文字缩放下保留与 `ActionChip` 一致的自然内容高度；`CommonTargetIcon` 的 SVG/PNG 测试扩大并发负载下的有界等待，原颜色和像素断言未放宽。
- 最终 `flutter analyze --no-pub`：`No issues found!`。
- 最终 `flutter test --no-pub --concurrency=2 --reporter=expanded`：**696 passed、2 skipped、0 failed**，最终日志见 [完整 Flutter 日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-followup/test-logs/flutter-full-final.log)。
- follow-up APK 使用 `python scripts/build_android_root.py --apk --out dist/upstream-v1.20.4-followup` 构建返回 0；build.json 的 sourceCommit 为 `05b97f5ebb9606c009546baf6f9a65ec3b1d13e5`，workingTreeSha256 记录本次测试修复。
- [Follow-up APK](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-followup/Bettbox-Android-1.20.4-root.1-app-root-debug.apk)
- [Follow-up Root payload](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-followup/bettbox-root-payload-1.20.4-root.1.zip)
- [Follow-up 构建清单](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-followup/build.json)
- [Follow-up 验证摘要](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-followup/verification.json)

```text
Follow-up APK SHA-256
87770d701ab685f8fa34269d4b0e276a044ee31226d6044b9b6d8de3df3d51f6

Follow-up x86_64 daemon SHA-256
823bc40ef3cc2181af8ed19763cc43506a8b77ce143a273d161ac9252b53267b

Follow-up arm64-v8a daemon SHA-256
7f889204ec00450a67fa6e86e83a84694d90c399fa4680f6e2072b0970e24e43

Follow-up Root payload SHA-256
58a1269f9b935650840b0842bd5fe0b62ed4d75353b45e67bd0b20b18e02dae5
```

- Follow-up APK 已用 `adb install -r -t` 覆盖安装到 MuMu `127.0.0.1:16384`。安装后 App 为 `1.20.4`，Root daemon 仍为 `1.20.4-root.1`，`controlAlive/coreReady/networkReady/desiredRunning` 均为 true，网络模式仍为 TPROXY，原 `Root-Parity-Check`、revision 33、节点选择和运行时间保持不变。
- Follow-up 阶段没有重新切换 VPN、没有改动订阅、没有操作实体手机，也没有推送远端。

Follow-up 阶段仍未覆盖：arm64 实机运行、真实 Magisk 模块安装，以及全部开机/快捷方式/小部件/通知冷启动组合。交付仍是 debug APK，正式发布需要正式签名流程。

## 最终干净提交构建（交付以此为准）

- 最终源码提交：`f495137fbe98d0a24f3b1323d2fcf68f39cd852c`。`workingTreeSha256=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`，构建时无未提交源码修改。
- [最终双 ABI debug APK](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/Bettbox-Android-1.20.4-root.1-app-root-debug.apk)
- [最终构建清单与完整哈希](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/build.json)
- [最终验证摘要](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/verification.json)
- [完整 Flutter 测试日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/test-logs/flutter-full-final.log)
- [最终静态分析日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/test-logs/flutter-analyze-final-followup.log)
- [最终 APK 构建日志](C:/Users/Administrator/Desktop/study/Bettbox/dist/upstream-v1.20.4-final/test-logs/android-build-final.log)

最终 APK SHA-256：`c44d139fea17662270b23735c84e907c44f51b07a1105c61e491af61555de239`。所有 4 个构建输出哈希均与 build.json 匹配。

最终 APK 已覆盖安装到同一 MuMu 实例并重启界面；读取设备已安装 base.apk 的 SHA-256，与上述文件完全一致。最终 22 项核对全部通过：原订阅、节点选择、revision、instanceId、启动时间均保持，Root 接管健康，VPN 未并行连接，显示设置仍为 240 DPI / free rotation，测试 probe 未安装。

**设备后台与 APK 的提交区别**：MuMu 仍运行前一阶段完成 37 项网络矩阵验证的 daemon（`1.20.4-root.1`，提交 `2207e159`）。本轮未修改 Root 产品源码，未重新部署 final 内置 daemon，也未重跑 37 项网络矩阵；本轮实际增加的是完整 Flutter 回归、最终 APK 安装/启动、安装包哈希及现有 Root 会话保持验证。不得将其描述为 final daemon 已部署或网络矩阵已重新执行。
