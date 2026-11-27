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
