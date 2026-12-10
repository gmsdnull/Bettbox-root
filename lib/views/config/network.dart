import 'dart:async';

import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/common/common.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/providers/providers.dart';
import 'package:bett_box/state.dart';
import 'package:bett_box/widgets/widgets.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

bool showVpnRestartTip(WidgetRef ref) {
  if (!system.isAndroid || ref.read(androidRootSelectedProvider)) return false;
  final isVpnEnabled = ref.read(vpnSettingProvider).enable;
  final isCoreRunning = ref.read(runTimeProvider) != null;
  if (!isVpnEnabled || !isCoreRunning) return false;
  globalState.showNotifier(
    appLocalizations.vpnTip,
    actionLabel: appLocalizations.restart,
    showCountdown: true,
    onAction: () async {
      await globalState.appController.restartCore();
      globalState.showNotifier(appLocalizations.success);
    },
  );
  return true;
}

Future<void> _handleNetworkConfigChange(WidgetRef ref) async {
  if (showVpnRestartTip(ref)) return;
  unawaited(globalState.appController.updateClashConfig());
}

class VPNItem extends ConsumerWidget {
  const VPNItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final enable = ref.watch(
      vpnSettingProvider.select((state) => state.enable),
    );
    return ListItem.switchItem(
      title: const Text('VPN'),
      subtitle: Text(appLocalizations.vpnEnableDesc),
      delegate: SwitchDelegate(
        value: enable,
        onChanged: (value) async {
          ref
              .read(vpnSettingProvider.notifier)
              .updateState((state) => state.copyWith(enable: value));
        },
      ),
    );
  }
}

class TUNItem extends ConsumerWidget {
  const TUNItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final enable = ref.watch(
      patchClashConfigProvider.select((state) => state.tun.enable),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.tun),
      subtitle: Text(appLocalizations.tunDesc),
      delegate: SwitchDelegate(
        value: enable,
        onChanged: (value) async {
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState((state) => state.copyWith.tun(enable: value));
        },
      ),
    );
  }
}

class AllowBypassItem extends ConsumerWidget {
  const AllowBypassItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final allowBypass = ref.watch(
      vpnSettingProvider.select((state) => state.allowBypass),
    );
    return ListItem.switchItem(
      title: Text(appLocalizations.allowBypass),
      subtitle: Text(appLocalizations.allowBypassDesc),
      delegate: SwitchDelegate(
        value: allowBypass,
        onChanged: (bool value) async {
          ref
              .read(vpnSettingProvider.notifier)
              .updateState((state) => state.copyWith(allowBypass: value));
          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class VpnSystemProxyItem extends ConsumerWidget {
  const VpnSystemProxyItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final systemProxy = ref.watch(
      vpnSettingProvider.select((state) => state.systemProxy),
    );
    return ListItem.switchItem(
      title: Text(appLocalizations.systemProxy),
      subtitle: Text(appLocalizations.vpnSystemProxyDesc),
      delegate: SwitchDelegate(
        value: systemProxy,
        onChanged: (bool value) async {
          ref
              .read(vpnSettingProvider.notifier)
              .updateState((state) => state.copyWith(systemProxy: value));
          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class SystemProxyItem extends ConsumerWidget {
  const SystemProxyItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final systemProxy = ref.watch(
      networkSettingProvider.select((state) => state.systemProxy),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.systemProxy),
      subtitle: Text(appLocalizations.systemProxyDesc),
      delegate: SwitchDelegate(
        value: systemProxy,
        onChanged: (bool value) async {
          ref
              .read(networkSettingProvider.notifier)
              .updateState((state) => state.copyWith(systemProxy: value));
        },
      ),
    );
  }
}

class StrictRouteItem extends ConsumerWidget {
  const StrictRouteItem({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final strictRoute = ref.watch(
      patchClashConfigProvider.select((state) => state.tun.strictRoute),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.strictRoute),
      subtitle: Text(appLocalizations.strictRouteDesc),
      delegate: SwitchDelegate(
        value: strictRoute,
        onChanged: (value) async {
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState((state) => state.copyWith.tun(strictRoute: value));

          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class IcmpForwardingItem extends ConsumerWidget {
  const IcmpForwardingItem({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    // Note: inverted because disableIcmpForwarding=true means disabled
    // UI shows "Enable ICMP forwarding"
    final icmpForwarding = ref.watch(
      patchClashConfigProvider.select(
        (state) => !state.tun.disableIcmpForwarding,
      ),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.icmpForwarding),
      subtitle: Text(appLocalizations.icmpForwardingDesc),
      delegate: SwitchDelegate(
        value: icmpForwarding,
        onChanged: (value) async {
          // Invert before passing to core
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState(
                (state) => state.copyWith.tun(disableIcmpForwarding: !value),
              );

          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class DnsHijackItem extends ConsumerWidget {
  const DnsHijackItem({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final dnsHijack = ref.watch(
      patchClashConfigProvider.select(
        (state) => state.tun.dnsHijack.isNotEmpty,
      ),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.dnsHijack),
      subtitle: Text(appLocalizations.dnsHijackDesc),
      delegate: SwitchDelegate(
        value: dnsHijack,
        onChanged: (value) async {
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState(
                (state) => state.copyWith.tun(
                  dnsHijack: value ? ['any:53', 'tcp://any:53'] : [],
                ),
              );
          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class EndpointIndependentNatItem extends ConsumerWidget {
  const EndpointIndependentNatItem({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final endpointIndependentNat = ref.watch(
      patchClashConfigProvider.select(
        (state) => state.tun.endpointIndependentNat,
      ),
    );

    return ListItem.switchItem(
      title: Text(appLocalizations.endpointIndependentNat),
      subtitle: Text(appLocalizations.endpointIndependentNatDesc),
      delegate: SwitchDelegate(
        value: endpointIndependentNat,
        onChanged: (value) async {
          if (value) {
            final res = await globalState.showMessage(
              title: appLocalizations.tip,
              message: TextSpan(
                text: appLocalizations.endpointIndependentNatConfirmDesc,
              ),
            );
            if (res != true) return;
          }
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState(
                (state) => state.copyWith.tun(endpointIndependentNat: value),
              );
          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class TunStackItem extends ConsumerWidget {
  const TunStackItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final stack = ref.watch(
      patchClashConfigProvider.select((state) => state.tun.stack),
    );

    return ListItem.options(
      title: Text(appLocalizations.stackMode),
      subtitle: Text(stack.name),
      delegate: OptionsDelegate<TunStack>(
        value: stack,
        options: TunStack.values,
        textBuilder: (value) => value.name,
        onChanged: (value) async {
          if (value == null) {
            return;
          }
          ref
              .read(patchClashConfigProvider.notifier)
              .updateState((state) => state.copyWith.tun(stack: value));
          await _handleNetworkConfigChange(ref);
        },
        title: appLocalizations.stackMode,
      ),
    );
  }
}

class NetworkInterfaceItem extends ConsumerWidget {
  const NetworkInterfaceItem({super.key});

  @override
  Widget build(BuildContext context, ref) {
    final interfaceName = ref.watch(
      patchClashConfigProvider.select((state) => state.interfaceName),
    );

    return ListItem(
      title: Text(appLocalizations.networkInterface),
      subtitle: Text(
        interfaceName.isEmpty ? appLocalizations.auto : interfaceName,
      ),
      onTap: () async {
        final interfaces = await utils.getNetworkInterfaces();
        if (!context.mounted) return;
        final addresses = {
          for (final item in interfaces) item.name: item.addresses.join(', '),
        };
        final options = [
          '',
          if (interfaceName.isNotEmpty && !addresses.containsKey(interfaceName))
            interfaceName,
          ...addresses.keys,
        ];
        final value = await globalState.showAdaptiveSheet<String>(
          nested: isInBottomSheet(context),
          child: OptionsDialog<String>(
            title: appLocalizations.networkInterface,
            options: options,
            value: interfaceName,
            textBuilder: (value) =>
                value.isEmpty ? appLocalizations.auto : value,
            subtitleBuilder: (value) => addresses[value],
          ),
        );
        if (value == null || value == interfaceName) return;
        ref
            .read(patchClashConfigProvider.notifier)
            .updateState((state) => state.copyWith(interfaceName: value));
      },
    );
  }
}

class MtuItem extends ConsumerWidget {
  const MtuItem({super.key});

  Future<void> _showCustomMtuDialog(
    BuildContext context,
    WidgetRef ref,
    int currentMtu,
  ) async {
    String inputValue = '$currentMtu';
    String? errorText;
    final controller = TextEditingController(text: inputValue);

    final result = await globalState.showCommonDialog<bool>(
      child: StatefulBuilder(
        builder: (context, setState) {
          return CommonDialog(
            title: 'MTU',
            actions: [
              TextButton(
                onPressed: () {
                  Navigator.of(context).pop(false);
                },
                child: Text(appLocalizations.cancel),
              ),
              TextButton(
                onPressed: errorText == null && inputValue.isNotEmpty
                    ? () {
                        Navigator.of(context).pop(true);
                      }
                    : null,
                child: Text(appLocalizations.confirm),
              ),
            ],
            child: IdleFocusBuilder(
              builder: (_, focusNode) => TvTextField(
                focusNode: focusNode,
                builder: (tv) => TextField(
                  focusNode: tv.focusNode,
                  readOnly: tv.readOnly,
                  showCursor: tv.showCursor,
                  keyboardType: TextInputType.number,
                  controller: controller,
                  decoration: InputDecoration(
                    labelText: 'MTU',
                    errorText: errorText,
                    hintText: '1280-65535',
                  ),
                  onChanged: (value) {
                    inputValue = value;
                    // Real-time validation
                    if (value.isEmpty) {
                      setState(() {
                        errorText = appLocalizations.emptyTip('MTU');
                      });
                    } else {
                      final intValue = int.tryParse(value);
                      if (intValue == null) {
                        setState(() {
                          errorText = appLocalizations.numberTip('MTU');
                        });
                      } else if (intValue < 1280 || intValue > 65535) {
                        setState(() {
                          errorText = 'MTU Must be 1280-65535';
                        });
                      } else {
                        setState(() {
                          errorText = null;
                        });
                      }
                    }
                  },
                  onSubmitted: (value) {
                    if (errorText == null && value.isNotEmpty) {
                      Navigator.of(context).pop(true);
                    }
                  },
                ),
              ),
            ),
          );
        },
      ),
    );

    // Clean up controller
    controller.dispose();

    if (result == true && inputValue.isNotEmpty) {
      final intValue = int.tryParse(inputValue);
      if (intValue != null && intValue >= 1280 && intValue <= 65535) {
        ref
            .read(patchClashConfigProvider.notifier)
            .updateState((state) => state.copyWith.tun(mtu: intValue));
        await _handleNetworkConfigChange(ref);
      }
    }
  }

  @override
  Widget build(BuildContext context, ref) {
    final mtu = ref.watch(
      patchClashConfigProvider.select((state) => state.tun.mtu),
    );

    // Preset options
    final presetOptions = [9000, 4064];
    final isCustom = !presetOptions.contains(mtu);

    return ListItem.options(
      title: const Text('MTU'),
      subtitle: Text(isCustom ? '$mtu (${appLocalizations.custom})' : '$mtu'),
      delegate: OptionsDelegate<String>(
        value: isCustom ? 'custom' : '$mtu',
        options: ['9000', '4064', 'custom'],
        textBuilder: (value) {
          if (value == 'custom') {
            return '${appLocalizations.custom}...';
          }
          return value;
        },
        onChanged: (value) async {
          if (value == null) return;

          // If custom option selected
          if (value == 'custom') {
            await _showCustomMtuDialog(context, ref, mtu);
          } else {
            // Apply preset value directly
            final intValue = int.parse(value);
            ref
                .read(patchClashConfigProvider.notifier)
                .updateState((state) => state.copyWith.tun(mtu: intValue));
            await _handleNetworkConfigChange(ref);
          }
        },
        title: 'MTU',
      ),
    );
  }
}

class ProfileSwitchModeItem extends ConsumerWidget {
  const ProfileSwitchModeItem({super.key});

  String _text(ProfileSwitchMode mode) => switch (mode) {
    ProfileSwitchMode.hotReload => appLocalizations.hotReload,
    ProfileSwitchMode.fullRestart => appLocalizations.fullRestart,
  };

  String _desc(ProfileSwitchMode mode) => switch (mode) {
    ProfileSwitchMode.hotReload => appLocalizations.hotReloadDesc,
    ProfileSwitchMode.fullRestart => appLocalizations.fullRestartDesc,
  };

  @override
  Widget build(BuildContext context, ref) {
    final mode = ref.watch(
      networkSettingProvider.select((state) => state.profileSwitchMode),
    );

    return ListItem.options(
      title: Text(appLocalizations.profileSwitchMode),
      subtitle: Text(_text(mode)),
      delegate: OptionsDelegate<ProfileSwitchMode>(
        value: mode,
        options: ProfileSwitchMode.values,
        textBuilder: _text,
        subtitleBuilder: _desc,
        onChanged: (value) {
          if (value == null) return;
          ref
              .read(networkSettingProvider.notifier)
              .updateState((state) => state.copyWith(profileSwitchMode: value));
        },
        title: appLocalizations.profileSwitchMode,
      ),
    );
  }
}

class BypassDomainItem extends StatelessWidget {
  const BypassDomainItem({super.key});

  @override
  Widget build(BuildContext context) {
    return ListItem.next(
      title: Text(appLocalizations.bypassDomain),
      subtitle: Text(appLocalizations.bypassDomainDesc),
      delegate: NextDelegate(
        blur: false,
        actions: [
          Consumer(
            builder: (_, ref, _) {
              return IconButton(
                onPressed: () async {
                  final res = await globalState.showMessage(
                    title: appLocalizations.reset,
                    message: TextSpan(text: appLocalizations.resetTip),
                  );
                  if (res != true) {
                    return;
                  }
                  ref
                      .read(networkSettingProvider.notifier)
                      .updateState(
                        (state) =>
                            state.copyWith(bypassDomain: defaultBypassDomain),
                      );
                  await _handleNetworkConfigChange(ref);
                },
                tooltip: appLocalizations.reset,
                icon: const AppIcon(Icons.replay),
              );
            },
          ),
        ],
        title: appLocalizations.bypassDomain,
        widget: Consumer(
          builder: (_, ref, _) {
            final bypassDomain = ref.watch(
              networkSettingProvider.select((state) => state.bypassDomain),
            );
            return ListInputPage(
              title: appLocalizations.bypassDomain,
              items: bypassDomain,
              titleBuilder: (item) => Text(item),
              onChange: (items) async {
                ref
                    .read(networkSettingProvider.notifier)
                    .updateState(
                      (state) => state.copyWith(bypassDomain: List.from(items)),
                    );
                await _handleNetworkConfigChange(ref);
              },
            );
          },
        ),
      ),
    );
  }
}

class BypassPrivateRouteItem extends ConsumerWidget {
  const BypassPrivateRouteItem({super.key});

  void _showEditPage(BuildContext context, WidgetRef ref) {
    showExtend(
      context,
      builder: (_, type) => AdaptiveSheetScaffold(
        type: type,
        title: appLocalizations.bypassPrivateRoute,
        actions: [
          Consumer(
            builder: (_, ref, _) {
              return IconButton(
                onPressed: () async {
                  final res = await globalState.showMessage(
                    title: appLocalizations.reset,
                    message: TextSpan(text: appLocalizations.resetTip),
                  );
                  if (res != true) return;
                  ref
                      .read(networkSettingProvider.notifier)
                      .updateState(
                        (state) => state.copyWith(
                          bypassPrivateRouteAddress: system.isDesktop
                              ? defaultDesktopBypassPrivateRouteAddress
                              : defaultBypassPrivateRouteAddress,
                        ),
                      );
                  await _handleNetworkConfigChange(ref);
                },
                tooltip: appLocalizations.reset,
                icon: const AppIcon(Icons.replay),
              );
            },
          ),
        ],
        body: Consumer(
          builder: (_, ref, _) {
            final bypassPrivateRouteAddress = ref.watch(
              networkSettingProvider.select(
                (state) => state.realBypassPrivateRouteAddress,
              ),
            );
            return ListInputPage(
              title: appLocalizations.bypassPrivateRoute,
              items: bypassPrivateRouteAddress,
              titleBuilder: (item) => Text(item),
              onChange: (items) async {
                ref
                    .read(networkSettingProvider.notifier)
                    .updateState(
                      (state) => state.copyWith(
                        bypassPrivateRouteAddress: List.from(items),
                      ),
                    );
                await _handleNetworkConfigChange(ref);
              },
            );
          },
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context, ref) {
    final bypassPrivateRoute = ref.watch(
      networkSettingProvider.select((state) => state.bypassPrivateRoute),
    );
    return ListItem.switchItem(
      title: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(appLocalizations.bypassPrivateRoute),
          Tooltip(
            message: appLocalizations.edit,
            child: Material(
              color: Colors.transparent,
              child: InkResponse(
                radius: 16,
                highlightShape: BoxShape.circle,
                onTap: () => _showEditPage(context, ref),
                child: Padding(
                  padding: const EdgeInsets.all(7),
                  child: AppIcon(
                    Icons.settings_outlined,
                    size: 18,
                    color: context.colorScheme.onSurfaceVariant,
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
      subtitle: Text(appLocalizations.bypassPrivateRouteDesc),
      delegate: SwitchDelegate(
        value: bypassPrivateRoute,
        onChanged: (value) async {
          ref
              .read(networkSettingProvider.notifier)
              .updateState(
                (state) => state.copyWith(bypassPrivateRoute: value),
              );
          await _handleNetworkConfigChange(ref);
        },
      ),
    );
  }
}

class NetworkListView extends ConsumerWidget {
  const NetworkListView({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    if (ref.watch(androidRootSelectedProvider)) {
      return const _RootNetworkSettings();
    }
    final vpnSystemProxy =
        system.isAndroid &&
        ref.watch(vpnSettingProvider.select((state) => state.systemProxy));
    final networkItems = [
      if (system.isAndroid) ...generateSection(items: const [VPNItem()]),
      if (system.isAndroid)
        ...generateSection(
          title: 'VPN',
          items: [
            const AllowBypassItem(),
            const VpnSystemProxyItem(),
            if (vpnSystemProxy) const BypassDomainItem(),
          ],
        ),
      if (system.isDesktop)
        ...generateSection(
          title: appLocalizations.system,
          items: const [SystemProxyItem(), BypassDomainItem()],
        ),
      ...generateSection(
        title: appLocalizations.options,
        items: [
          if (system.isDesktop) const TUNItem(),
          if (!system.isAndroid) const StrictRouteItem(),
          const IcmpForwardingItem(),
          if (system.isDesktop) const DnsHijackItem(),
          const EndpointIndependentNatItem(),
          if (system.isDesktop) const NetworkInterfaceItem(),
          if (AppIdentity.isStandard) const TunStackItem(),
          const MtuItem(),
          if (system.isDesktop) const ProfileSwitchModeItem(),
          const BypassPrivateRouteItem(),
        ],
      ),
    ];
    return generateListView(networkItems);
  }
}

/// Root settings are independent of vpnSettingProvider and the Android VPN
/// lifecycle. Only the attached daemon owns and applies these values.
class _RootNetworkSettings extends ConsumerStatefulWidget {
  const _RootNetworkSettings();

  @override
  ConsumerState<_RootNetworkSettings> createState() =>
      _RootNetworkSettingsState();
}

class _RootNetworkSettingsState extends ConsumerState<_RootNetworkSettings> {
  Map<String, Object?>? _options;
  String? _error;
  bool _loading = false;
  bool _busy = false;
  int _generation = 0;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) unawaited(_load());
    });
  }

  Map<String, Object?> _decodeOptions(Object? value) {
    if (value is! Map<String, Object?>) {
      throw const FormatException('Invalid Root network options');
    }
    final access = value['accessControl'];
    final mtu = value['mtu'];
    if (value['bypassPrivate'] is! bool ||
        mtu is! int ||
        mtu < 1280 ||
        mtu > 65535 ||
        !const ['gvisor', 'system', 'mixed'].contains(value['stack']) ||
        access is! Map<String, Object?> ||
        access['enable'] is! bool ||
        !const ['acceptSelected', 'rejectSelected'].contains(access['mode']) ||
        access['acceptList'] is! List ||
        access['rejectList'] is! List ||
        !(access['acceptList'] as List).every((item) => item is String) ||
        !(access['rejectList'] as List).every((item) => item is String)) {
      throw const FormatException('Invalid Root network options');
    }
    return Map<String, Object?>.from(value);
  }

  Future<void> _load() async {
    if (!mounted || _loading || _busy) return;
    final generation = ++_generation;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      // Refresh is read-only and can reconnect; it never starts either backend.
      await androidBackend.requireStatus();
      if (!androidBackend.supports('getNetworkOptions') ||
          !androidBackend.supports('setNetworkOptions')) {
        if (mounted && generation == _generation) {
          setState(() {
            _options = null;
            _error = '当前 Root 后台不支持独立网络设置，请升级 Root 后台后重试。';
          });
        }
        return;
      }
      final options = _decodeOptions(
        await androidBackend.rpc('getNetworkOptions'),
      );
      if (!mounted || generation != _generation) return;
      setState(() => _options = options);
    } catch (_) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _options = null;
        _error = '无法读取 Root 网络设置，请连接兼容的 Root 后台或升级后台后刷新。';
      });
    } finally {
      if (mounted && generation == _generation) {
        setState(() => _loading = false);
      }
    }
  }

  Future<void> _save(Map<String, Object?> change) async {
    if (_busy || _loading || androidBackend.status == null) return;
    final generation = _generation;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final options = await androidBackend.mutate(() async {
        // Re-read under the same client lock so editing MTU/private routes
        // cannot overwrite an access list just changed on the Access page.
        final latest = _decodeOptions(
          await androidBackend.rpc('getNetworkOptions'),
        );
        return _decodeOptions(
          await androidBackend.rpc(
            'setNetworkOptions',
            data: {...latest, ...change},
            timeout: const Duration(seconds: 90),
          ),
        );
      });
      if (!mounted || generation != _generation) return;
      setState(() => _options = options);
      // A write can stop/restart capture; refresh the displayed actual state.
      try {
        await androidBackend.requireStatus();
      } catch (_) {}
    } catch (_) {
      if (!mounted || generation != _generation) return;
      setState(() {
        _options = null;
        _error = 'Root 设置保存失败或连接中断。后台会尝试回滚；请刷新确认设置及实际运行状态。';
      });
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _setMode(String? mode) async {
    if (mode == null || _busy || _loading) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await androidBackend.command('setNetwork', data: mode);
    } catch (_) {
      if (mounted) {
        setState(() => _error = 'Root 接管模式切换失败，请刷新查看后台实际模式和错误状态。');
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _editMtu(int current) async {
    var input = '$current';
    String? error;
    final value = await showDialog<int>(
      context: context,
      builder: (dialogContext) => StatefulBuilder(
        builder: (context, update) {
          void submit() {
            final mtu = int.tryParse(input);
            if (mtu == null || mtu < 1280 || mtu > 65535) {
              update(() => error = '请输入 1280–65535 之间的整数');
              return;
            }
            Navigator.of(dialogContext).pop(mtu);
          }

          return AlertDialog(
            title: const Text('Root TUN MTU'),
            content: TextFormField(
              initialValue: input,
              autofocus: true,
              keyboardType: TextInputType.number,
              decoration: InputDecoration(
                labelText: 'MTU（1280–65535）',
                errorText: error,
              ),
              onChanged: (value) => input = value,
              onFieldSubmitted: (_) => submit(),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.of(dialogContext).pop(),
                child: const Text('取消'),
              ),
              FilledButton(onPressed: submit, child: const Text('保存')),
            ],
          );
        },
      ),
    );
    if (mounted && value != null) await _save({'mtu': value});
  }

  @override
  Widget build(BuildContext context) {
    ref.listen(rootStatusProvider, (previous, next) {
      if (next == null) {
        _generation++;
        setState(() {
          _options = null;
          _loading = false;
        });
      } else if (previous == null || previous.instanceId != next.instanceId) {
        _generation++;
        _options = null;
        _loading = false;
        if (!_busy) unawaited(_load());
      }
    });
    final status = ref.watch(rootStatusProvider);
    final capabilities = ref.watch(rootCapabilitiesProvider);
    final supported =
        capabilities.contains('getNetworkOptions') &&
        capabilities.contains('setNetworkOptions');
    final options = _options;
    final enabled =
        status != null && supported && options != null && !_busy && !_loading;
    final mode = status?.networkMode;
    final captureMode = mode == 'tproxy' || mode == 'tun';
    final actualMode = switch (mode) {
      'tproxy' => 'TPROXY',
      'tun' => 'TUN',
      'explicit' => '显式代理（未接管系统流量）',
      _ => '未知',
    };
    return generateListView([
      ...generateSection(
        title: 'Root 网络',
        items: [
          ListTile(
            title: Text(status == null ? 'Root 后台未连接' : '实际模式：$actualMode'),
            subtitle: Text(
              status == null
                  ? '连接后台后可读取和保存设置。此页面不会启动 Android VPN 服务。'
                  : '内核：${status.coreReady ? '运行中' : '已停止'} · '
                        '网络接管：${status.networkReady ? '已启用' : '未启用'} · '
                        '运行意图：${status.desiredRunning ? '启动' : '停止'}',
            ),
            trailing: IconButton(
              tooltip: '刷新 / 连接 Root 后台',
              onPressed: _busy || _loading ? null : _load,
              icon: const Icon(Icons.refresh),
            ),
          ),
          if (_loading || _busy) const LinearProgressIndicator(),
          if (_error != null)
            ListTile(title: const Text('需要处理'), subtitle: Text(_error!)),
          if (status != null && !supported && !_loading)
            const ListTile(
              title: Text('请升级 Root 后台'),
              subtitle: Text('后台缺少 get/setNetworkOptions 能力，请升级 Root 后台后重试。'),
            ),
          if (status != null && status.lastError.isNotEmpty)
            ListTile(
              title: const Text('后台错误'),
              // Do not echo arbitrary provider errors, which may contain URLs.
              subtitle: Text(
                status.errorCode == 'rollback_failed'
                    ? '后台回滚未完成，请先检查实际接管状态，再刷新或重启 Root 后台。'
                    : 'Root 后台报告错误，请检查后台状态并刷新。',
              ),
            ),
          ListTile(
            title: const Text('Root 接管模式'),
            subtitle: Text(
              captureMode
                  ? '切换时后台会安全停止并恢复原运行状态。'
                  : '需要 Root 后台的网络接管能力才能接管系统流量。',
            ),
            trailing: captureMode
                ? DropdownButton<String>(
                    value: mode,
                    items: const [
                      DropdownMenuItem(value: 'tproxy', child: Text('TPROXY')),
                      DropdownMenuItem(value: 'tun', child: Text('TUN')),
                    ],
                    onChanged:
                        !_busy &&
                            !_loading &&
                            capabilities.contains('setNetwork')
                        ? _setMode
                        : null,
                  )
                : null,
          ),
          if (status != null && !capabilities.contains('setNetwork'))
            const ListTile(subtitle: Text('当前后台不支持切换接管模式，请升级 Root 后台。')),
        ],
      ),
      if (options != null)
        ...generateSection(
          title: 'Root 独立设置',
          items: [
            SwitchListTile(
              title: const Text('绕过私有网络'),
              subtitle: const Text(
                '同时影响 IPv4/IPv6 的 TCP、UDP 和应用 DNS；关闭后私网流量也交给内核处理。'
                '回环及组播等保留地址始终直连。',
              ),
              value: options['bypassPrivate'] as bool,
              onChanged: enabled
                  ? (value) => _save({'bypassPrivate': value})
                  : null,
            ),
            ListTile(
              title: const Text('Root TUN MTU'),
              subtitle: Text('${options['mtu']} · 仅 TUN 模式使用，TPROXY 模式保存供下次使用'),
              trailing: const Icon(Icons.edit_outlined),
              onTap: enabled ? () => _editMtu(options['mtu'] as int) : null,
            ),
            ListTile(
              title: const Text('Root TUN 协议栈'),
              subtitle: const Text('仅 TUN 模式使用；修改运行中的设置会安全重启 Root 接管。'),
              trailing: DropdownButton<String>(
                value: options['stack'] as String,
                items: const [
                  DropdownMenuItem(value: 'gvisor', child: Text('gvisor')),
                  DropdownMenuItem(value: 'system', child: Text('system')),
                  DropdownMenuItem(value: 'mixed', child: Text('mixed')),
                ],
                onChanged: enabled
                    ? (value) {
                        if (value != null) {
                          unawaited(_save({'stack': value}));
                        }
                      }
                    : null,
              ),
            ),
            const ListTile(
              title: Text('应用访问控制'),
              subtitle: Text(
                '在「应用分流」页面编辑允许/拒绝名单。共享 UID 一起生效；'
                '开启分流时共享系统 DNS（UID 0/1051）保守直连，无法精确归属到应用，'
                '可能绕过内核 DNS 规则。',
              ),
            ),
          ],
        ),
    ]);
  }
}
