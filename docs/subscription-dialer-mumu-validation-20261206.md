# 订阅节点前置代理 MuMu 验收（2026-12-06）

本轮接续会话 `8239fc2d-0ab7-4247-8dd8-663a09fdbd64`，补齐普通订阅节点和 provider 节点的前置代理验收、订阅刷新和应用重启后的保留检查，并恢复模拟器原配置。功能测试全部通过，本轮未发现新的产品代码缺陷，修正了临时验收脚本中的节点查找、界面导航和配置槽切换读取问题。

## 被测版本

- MuMu Android 15 / x86_64，应用 `com.appshub.bettbox.debug`，Root TPROXY 模式。
- APK：`dist/app-root/Bettbox-Android-1.19.10-root.6-app-root-debug.apk`。
- APK SHA-256：`107175426d6a58e6acbaec9327fd1beee9c5055619b384638ccd43723417bb6e`。
- x86_64 Root 核心 SHA-256：`19938af35b2bda0f60b8722cc40692e1239fecc8dd0eecdd619d78de53c20d19`。
- 设备上的 APK 和 Root 核心均与上述交付文件一致。
- 构建记录的源提交：`4e5c505a85f0e97d63424b623d7f185c16f268f6`；源码工作区指纹：`b6f8bd67d441b99013ea33017393ca83437d840d413a6775289577d572c7b17d`。本轮添加验收文档之前，重新计算指纹与构建记录一致。

## 方法与结果

通过临时 URL 订阅导入 `MuMu-Dialer-Test`，同时提供顶层订阅节点和 HTTP provider 节点。使用 App 的「代理 → 长按节点 → 前置代理」入口保存设置，以独立 Android 应用 UID `10058` 发起 TCP 请求，并核对前置、落地和 HTTP 目标日志。

本机测试服务仅监听 `127.0.0.1`，通过 ADB reverse 提供给模拟器：前置 A 为 `18103`，前置 C 为 `18105`，落地 B 为 `18104`，订阅和 HTTP 目标为 `18101`。测试目标为文档地址 `203.0.113.9:18081`；通过结果要求收到指定正文，且逐跳日志符合所选前置。恢复订阅设置时，B 使用订阅原有的 C 前置。

| 验收项 | 结果与证据 |
| --- | --- |
| 普通订阅节点继承前置 | PASS；B 经订阅原有 C 到达落地和目标，沿用上一轮记录 |
| 普通订阅节点改为 A | PASS；配置保存且实际请求经 A 到达 B，沿用上一轮记录 |
| 普通订阅节点取消前置 | PASS；实际请求直接到 B，无前置日志，沿用上一轮记录 |
| 普通订阅节点恢复订阅 | PASS；本地覆盖移除，实际请求恢复经 C，沿用上一轮记录 |
| 普通节点回路拒绝 | PASS；提示回路，保存映射与运行修订号不变，原链路仍可用，沿用上一轮记录 |
| provider 节点继承前置 | PASS；B 经订阅原有 C 到达目标 |
| provider 节点改为 A | PASS；保存到 provider 覆盖配置，实际请求经 A 到达 B |
| provider 节点取消前置 | PASS；实际请求直接到 B，无前置日志 |
| provider 节点恢复订阅 | PASS；本地覆盖移除，实际请求恢复经 C |
| provider 继承回路拒绝 | PASS；B 原本经 C，尝试让 C 经 B 被拒绝；保存映射和运行修订号不变，拒绝后原链路仍可用 |
| provider 本地回路拒绝 | PASS；B 已经经 A，尝试让 A 经 B 被拒绝；保存映射和运行修订号不变，拒绝后原链路仍可用 |
| 订阅内容更新 | PASS；实际修改测试订阅的节点参数，点击首页更新按钮，确认更新时间及生成配置中的参数变化；普通节点和 provider 的前置选择均保留，provider 流量仍经 A |
| 应用强制关闭并重开 | PASS；两类前置选择和更新后的节点参数均保留，provider 流量仍经 A |

合并两轮记录并按用例名去重，共 **19 个功能用例通过**，包含 **14 轮实际 TCP 流量检查、3 个回路拒绝检查、2 个保存状态检查**。provider 继承测试曾重复执行，统计时只计一次；Instrumentation 重复输出的 PASS 行也不重复计数。

## 复跑的代码检查

```text
cd core
  go test . -count=1
cd core/Clash.Meta
  go test ./config ./adapter/provider ./component/proxydialer -count=1
flutter test test/models/proxies_style_test.dart
dart analyze lib/views/proxies/proxy_dialer.dart lib/views/proxies/actions.dart lib/models/profile.dart lib/controller.dart lib/providers/state.dart lib/state.dart
git diff --check
```

Go 核心及相关 Mihomo 测试通过；`component/proxydialer` 包编译通过，该包自身没有测试文件。Flutter 6 项测试通过，Dart 静态检查无问题，Git 差异格式检查通过。构建和签名验证使用上一轮成功日志；本轮核验了安装产物和源码指纹，未重新构建 APK。

## 验收脚本修正

- provider 节点不在生成配置的顶层 `proxies` 数组中。改为检查 provider 的 `override.proxy-dialers`、应用保存值及实际逐跳流量，解决上一轮的 `StopIteration` 中断。
- 更新入口使用当前界面中首页配置卡片的「更新」按钮，并修正页面导航坐标。
- 刷新时会提交新配置槽并清理旧槽。读取配置时若遇到旧槽已删除，则重读活动槽，并检查读取前后的槽和修订号一致，避免将切换过程误判为功能失败。
- Android 查询已卸载探针包会返回非零退出码。清理阶段按包是否存在判定卸载结果，继续完成剩余清理。

## 恢复与证据

- 启动前恢复备份中的全部 **208 个文件**，逐一 SHA-256 校验通过。
- 恢复原配置修订号 **24**、节点选择、规则模式、TPROXY 和运行意图；重开应用后核心、网络均就绪，无后台错误。
- 重开后 **40 个订阅及配对文件**的 SHA-256 仍与备份一致。主配置 JSON 仅因新版模型保存新增一个空的 `proxyDialers: {}` 默认字段；补齐该默认字段后，其余内容与原配置完全一致。
- 原配置下的实际公网请求通过：Google 返回 **204**、京东移动首页返回 **200**、Telegram 返回 **200**。
- 临时测试订阅已移除，临时探针已卸载；测试 ADB reverse 映射、设备临时目录和本机 fixture 完成清理。

原配置备份保留在上一会话的临时目录，不进入交付证据。恢复及清理的最终结果记录于 `dist/subscription-dialer-mumu-20261206/restoration.json`；脱敏证据目录同时包含安装版本标识、去重功能用例、逐跳事件、探针输出、测试配置、相关测试日志和 SHA-256 清单。

本轮范围为 MuMu 的 Root TPROXY 模式下，普通订阅节点和同一 HTTP provider 中节点的 TCP 前置代理。UDP 参数变化仅用于证明订阅内容确实更新，不代表完成 UDP 链路验收；实体设备、其他协议及其他运行模式不在本轮实测范围。
