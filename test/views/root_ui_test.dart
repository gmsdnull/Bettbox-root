import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/common/common.dart';
import 'package:bett_box/common/theme.dart';
import 'package:bett_box/l10n/l10n.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/providers/providers.dart';
import 'package:bett_box/state.dart';
import 'package:bett_box/views/application_setting.dart';
import 'package:bett_box/views/dashboard/widgets/outbound_mode.dart';
import 'package:bett_box/views/other_setting.dart';
import 'package:bett_box/views/resources.dart';
import 'package:bett_box/views/android_backend.dart';
import 'package:bett_box/widgets/widgets.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

RootStatus _status(String networkMode, {bool ready = true}) =>
    RootStatus.fromData({
      'controlAlive': true,
      'coreReady': true,
      'networkReady': ready,
      'desiredRunning': true,
      'instanceId': 'ui-test',
      'revision': 1,
      'runningSince': 12345,
      'profileId': 'ui-test',
      'profileName': 'UI test',
      'mode': 'rule',
      'networkMode': networkMode,
      'selected': <String, String>{},
    });

Future<void> _pump(
  WidgetTester tester,
  Widget child, {
  RootStatus? status,
  Set<String> capabilities = const {},
  bool settle = true,
}) async {
  tester.view.physicalSize = const Size(900, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  globalState.appState = AppState(
    brightness: Brightness.light,
    version: 0,
    viewSize: const Size(900, 900),
    requests: FixedList(maxLength),
    logs: FixedList(maxLogLength),
    traffics: FixedList(30),
    totalTraffic: Traffic(),
    systemUiOverlayStyle: const SystemUiOverlayStyle(),
  );
  globalState.config = Config(themeProps: defaultThemeProps);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        initProvider.overrideWithValue(true),
        androidRootSelectedProvider.overrideWithValue(true),
        rootStatusProvider.overrideWithValue(status),
        rootCapabilitiesProvider.overrideWithValue(capabilities),
      ],
      child: MaterialApp(
        navigatorKey: globalState.navigatorKey,
        localizationsDelegates: const [AppLocalizations.delegate],
        home: Builder(
          builder: (context) {
            globalState.theme = CommonTheme.of(context, 1);
            globalState.measure = Measure.of(context, 1);
            return Scaffold(body: child);
          },
        ),
      ),
    ),
  );
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    await tester.pump();
  }
}

void main() {
  const runtimeChannel = MethodChannel('bettbox/android_backend');
  testWidgets('Root 管理只展示 App Root 入口且不提供模块操作', (tester) async {
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(
      runtimeChannel,
      (call) async => {
        'payloadAvailable': true,
        'bundledVersion': '1.19.10-app-root',
        'installed': true,
        'installedVersion': '1.19.10-app-root',
        'manager': 'App Root',
        'serviceStarted': true,
      },
    );
    addTearDown(() => messenger.setMockMethodCallHandler(runtimeChannel, null));
    await _pump(
      tester,
      const SingleChildScrollView(child: AndroidBackendPanel()),
    );
    expect(find.textContaining('不安装任何模块'), findsOneWidget);
    expect(find.text('运行来源：App 管理（su）'), findsOneWidget);
    expect(find.text('App Root 服务已部署并运行，无需重启设备。'), findsOneWidget);
    expect(find.text('安装模块兼容服务'), findsNothing);
    expect(find.textContaining('模块兼容服务'), findsNothing);
    expect(find.textContaining('请重启设备'), findsNothing);

    await tester.tap(find.text('修复 App Root 服务'));
    await tester.pumpAndSettle();
    expect(find.text('部署 App Root 服务？'), findsOneWidget);
    final message = tester
        .widget<SelectableText>(find.byType(SelectableText))
        .textSpan!
        .toPlainText();
    expect(message, contains('不安装任何模块'));
    expect(message, contains('无需重启设备'));
    await tester.tap(find.text(appLocalizations.cancel));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
  for (final entry in {
    'tproxy': 'tproxy',
    'tun': 'tun',
    'explicit': 'explicit',
  }.entries) {
    testWidgets('Root 状态展示后台网络模式 ${entry.key}', (tester) async {
      await _pump(tester, const OutboundModeV2(), status: _status(entry.key));
      final label = switch (entry.key) {
        'tproxy' => appLocalizations.rootStatusTproxy,
        'tun' => appLocalizations.rootStatusTun,
        _ => appLocalizations.rootStatusExplicit,
      };
      expect(find.text(label), findsOneWidget);
      expect(find.text('VPN'), findsNothing);
      expect(find.text(appLocalizations.systemProxy), findsNothing);
      final chipTap = find.ancestor(
        of: find.text(label),
        matching: find.byType(InkWell),
      );
      expect(tester.widget<InkWell>(chipTap.first).onTap, isNull);
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('Root 未连接时不沿用 VPN 状态', (tester) async {
    await _pump(tester, const OutboundModeV2());
    expect(find.text(appLocalizations.rootStatusDisconnected), findsOneWidget);
    expect(find.text('VPN'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Root 智能停止、Doze 和通知设置可用且保存状态', (tester) async {
    await _pump(
      tester,
      const Column(
        children: [
          SmartAutoStopSection(),
          DozeSuspendItem(),
          HighPriorityNotificationItem(),
          NetworkSpeedNotificationItem(),
        ],
      ),
    );
    final switches = tester.widgetList<Switch>(find.byType(Switch)).toList();
    expect(switches, hasLength(4));
    expect(switches.every((item) => item.onChanged != null), isTrue);
    expect(find.textContaining('Android VPN'), findsNothing);
    switches[0].onChanged!(true);
    switches[1].onChanged!(true);
    switches[3].onChanged!(true);
    await tester.pumpAndSettle();
    expect(globalState.config.vpnProps.smartAutoStop, isTrue);
    expect(globalState.config.vpnProps.dozeSuspend, isTrue);
    expect(globalState.config.vpnProps.networkSpeedNotification, isTrue);
    expect(find.text(appLocalizations.networkMatch), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Root mode is enabled from Settings with one switch', (
    tester,
  ) async {
    await _pump(tester, const AndroidBackendPanel(), settle: false);
    expect(find.text('启用 Root 模式'), findsOneWidget);
    expect(find.byType(SwitchListTile), findsOneWidget);
    expect(find.text('启动 Root'), findsNothing);
    expect(find.text('停止 Root'), findsNothing);
    expect(find.text('应用配置'), findsNothing);
    expect(tester.takeException(), isNull);
  });
  testWidgets('Root 的共享配置设置保持可用', (tester) async {
    await _pump(
      tester,
      const Column(
        children: [
          QuickResponseItem(),
          StoreFixItem(),
          LoopbackProtectionItem(),
          DisableQuicSection(),
        ],
      ),
    );
    final switches = tester.widgetList<Switch>(find.byType(Switch)).toList();
    // QUIC blocking now has independent all-ports and UDP/443 switches.
    expect(switches, hasLength(5));
    expect(switches.every((item) => item.onChanged != null), isTrue);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Root 自动启动显示开机脚本与运行意图并保留统计开关', (tester) async {
    await _pump(
      tester,
      const Column(children: [AutoLaunchItem(), AutoRunItem(), UsageItem()]),
    );
    expect(find.textContaining('注册 Root 开机脚本'), findsOneWidget);
    expect(find.textContaining('手动停止后不会自动连接'), findsOneWidget);
    expect(find.textContaining('由模块'), findsNothing);
    expect(find.byType(Switch), findsOneWidget);
    final toggle = tester.widget<Switch>(find.byType(Switch));
    expect(toggle.onChanged, isNotNull);
    toggle.onChanged!(!toggle.value);
    await tester.pump();
    expect(globalState.config.appSetting.onlyStatisticsProxy, !toggle.value);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Root Geo 显示已知信息并按配置能力保护来源编辑', (tester) async {
    await _pump(
      tester,
      const GeoDataListItem(geoItem: ResourcesViewGeoFixture.geo),
    );
    expect(find.text('GeoSite'), findsOneWidget);
    expect(find.text('由 Root 服务管理，暂无法获取文件大小和更新时间'), findsOneWidget);
    final edit = tester.widget<CommonChip>(
      find.ancestor(
        of: find.text(appLocalizations.edit),
        matching: find.byType(CommonChip),
      ),
    );
    expect(edit.onPressed, isNull);
    expect(tester.takeException(), isNull);
  });
}

class ResourcesViewGeoFixture {
  static const geo = GeoItem(
    label: 'GeoSite',
    key: 'geosite',
    fileName: geoSiteFileName,
  );
}
