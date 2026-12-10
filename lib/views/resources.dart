import 'dart:async';
import 'dart:io';

import 'package:bett_box/clash/clash.dart';
import 'package:bett_box/common/common.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/providers/app.dart';
import 'package:bett_box/providers/android_backend.dart';
import 'package:bett_box/providers/config.dart';
import 'package:bett_box/views/proxies/providers.dart';
import 'package:bett_box/state.dart';
import 'package:bett_box/widgets/widgets.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:path/path.dart' hide context;

bool _canApplyGeoConfig(WidgetRef ref) =>
    !ref.read(androidRootSelectedProvider) ||
    {
      'applyConfig',
      'validateConfig',
    }.every(ref.read(rootCapabilitiesProvider).contains);

@immutable
class GeoItem {
  final String label;
  final String key;
  final String fileName;

  const GeoItem({
    required this.label,
    required this.key,
    required this.fileName,
  });
}

class ResourcesView extends ConsumerStatefulWidget {
  const ResourcesView({super.key});

  @override
  ConsumerState<ResourcesView> createState() => _ResourcesViewState();
}

class _ResourcesViewState extends ConsumerState<ResourcesView> {
  bool? _showProviders;

  static const geoItems = <GeoItem>[
    GeoItem(label: 'GeoSite', fileName: geoSiteFileName, key: 'geosite'),
    GeoItem(label: 'MMDB', fileName: mmdbFileName, key: 'mmdb'),
    GeoItem(label: 'ASN', fileName: asnFileName, key: 'asn'),
    GeoItem(label: 'MRS', fileName: bundleMRSFileName, key: 'mrs'),
  ];

  Future<void> _handleSyncAll() async {
    if (!clashCore.supportsAction(ActionMethod.updateGeoData) ||
        ref.read(geoUpdatingKeysProvider).isNotEmpty) {
      return;
    }

    final syncItems = geoItems
        .where((geoItem) => geoItem.key != 'mrs')
        .toList();
    ref.read(geoUpdatingKeysProvider.notifier).value = syncItems
        .map((e) => e.key)
        .toSet();

    final errors = <String>[];
    try {
      await Future.wait(
        syncItems.map((geoItem) async {
          try {
            final message = await clashCore.updateGeoData(
              UpdateGeoDataParams(
                geoName: geoItem.fileName,
                geoType: geoItem.label,
              ),
            );
            if (message.isNotEmpty) {
              errors.add('${geoItem.label}: $message');
            }
          } catch (e) {
            errors.add('${geoItem.label}: $e');
          } finally {
            if (mounted) {
              ref.read(geoUpdatingKeysProvider.notifier).remove(geoItem.key);
            }
          }
        }),
      );
      if (errors.isNotEmpty) {
        unawaited(
          globalState.showMessage(
            title: appLocalizations.syncFailed,
            message: TextSpan(text: errors.join('\n')),
            cancelable: false,
          ),
        );
      }
    } finally {
      if (mounted) {
        ref.read(geoUpdatingKeysProvider.notifier).value = {};
      }
    }
  }

  Future<void> _handleResetAll() async {
    if (!_canApplyGeoConfig(ref)) return;
    final res = await globalState.showMessage(
      title: appLocalizations.reset,
      message: TextSpan(text: appLocalizations.resetTip),
    );
    if (res != true || !_canApplyGeoConfig(ref)) {
      return;
    }
    ref.read(patchClashConfigProvider.notifier).updateState((state) {
      return state.copyWith(geoXUrl: defaultGeoXUrl);
    });
    await globalState.appController.setupClashConfig();
  }

  Widget _buildTitleItem(String label, bool showProviders) {
    final isCurrent = _showProviders == showProviders;
    return GestureDetector(
      behavior: HitTestBehavior.opaque,
      onTap: isCurrent
          ? null
          : () => setState(() => _showProviders = showProviders),
      child: Text(
        label,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: isCurrent
            ? null
            : TextStyle(
                color: context.colorScheme.onSurfaceVariant.withValues(
                  alpha: 0.5,
                ),
              ),
      ),
    );
  }

  Widget _buildTitle() {
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Flexible(child: _buildTitleItem(appLocalizations.providers, true)),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 6),
          child: Text(
            '|',
            style: TextStyle(
              color: context.colorScheme.onSurfaceVariant.withValues(
                alpha: 0.5,
              ),
            ),
          ),
        ),
        Flexible(child: _buildTitleItem(appLocalizations.resources, false)),
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    ref.watch(androidRootSelectedProvider);
    ref.watch(rootCapabilitiesProvider);
    final canSync = clashCore.supportsAction(ActionMethod.updateGeoData);
    final canEditSources = _canApplyGeoConfig(ref);
    final canUpdateProviders =
        clashCore.supportsAction(ActionMethod.updateExternalProvider) &&
        clashCore.supportsAction(ActionMethod.getExternalProvider);
    final isUpdating = ref.watch(
      geoUpdatingKeysProvider.select((keys) => keys.isNotEmpty),
    );
    final hasProviders =
        clashCore.supportsAction(ActionMethod.getExternalProviders) &&
        ref.watch(providersProvider.select((state) => state.isNotEmpty));
    final showProviders = hasProviders && (_showProviders ??= true);
    final resources = ScrollEdgeRise(
      builder: (context, rise) => ListView(
        padding: EdgeInsets.only(
          bottom: 16.0 + MediaQuery.paddingOf(context).bottom,
          top: 8 + rise,
        ),
        children: [
          ListHeader(
            title: appLocalizations.geoBuiltInResources,
            padding: const EdgeInsets.only(
              left: 24,
              right: 8,
              top: 4,
              bottom: 8,
            ),
            actions: [
              if (Theme.of(context).materialTapTargetSize ==
                  MaterialTapTargetSize.padded)
                const SizedBox(height: kMinInteractiveDimension),
            ],
          ),
          ...generateSection(
            items: geoItems.map((geoItem) => GeoDataListItem(geoItem: geoItem)),
          ),
        ],
      ),
    );
    final syncIcon = isUpdating
        ? const SizedBox(
            width: 24,
            height: 24,
            child: SyncedLoading(
              size: 24,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
          )
        : null;

    return CommonScaffold(
      title: hasProviders ? null : appLocalizations.resources,
      titleWidget: hasProviders ? _buildTitle() : null,
      actions: showProviders
          ? [
              IconButton(
                onPressed: canUpdateProviders
                    ? () => updateExternalProviders(ref, context)
                    : null,
                tooltip: appLocalizations.update,
                icon: const AppIcon(Icons.sync),
              ),
            ]
          : hasProviders
          ? [
              CommonPopupBox(
                targetBuilder: (open) {
                  return IconButton(
                    onPressed: () {
                      open(offset: const Offset(0, 20));
                    },
                    tooltip: appLocalizations.more,
                    icon: syncIcon ?? const AppIcon(Icons.more_vert),
                  );
                },
                popup: CommonPopupMenu(
                  items: [
                    PopupMenuItemData(
                      icon: Icons.sync,
                      label: appLocalizations.syncAll,
                      onPressed: isUpdating || !canSync ? null : _handleSyncAll,
                    ),
                    PopupMenuItemData(
                      icon: Icons.replay,
                      label: appLocalizations.reset,
                      onPressed: canEditSources ? _handleResetAll : null,
                    ),
                  ],
                ),
              ),
            ]
          : [
              IconButton(
                icon: const AppIcon(Icons.replay),
                onPressed: canEditSources ? _handleResetAll : null,
                tooltip: appLocalizations.reset,
              ),
              IconButton(
                icon: syncIcon ?? const AppIcon(Icons.sync),
                onPressed: isUpdating || !canSync ? null : _handleSyncAll,
                tooltip: appLocalizations.syncAll,
              ),
            ],
      body: hasProviders
          ? SlidePages(
              index: showProviders ? 0 : 1,
              onChanged: (index) => setState(() => _showProviders = index == 0),
              children: [const ProvidersBody(), resources],
            )
          : resources,
    );
  }
}

class GeoDataListItem extends ConsumerStatefulWidget {
  final GeoItem geoItem;

  const GeoDataListItem({super.key, required this.geoItem});

  @override
  ConsumerState<GeoDataListItem> createState() => _GeoDataListItemState();
}

class _GeoDataListItemState extends ConsumerState<GeoDataListItem> {
  GeoItem get geoItem => widget.geoItem;
  late Future<FileInfo?> _fileInfoFuture;

  @override
  void initState() {
    super.initState();
    _fileInfoFuture = _getGeoFileLastModified(geoItem.fileName);
  }

  @override
  void didUpdateWidget(covariant GeoDataListItem oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.geoItem.fileName != widget.geoItem.fileName) {
      _fileInfoFuture = _getGeoFileLastModified(geoItem.fileName);
    }
  }

  Future<void> _updateUrl(String url) async {
    if (!_canApplyGeoConfig(ref)) return;
    final defaultValue = switch (geoItem.key) {
      'mmdb' => defaultGeoXUrl.mmdb,
      'asn' => defaultGeoXUrl.asn,
      'geosite' => defaultGeoXUrl.geosite,
      _ => null,
    };
    final newUrl = await globalState.showCommonDialog<String>(
      child: UpdateGeoUrlFormDialog(
        title: geoItem.label,
        url: url,
        defaultValue: defaultValue,
      ),
    );
    if (newUrl != null && newUrl != url && mounted && _canApplyGeoConfig(ref)) {
      try {
        if (!newUrl.isHttpUrl) {
          throw 'Invalid url';
        }
        ref.read(patchClashConfigProvider.notifier).updateState((state) {
          final geoXUrl = switch (geoItem.key) {
            'mmdb' => state.geoXUrl.copyWith(mmdb: newUrl),
            'asn' => state.geoXUrl.copyWith(asn: newUrl),
            'geosite' => state.geoXUrl.copyWith(geosite: newUrl),
            _ => state.geoXUrl,
          };
          return state.copyWith(geoXUrl: geoXUrl);
        });
        await globalState.appController.setupClashConfig();
      } catch (e) {
        unawaited(
          globalState.showMessage(
            title: geoItem.label,
            message: TextSpan(text: e.toString()),
            cancelable: false,
          ),
        );
      }
    }
  }

  Future<FileInfo?> _getGeoFileLastModified(String fileName) async {
    if (ref.read(androidRootSelectedProvider) && geoItem.key != 'mrs') {
      return null;
    }
    final homePath = await appPath.homeDirPath;
    final file = File(join(homePath, fileName));
    try {
      final lastModified = await file.lastModified();
      final size = await file.length();
      return FileInfo(size: size, lastModified: lastModified);
    } on FileSystemException {
      return null;
    }
  }

  Future<void> _handleUpdateGeoDataItem() async {
    if (!clashCore.supportsAction(ActionMethod.updateGeoData) ||
        ref.read(geoUpdatingKeysProvider).contains(geoItem.key)) {
      return;
    }

    await globalState.appController.safeRun<void>(
      () async {
        ref.read(geoUpdatingKeysProvider.notifier).add(geoItem.key);
        try {
          final message = await clashCore.updateGeoData(
            UpdateGeoDataParams(
              geoName: geoItem.fileName,
              geoType: geoItem.label,
            ),
          );
          if (message.isNotEmpty) throw message;
        } finally {
          if (mounted) {
            ref.read(geoUpdatingKeysProvider.notifier).remove(geoItem.key);
          }
        }
      },
      silence: false,
      needLoading: false,
    );
  }

  @override
  Widget build(BuildContext context) {
    final root = ref.watch(androidRootSelectedProvider);
    ref.watch(rootCapabilitiesProvider);
    final canSync = clashCore.supportsAction(ActionMethod.updateGeoData);
    final canEditSources = _canApplyGeoConfig(ref);
    ref.listen(androidRootSelectedProvider, (_, _) {
      setState(() {
        _fileInfoFuture = _getGeoFileLastModified(geoItem.fileName);
      });
    });
    ref.listen(geoUpdatingKeysProvider.select((s) => s.contains(geoItem.key)), (
      prev,
      next,
    ) {
      if (prev == true && next == false && mounted) {
        setState(() {
          _fileInfoFuture = _getGeoFileLastModified(geoItem.fileName);
        });
      }
    });

    final url = ref.watch(
      patchClashConfigProvider.select(
        (state) => switch (geoItem.key) {
          'mmdb' => state.geoXUrl.mmdb,
          'asn' => state.geoXUrl.asn,
          'geosite' => state.geoXUrl.geosite,
          _ => null,
        },
      ),
    );
    final isSyncing = ref.watch(
      geoUpdatingKeysProvider.select((s) => s.contains(geoItem.key)),
    );
    final isBundleMRS = geoItem.key == 'mrs';

    return ListItem(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
      title: Text(geoItem.label),
      subtitle: (url == null && !isBundleMRS)
          ? const SizedBox()
          : Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const SizedBox(height: 6),
                if (root && !isBundleMRS)
                  Text(
                    '由 Root 服务管理，暂无法获取文件大小和更新时间',
                    style: context.textTheme.bodyMedium,
                  )
                else
                  FutureBuilder<FileInfo?>(
                    future: _fileInfoFuture,
                    builder: (_, snapshot) {
                      final height = globalState.measure.bodyMediumHeight;
                      return SizedBox(
                        height: height,
                        child: snapshot.data == null
                            ? SizedBox(width: height, height: height)
                            : Text(
                                isBundleMRS
                                    ? '${TrafficValue(value: snapshot.data!.size).show}  ·  Bundled'
                                    : snapshot.data!.desc,
                                style: context.textTheme.bodyMedium,
                              ),
                      );
                    },
                  ),
                const SizedBox(height: 4),
                Text(
                  isBundleMRS
                      ? 'https://github.com/appshubcc/bett-rules/releases/download/latest/BundleMRS.7z'
                      : url!,
                  style: context.textTheme.bodyMedium?.toLight,
                ),
                if (!isBundleMRS) ...[
                  const SizedBox(height: 12),
                  Wrap(
                    runSpacing: 6,
                    spacing: 12,
                    runAlignment: WrapAlignment.center,
                    children: [
                      CommonChip(
                        avatar: const AppIcon(Icons.edit),
                        label: appLocalizations.edit,
                        onPressed: isSyncing || url == null || !canEditSources
                            ? null
                            : () => _updateUrl(url),
                      ),
                      Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          isSyncing
                              ? const SizedBox(
                                  height: 30,
                                  width: 30,
                                  child: Padding(
                                    padding: EdgeInsets.all(2),
                                    child: SyncedLoading(
                                      size: 26,
                                      child: CircularProgressIndicator(),
                                    ),
                                  ),
                                )
                              : CommonChip(
                                  avatar: const AppIcon(Icons.sync),
                                  label: appLocalizations.sync,
                                  onPressed: canSync
                                      ? _handleUpdateGeoDataItem
                                      : null,
                                ),
                        ],
                      ),
                    ],
                  ),
                ],
              ],
            ),
    );
  }
}

class UpdateGeoUrlFormDialog extends StatefulWidget {
  final String title;
  final String url;
  final String? defaultValue;

  const UpdateGeoUrlFormDialog({
    super.key,
    required this.title,
    required this.url,
    this.defaultValue,
  });

  @override
  State<UpdateGeoUrlFormDialog> createState() => _UpdateGeoUrlFormDialogState();
}

class _UpdateGeoUrlFormDialogState extends State<UpdateGeoUrlFormDialog> {
  late TextEditingController urlController;

  @override
  void initState() {
    super.initState();
    urlController = TextEditingController(text: widget.url);
  }

  @override
  void dispose() {
    urlController.dispose();
    super.dispose();
  }

  Future<void> _handleReset() async {
    if (widget.defaultValue == null) {
      return;
    }
    Navigator.of(context).pop<String>(widget.defaultValue);
  }

  Future<void> _handleUpdate() async {
    final url = urlController.value.text;
    if (url.isEmpty) return;
    Navigator.of(context).pop<String>(url);
  }

  @override
  Widget build(BuildContext context) {
    return CommonDialog(
      title: widget.title,
      actions: [
        if (widget.defaultValue != null &&
            urlController.value.text != widget.defaultValue) ...[
          TextButton(
            onPressed: _handleReset,
            child: Text(appLocalizations.reset),
          ),
          const SizedBox(width: 4),
        ],
        TextButton(
          onPressed: _handleUpdate,
          child: Text(appLocalizations.submit),
        ),
      ],
      child: Wrap(
        runSpacing: 16,
        children: [
          TvTextField(
            builder: (tv) => TextField(
              focusNode: tv.focusNode,
              readOnly: tv.readOnly,
              showCursor: tv.showCursor,
              maxLines: 5,
              minLines: 1,
              controller: urlController,
              decoration: const InputDecoration(border: OutlineInputBorder()),
            ),
          ),
        ],
      ),
    );
  }
}
