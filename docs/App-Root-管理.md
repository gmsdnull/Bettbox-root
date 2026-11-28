# Bettbox App Root 管理

## 运行方式

Bettbox 只通过 App 自主管理 Root 后台：APK 内包含双架构 daemon、网络脚本和所需规则数据。用户在 Android 连接设置中明确操作后，App 校验 payload 的 SHA-256，再通过 `su` 将当前版本部署到 `/data/adb/bettbox/app-runtime/releases/` 并启动独立 supervisor。

此流程**不安装、不依赖、不启停或卸载 Magisk、KernelSU、APatch 模块**，也不调用这些管理器的模块安装命令。Root 管理器仅负责给 Bettbox App 授予 `su` 权限；使用 KernelSU 时，需先在其管理器中手动授权。

## 使用流程

1. 安装 `dist/app-root/Bettbox-Android-<版本>-app-root-debug.apk`。
2. 在 Root 管理器中为 Bettbox App 单独授予 Root 权限。
3. 打开 Bettbox「设置 -> 应用 -> Android connection」，点击「部署 App Root 服务」并确认。
4. 部署完成后立即生效，无需重启。启用 Root 模式，再点击「已授权，连接服务」建立配对并查看状态。
5. 重启设备后 App Root 后台不会由模块自启；打开 Bettbox 并点「已授权，连接服务」即可重新启动/连接 App 管理的后台。

如果设备上仍装有旧版 Bettbox 模块，App 不会自动停用或删除它。请先在 Root 管理器中自行停用/卸载旧版，避免两个后台竞争同一网络资源。

## 管理行为

- **部署 / 更新 / 修复**：仅替换 Bettbox App 管理的版本目录，部署失败时恢复先前 App 版本；保存的配置及规则数据不清除。
- **连接服务**：通过 `su` 启动 App supervisor 并生成/读取 App Root 配对令牌；不走模块 bootstrap。
- **卸载 App Root 服务**：先停止 Root 接管和 supervisor，再移除 `/data/adb/bettbox/app-runtime`；保留其余 Root 数据和配置，无需重启。
- **VPN / Root 切换**：在切换前验证旧后端已停止，避免 VPN 与 Root 同时接管。
- **App 被卸载**：App supervisor 监测到其所属 App 包消失后会自行停止并清理网络接管。

## 支持范围

- Android 7.0 / API 24 及以上。
- `arm64-v8a` 和 `x86_64`。
- 需要一个可工作的 `su` 实现及对 Bettbox App 的显式授权；不需要安装 Bettbox Root 模块。

## 构建

```powershell
python .\scripts\build_android_root.py --fetch-assets --apk
```

脚本输出双 ABI App Root payload 与 debug APK 到 `dist/app-root/`，APK 内 payload 与元数据哈希会在构建时复核。脚本不会构建或输出 Root 管理器模块包。

## 本轮验证

- Dart 静态分析与 Flutter Root 回归：通过，具体结果见本轮交付记录。
- Go App Root daemon 回归：包括 payload release ID 与生命周期命令参数覆盖。
- APK 构建 / 签名 / payload 校验及设备上的 Root 授权、实际网络接管：以本轮构建和设备验证结果为准；没有在设备执行的项目不会标记为通过。

## root.5 DNS 更新与验证（2026-11-28）

root.5 保留透明 DNS 独立 UDP 回包和 TUN 分发修复，并为独立 Root 后台补齐 Android `system` DNS 初始化。后台在恢复配置前读取当前默认网络的 DNS，每 15 秒刷新一次；仅使用该网络配置的服务器，不混用蜂窝 IMS 网络，也不添加公共后备 DNS。DNS 客户端通过不可变原子快照发布，并使用 Root 出站绕过标记，避免被再次接管。用户的 `nameserver-policy` 无需修改。

本次按用户要求在 MuMu Android 15 / x86_64 完成部署和复测：APK 已覆盖安装，运行中后台的 SHA-256 与 root.5 构建一致。原配置、运行意图、配对信息、节点选择和 TPROXY 模式均保留。

| 验证项 | 实测结果 |
| --- | --- |
| TPROXY 受控探针 | 15/15 通过 |
| TUN 受控探针 | 15/15 通过 |
| 原订阅 `system` 策略下 UDP/TCP DNS | 2/2 通过，返回有效响应，无 SERVFAIL |
| 受控 wlan0 抓包 | TPROXY 20 个、TUN 16 个 TCP 控制包；DNS 载荷包均为 0 |
| 配置与清理 | 原文件哈希保持一致；测试应用、临时后台、fixture、IPv6 测试路由及地址已移除 |

受控探针覆盖 IPv4/IPv6 TCP、UDP、UDP/TCP DNS、私网 DNS、系统解析、回环直连，以及停止接管后的对照。抓包文件通过 ADB 拉取后校验 SHA-256，并逐包检查载荷；相关 Go 回归、双 ABI 构建、APK 签名和内嵌 payload 校验均通过。

受控 DNS 上游固定为本地 fixture，因此零 DNS 载荷结论只说明这组探针请求没有绕过接管。原订阅的 `system` 上游会按配置正常出站。MuMu 的 wlan0 是虚拟接口；IPv6 通过临时文档地址路由验证接管，未验证 IPv6 公网连通性。原 Redmi K40 Pro+ 已断开 USB，其 root.5 更新、原配置 DNS 复测和旧测试文件清理未在本次完成。

构建产物为 `dist/app-root/Bettbox-Android-1.19.10-root.5-app-root-debug.apk`，版本码为 `2026112802`。APK、内置运行包、构建记录、校验清单及脱敏验证证据压缩包见 [root.5 发布页](https://github.com/gmsdnull/Bettbox-root/releases/tag/app-root-1.19.10-root.5)。证据压缩包内的 `validation/report.json` 为完整报告，不包含订阅、配置备份或配对密钥。
