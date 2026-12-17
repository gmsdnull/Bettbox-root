import 'package:bett_box/common/common.dart';
import 'package:bett_box/controller.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/l10n/l10n.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/providers/providers.dart';
import 'package:bett_box/state.dart';
import 'package:bett_box/views/toolbox.dart';
import 'package:bett_box/widgets/widgets.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

Future<void> _pump(
  WidgetTester tester,
  List<String> tiles, {
  bool root = false,
}) async {
  tester.view.physicalSize = const Size(400, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  globalState.appState = AppState(
    brightness: Brightness.light,
    version: 0,
    viewSize: const Size(400, 900),
    requests: FixedList(maxLength),
    logs: FixedList(maxLogLength),
    traffics: FixedList(30),
    totalTraffic: Traffic(),
    systemUiOverlayStyle: const SystemUiOverlayStyle(),
  );
  globalState.config = Config(
    themeProps: defaultThemeProps,
    appSetting: AppSettingProps(toolboxTiles: tiles),
    proxiesStyle: const ProxiesStyle(layout: ProxiesLayout.standard),
  );
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        viewWidthProvider.overrideWithValue(400),
        androidRootSelectedProvider.overrideWithValue(root),
      ],
      child: MaterialApp(
        localizationsDelegates: const [AppLocalizations.delegate],
        home: Consumer(
          builder: (context, ref, _) {
            globalState.appController = AppController(context, ref);
            globalState.measure = Measure.of(context, 1);
            return const ToolboxView();
          },
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

Finder _resizeTarget(Finder tileTitle) => find.ancestor(
  of: tileTitle,
  matching: find.byWidgetPredicate(
    (widget) =>
        widget is GestureDetector &&
        widget.onTap != null &&
        widget.behavior == HitTestBehavior.opaque &&
        widget.child is AbsorbPointer,
  ),
);

void main() {
  testWidgets('默认布局：测速横跨两列，路由追踪占两行，其余为小卡', (tester) async {
    await _pump(tester, const []);
    Rect card(String title) => tester.getRect(
      find.ancestor(of: find.text(title), matching: find.byType(CommonCard)),
    );
    final speed = card(appLocalizations.speedTest);
    final route = card(appLocalizations.routeTrace);
    final ip = card(appLocalizations.ipLookup);
    final mrs = card(appLocalizations.mrsLookup);
    final dns = card(appLocalizations.dnsQuery);
    final nat = card(appLocalizations.natTest);
    expect(speed.width, greaterThan(ip.width * 1.9));
    expect(route.height, greaterThan(ip.height * 1.9));
    expect(route.top, greaterThan(speed.bottom));
    expect(ip.top, route.top);
    expect(ip.left, greaterThan(route.right));
    expect(mrs.left, ip.left);
    expect(mrs.bottom, route.bottom);
    expect(dns.left, route.left);
    expect(dns.top, greaterThan(route.bottom));
    expect(nat.top, dns.top);
    expect(find.byIcon(Icons.speed_rounded), findsNWidgets(2));
    expect(find.byIcon(Icons.route_rounded), findsNWidgets(2));
    expect(find.byIcon(Icons.dns_rounded), findsOneWidget);
  });

  testWidgets('按保存的布局排列并恢复尺寸', (tester) async {
    await _pump(tester, ['natTest:wide', 'speedTest:tall', 'unknown:wide']);
    final nat = tester.getSize(
      find.ancestor(
        of: find.text(appLocalizations.natTest),
        matching: find.byType(CommonCard),
      ),
    );
    final speed = tester.getSize(
      find.ancestor(
        of: find.text(appLocalizations.speedTest),
        matching: find.byType(CommonCard),
      ),
    );
    final age = tester.getSize(
      find.ancestor(
        of: find.text(appLocalizations.ageTool),
        matching: find.byType(CommonCard),
      ),
    );
    expect(nat.width, greaterThan(age.width * 1.9));
    expect(speed.height, greaterThan(age.height * 1.9));
    expect(
      tester.getTopLeft(find.text(appLocalizations.natTest)).dy,
      lessThan(tester.getTopLeft(find.text(appLocalizations.speedTest)).dy),
    );
  });

  testWidgets('编辑模式下点按卡片依次切换尺寸并保存', (tester) async {
    await _pump(tester, const []);
    final tip = system.isDesktop
        ? appLocalizations.toolboxEditTipDesktop
        : appLocalizations.toolboxEditTip;
    await tester.tap(find.byIcon(Icons.dashboard_customize_outlined));
    await tester.pump(const Duration(milliseconds: 500));
    expect(tester.takeException(), isNull);
    expect(find.text(tip), findsOneWidget);

    final dnsResizeTarget = _resizeTarget(find.text(appLocalizations.dnsQuery));
    expect(dnsResizeTarget, findsOneWidget);
    await tester.ensureVisible(dnsResizeTarget);
    await tester.tap(dnsResizeTarget);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    await tester.pump(const Duration(milliseconds: 100));
    expect(
      globalState.config.appSetting.toolboxTiles,
      contains('dnsQuery:wide'),
    );
    await tester.ensureVisible(dnsResizeTarget);
    await tester.tap(dnsResizeTarget);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    await tester.pump(const Duration(milliseconds: 100));
    expect(
      globalState.config.appSetting.toolboxTiles,
      contains('dnsQuery:tall'),
    );

    await tester.tap(find.byIcon(Icons.check_rounded));
    await tester.pump(const Duration(milliseconds: 500));
    expect(tester.takeException(), isNull);
    expect(find.text(tip), findsNothing);
  });

  testWidgets('Root 模式仍可编辑、排序、调整尺寸、保存和重置工具布局', (tester) async {
    await _pump(tester, ['dnsQuery:small', 'ipLookup:small'], root: true);
    expect(orderedToolboxEntries(const []).length, 12);
    await tester.tap(find.byIcon(Icons.dashboard_customize_outlined));
    // Edit mode keeps the card shake animation running.
    await tester.pump(const Duration(milliseconds: 500));
    expect(tester.takeException(), isNull);
    expect(find.byIcon(Icons.check_rounded), findsOneWidget);

    final dns = find.text(appLocalizations.dnsQuery);
    final ip = find.text(appLocalizations.ipLookup);
    final gesture = await tester.startGesture(tester.getCenter(dns));
    if (!system.isDesktop) {
      await tester.pump(const Duration(milliseconds: 250));
    }
    await gesture.moveTo(tester.getCenter(ip));
    await tester.pump(const Duration(milliseconds: 100));
    await gesture.up();
    await tester.pump(const Duration(milliseconds: 500));
    expect(globalState.config.appSetting.toolboxTiles.first, 'ipLookup:small');

    final dnsResizeTarget = _resizeTarget(dns);
    expect(dnsResizeTarget, findsOneWidget);
    await tester.tap(dnsResizeTarget);
    await tester.pump(const Duration(milliseconds: 500));
    expect(
      globalState.config.appSetting.toolboxTiles,
      contains('dnsQuery:wide'),
    );
    await tester.tap(find.byIcon(Icons.check_rounded));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.byIcon(Icons.dashboard_customize_outlined), findsOneWidget);

    await tester.tap(find.byIcon(Icons.dashboard_customize_outlined));
    await tester.pump(const Duration(milliseconds: 500));
    expect(tester.takeException(), isNull);
    await tester.tap(find.byIcon(Icons.restart_alt_rounded));
    await tester.pump(const Duration(milliseconds: 500));
    expect(globalState.config.appSetting.toolboxTiles, isEmpty);
    await tester.tap(find.byIcon(Icons.check_rounded));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
}
