import 'dart:async';

import 'package:bett_box/clash/clash.dart';
import 'package:bett_box/common/common.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/providers/providers.dart';
import 'package:bett_box/state.dart';
import 'package:bett_box/widgets/widgets.dart';
import 'package:material_ui/material_ui.dart';

const _excludedTypes = {
  'direct',
  'reject',
  'rejectdrop',
  'pass',
  'compatible',
  'dns',
  'rematch',
};

bool canSetProxyDialer(Proxy proxy) =>
    !_excludedTypes.contains(proxy.type.toLowerCase());

Future<void> showProxyDialer(BuildContext context, Proxy proxy) async {
  final controller = globalState.appController;
  final profile = controller.ref.read(currentProfileProvider);
  if (profile == null || !context.mounted) return;
  final groups = controller.ref.read(currentGroupsStateProvider).value;
  final groupNames = {for (final group in groups) group.name};
  final nodes = <String, Proxy>{};
  for (final group in groups) {
    for (final node in group.all) {
      if (node.name != proxy.name &&
          !groupNames.contains(node.name) &&
          canSetProxyDialer(node)) {
        nodes[node.name] = node;
      }
    }
  }
  await showDialog<void>(
    context: context,
    builder: (_) => _ProxyDialerDialog(
      profileId: profile.id,
      name: proxy.name,
      initial: profile.proxyDialers[proxy.name],
      nodes: nodes.keys.toList()..sort(),
    ),
  );
}

class _ProxyDialerDialog extends StatefulWidget {
  final String profileId;
  final String name;
  final String? initial;
  final List<String> nodes;

  const _ProxyDialerDialog({
    required this.profileId,
    required this.name,
    required this.initial,
    required this.nodes,
  });

  @override
  State<_ProxyDialerDialog> createState() => _ProxyDialerDialogState();
}

class _ProxyDialerDialogState extends State<_ProxyDialerDialog> {
  late String? _front = widget.initial;
  String _query = '';
  bool _saving = false;

  Future<void> _save() async {
    if (_saving) return;
    setState(() => _saving = true);
    final controller = globalState.appController;
    try {
      final saved = await controller.safeRun(() async {
        final profile = controller.ref.read(currentProfileProvider);
        if (profile == null || profile.id != widget.profileId) {
          throw appLocalizations.proxyDialerProfileChanged;
        }
        final front = _front;
        final choices = {...profile.proxyDialers};
        if (front == null) {
          choices.remove(widget.name);
        } else {
          choices[widget.name] = front;
        }
        for (final origin in choices.keys) {
          final visited = <String>{};
          var current = origin;
          while (choices[current]?.isNotEmpty == true) {
            if (!visited.add(current)) {
              throw appLocalizations.proxyDialerCycle;
            }
            current = choices[current]!;
          }
        }
        if (front != null &&
            front.isNotEmpty &&
            !widget.nodes.contains(front)) {
          throw appLocalizations.proxyDialerUnavailable;
        }
        final candidate = profile.copyWith(proxyDialers: choices);
        final setup = await globalState.buildSetupParams(
          patchConfig: globalState.config.patchClashConfig,
          profile: candidate,
        );
        final error = await clashCore.validateConfig('', setup: setup);
        if (error.isNotEmpty) throw error;
        if (controller.ref.read(currentProfileProvider)?.id !=
            widget.profileId) {
          throw appLocalizations.proxyDialerProfileChanged;
        }
        controller.ref
            .read(profilesProvider.notifier)
            .updateProfile(
              widget.profileId,
              (latest) => latest.copyWith(proxyDialers: choices),
            );
        await controller.savePreferences();
        return true;
      }, silence: false);
      if (saved == true && mounted) Navigator.of(context).pop();
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Widget _option(String? value, String title) => ListTile(
    title: EmojiText(title),
    trailing: _front == value ? const Icon(Icons.check) : null,
    enabled: !_saving,
    onTap: () => setState(() => _front = value),
  );

  @override
  Widget build(BuildContext context) {
    final nodes = widget.nodes.where(
      (name) => name.toLowerCase().contains(_query.toLowerCase()),
    );
    return PopScope(
      canPop: !_saving,
      child: CommonDialog(
        title: appLocalizations.frontProxy,
        actions: [
          TextButton(
            onPressed: _saving ? null : () => Navigator.of(context).pop(),
            child: Text(appLocalizations.cancel),
          ),
          FilledButton(
            onPressed: _saving ? null : _save,
            child: Text(appLocalizations.save),
          ),
        ],
        child: SizedBox(
          width: 420,
          height: MediaQuery.sizeOf(context).height * 0.55,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              EmojiText(widget.name, style: context.textTheme.titleMedium),
              const SizedBox(height: 8),
              Text(appLocalizations.proxyDialerDescription),
              const SizedBox(height: 12),
              TextField(
                enabled: !_saving,
                decoration: InputDecoration(
                  hintText: appLocalizations.search,
                  prefixIcon: const Icon(Icons.search),
                ),
                onChanged: (value) => setState(() => _query = value),
              ),
              Expanded(
                child: ListView(
                  children: [
                    _option(null, appLocalizations.proxyDialerInherit),
                    _option('', appLocalizations.proxyDialerNone),
                    if (_front != null &&
                        _front!.isNotEmpty &&
                        !widget.nodes.contains(_front))
                      ListTile(
                        title: EmojiText(_front!),
                        subtitle: Text(appLocalizations.proxyDialerUnavailable),
                        enabled: false,
                      ),
                    for (final node in nodes) _option(node, node),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
