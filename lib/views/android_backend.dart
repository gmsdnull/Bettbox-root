import 'dart:async';

import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/controller.dart';
import 'package:bett_box/providers/providers.dart';
import 'package:bett_box/state.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

class AndroidBackendPanel extends ConsumerStatefulWidget {
  const AndroidBackendPanel({super.key, this.showSelector = true});

  final bool showSelector;

  @override
  ConsumerState<AndroidBackendPanel> createState() =>
      _AndroidBackendPanelState();
}

class _AndroidBackendPanelState extends ConsumerState<AndroidBackendPanel> {
  bool _working = false;
  String? _actionError;

  String _modeLabel(String mode) => switch (mode) {
    'rule' => '规则',
    'global' => '全局',
    'direct' => '直连',
    _ => mode,
  };
  @override
  void initState() {
    super.initState();
    unawaited(_loadRuntime());
  }

  Future<void> _loadRuntime() async {
    try {
      await rootRuntimeManager.load();
    } catch (_) {}
  }

  Future<void> _perform(Future<void> Function() action) async {
    if (_working || androidBackend.switching) return;
    setState(() {
      _working = true;
      _actionError = null;
    });
    try {
      await action();
    } catch (error) {
      if (mounted) setState(() => _actionError = error.toString());
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _installRuntime() async {
    final confirmed = await globalState.showMessage(
      title: '部署 App Root 服务？',
      message: const TextSpan(
        text: '需要 Bettbox 已获得 Root 权限。App 会校验内置运行文件并通过 su 部署 Root 后台，不安装任何模块，部署后立即生效且无需重启设备。',
      ),
    );
    if (!mounted || confirmed != true) return;
    await _perform(() => rootRuntimeManager.install());
  }

  Future<void> _uninstallRuntime() async {
    final confirmed = await globalState.showMessage(
      title: '卸载 App Root 服务？',
      message: const TextSpan(
        text: '将停止 Root 代理并恢复 Android VPN 模式。App Root 文件会被移除，配置文件和配置缓存会保留；无需重启设备。',
      ),
    );
    if (!mounted || confirmed != true) return;
    await _perform(() async {
      if (androidBackend.isRoot && androidBackend.status != null) {
        await globalState.appController.selectAndroidBackend(
          AndroidBackendMode.vpn,
        );
      }
      await rootRuntimeManager.uninstall();
    });
  }

  Future<void> _select(AndroidBackendMode mode) async {
    if (androidBackend.mode == mode) return;
    final toRoot = mode == AndroidBackendMode.root;
    final confirmed = await globalState.showMessage(
      title: toRoot ? '切换到 Bettbox Root 模式？' : '切换到 Android VPN 模式？',
      message: TextSpan(
        text: toRoot
            ? '将停止 Android VPN。请先部署 App Root 服务并为 Bettbox 开启 Root 权限；Root 后台若已运行，App 会连接并保留其配置。'
            : '将停止 Root 内核，确认停止后再启用 Android VPN 模式。切换后需手动启动 VPN。',
      ),
    );
    if (mounted && confirmed == true) {
      await _perform(
        () => globalState.appController.selectAndroidBackend(mode),
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final initialized = ref.watch(initProvider);
    return ListenableBuilder(
      listenable: Listenable.merge([androidBackend, rootRuntimeManager]),
      builder: (context, _) {
        final root = androidBackend.isRoot;
        final runtime = rootRuntimeManager.info;
        final status = androidBackend.status;
        final hello = androidBackend.hello;
        final error =
            _actionError ??
            rootRuntimeManager.error?.message ??
            androidBackend.error?.message;
        final busy =
            _working ||
            rootRuntimeManager.working ||
            androidBackend.switching ||
            !initialized;
        return Card(
          margin: EdgeInsets.zero,
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  widget.showSelector ? 'Android 连接方式' : 'Bettbox Root 管理',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
                if (widget.showSelector) ...[
                  const SizedBox(height: 8),
                  SwitchListTile.adaptive(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('启用 Root 模式'),
                    subtitle: const Text('开启后，首页原有启动开关会启动或停止 Root 内核。'),
                    value: root,
                    onChanged: busy
                        ? null
                        : (enabled) => _select(
                            enabled
                                ? AndroidBackendMode.root
                                : AndroidBackendMode.vpn,
                          ),
                  ),
                ],
                const Text('默认由 App 通过 su 部署 Root 后台，不安装任何模块，部署后立即生效且无需重启设备。'),
                const Text(
                  '请先在 Root 管理器中为 Bettbox 开启 Root 权限；App 不会安装或依赖 Root 模块。',
                ),

                if (runtime != null) ...[
                  Text(
                    'Root 服务：${runtime.installed ? '已安装' : '未安装'}'
                    '${runtime.manager.isEmpty ? '' : ' · ${runtime.manager}'}',
                  ),
                  const Text('运行来源：App 管理（su）'),
                  if (runtime.bundledVersion.isNotEmpty)
                    Text(
                      '内置版本：${runtime.bundledVersion}'
                      '${runtime.installedVersion.isEmpty ? '' : ' · 已安装版本：${runtime.installedVersion}'}',
                    ),
                  if (runtime.installed && !runtime.serviceStarted)
                    const Text(
                      'Root 服务已部署，请确认已为 Bettbox 开启 Root 权限，再点击“已授权，连接服务”。',
                    ),
                  if (runtime.installed && runtime.serviceStarted)
                    const Text('App Root 服务已部署并运行，无需重启设备。'),
                ],
                const SizedBox(height: 8),
                if (status != null) ...[
                  Text('控制服务已连接 · ${status.isRunning ? '内核运行中' : '内核已停止'}'),
                  Text(switch (status.networkMode) {
                    'tproxy' => status.networkReady ? '透明代理已就绪' : '透明代理未启用',
                    'explicit' => '手动代理地址：127.0.0.1:17980 · 不会自动接管 Android 流量',
                    _ => status.networkReady ? '网络已就绪' : '网络未就绪',
                  }),
                  if (status.desiredRunning && !status.isRunning)
                    const Text('已请求启动，内核尚未就绪。'),
                  if (status.revision > 0)
                    Text(
                      '当前配置：${status.profileName.isEmpty ? status.profileId : status.profileName}（修订号 ${status.revision}）',
                    ),
                  if (status.revision == 0) const Text('尚未向后台服务应用配置。'),
                  if (status.mode.isNotEmpty)
                    Text('出站模式：${_modeLabel(status.mode)}'),
                  if (hello != null && widget.showSelector)
                    Text(
                      [
                        hello.coreVersion,
                        hello.abi,
                        hello.sourceCommit,
                      ].where((value) => value.isNotEmpty).join(' · '),
                    ),
                  if (status.lastError.isNotEmpty)
                    Text(
                      status.lastError,
                      style: TextStyle(
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                ] else ...[
                  Text(
                    root ? '尚未连接 Root 控制服务，无法确认运行状态。' : '请先部署 App Root 服务，并在 Root 管理器中为 Bettbox 开启 Root 权限后连接。',
                  ),
                ],
                if (error != null)
                  Text(
                    error,
                    style: TextStyle(
                      color: Theme.of(context).colorScheme.error,
                    ),
                  ),
                if (root && widget.showSelector) ...[
                  const Text(
                    '退出应用不会停止 App Root 后台。切回 VPN 模式前，必须连接 Root 控制服务，以确认 Root 内核已停止。',
                  ),
                  const Text('如需更换配对密钥，请卸载后重新部署 App Root 服务。'),
                ],
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 4,
                  children: [
                    FilledButton.tonal(
                      onPressed: busy || runtime?.payloadAvailable != true
                          ? null
                          : _installRuntime,
                      child: Text(
                        runtime?.installed == true
                            ? (runtime?.installedVersion ==
                                      runtime?.bundledVersion
                                  ? '修复 App Root 服务'
                                  : '更新 App Root 服务')
                            : '部署 App Root 服务',
                      ),
                    ),
                    OutlinedButton(
                      onPressed: busy
                          ? null
                          : () => _perform(() async {
                              await androidBackend.pair();
                              await rootRuntimeManager.load();
                            }),
                      child: const Text('已授权，连接服务'),
                    ),
                    if (runtime?.installed == true || root)
                      OutlinedButton(
                        onPressed: busy ? null : _uninstallRuntime,
                        child: const Text('卸载 Root 服务'),
                      ),
                    OutlinedButton(
                      onPressed: busy
                          ? null
                          : () => _perform(() async {
                              await androidBackend.refresh(forceHello: true);
                            }),
                      child: const Text('刷新状态'),
                    ),
                  ],
                ),
                if (busy) const LinearProgressIndicator(),
              ],
            ),
          ),
        );
      },
    );
  }
}
