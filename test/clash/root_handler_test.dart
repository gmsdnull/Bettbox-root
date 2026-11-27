import 'dart:async';
import 'dart:convert';

import 'package:bett_box/clash/message.dart';
import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/clash/root_client.dart';
import 'package:bett_box/clash/root_handler.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/models/models.dart';
import 'package:flutter_test/flutter_test.dart';

class _Platform implements AndroidBackendPlatform {
  final calls = <String>[];
  @override
  Future<AndroidBackendMode> readMode() async => AndroidBackendMode.root;
  @override
  Future<void> writeMode(AndroidBackendMode value) async =>
      calls.add('writeMode');
  @override
  Future<void> quiesceVpn() async => calls.add('quiesceVpn');
  @override
  Future<void> pair() async => calls.add('pair');
  @override
  Future<String?> readToken() async => '0' * 64;
}

class _Transport implements RootTransport {
  final events = StreamController<RootEvent>.broadcast();
  final calls = <({String method, Object? data, Duration? timeout})>[];
  final capabilities = {
    'subscribeLogs',
    'getRequests',
    'clearRequests',
    'startTrackRequests',
    'stopTrackRequests',
    'forceGc',
    'setPresentationState',
    'getCountryCode',
    'getInterfaces',
    'updateGeoData',
    'updateExternalProvider',
    'sideLoadExternalProvider',
    'parseExternalProviderContent',
    'startSpeedTest',
    'cancelSpeedTest',
    'probeSpeedTest',
    'getSpeedTestServers',
    'startStunTest',
    'cancelStunTest',
    'startIperfServer',
    'stopIperfServer',
    'startIperfClient',
    'cancelIperfClient',
    'startLocalPing',
    'cancelLocalPing',
    'routeTrace',
    'dnsQuery',
    'testNode',
    'getTrafficStats',
    'clearTrafficStats',
    'startToolProxy',
    'stopToolProxy',
  };

  @override
  Future<Object?> request(
    String method, {
    Object? data,
    Duration? timeout,
  }) async {
    calls.add((method: method, data: data, timeout: timeout));
    if (method == 'hello') {
      return {
        'protocolVersion': rootProtocolVersion,
        'capabilities': capabilities.toList(),
        'coreVersion': 'test',
        'sourceCommit': 'test',
        'abi': 'x86_64',
      };
    }
    if (method == 'status') {
      return {
        'controlAlive': true,
        'coreReady': false,
        'networkReady': false,
        'desiredRunning': false,
        'instanceId': 'test-instance',
        'revision': 1,
        'runningSince': 0,
        'lastError': '',
        'errorCode': '',
        'profileId': 'active-profile',
        'profileName': 'active-root-profile',
        'mode': 'rule',
        'networkMode': 'tproxy',
        'selected': <String, String>{},
      };
    }
    if (method == 'getRequests') return '[]';
    if ({
      'forceGc',
      'setPresentationState',
      'clearRequests',
      'startTrackRequests',
      'stopTrackRequests',
    }.contains(method)) {
      return true;
    }
    return '{}';
  }

  @override
  Stream<RootEvent> subscribeLogs() => events.stream;
  @override
  void cancelActive() {}
  Future<void> dispose() => events.close();
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  late _Platform platform;
  late _Transport transport;
  late AndroidBackendController backend;
  late RootClashHandler handler;

  setUp(() async {
    platform = _Platform();
    transport = _Transport();
    backend = AndroidBackendController(
      platform: platform,
      transport: transport,
      pollInterval: const Duration(hours: 1),
    );
    await backend.load();
    backend.setForeground(true);
    await backend.refresh();
    handler = RootClashHandler(backend);
    transport.calls.clear();
  });

  tearDown(() async {
    backend.dispose();
    await transport.dispose();
  });

  test(
    'Root advertises original tools and offline MRS without VPN fallback',
    () {
      for (final method in [
        ActionMethod.startSpeedTest,
        ActionMethod.cancelSpeedTest,
        ActionMethod.routeTrace,
        ActionMethod.getCountryCode,
        ActionMethod.dnsQuery,
        ActionMethod.mrsLookup,
        ActionMethod.mrsDump,
        ActionMethod.startStunTest,
        ActionMethod.startLocalPing,
        ActionMethod.startIperfClient,
        ActionMethod.ageCrypt,
        ActionMethod.startToolProxy,
        ActionMethod.getTrafficStats,
        ActionMethod.getRequests,
        ActionMethod.updateGeoData,
        ActionMethod.updateExternalProvider,
        ActionMethod.sideLoadExternalProvider,
      ]) {
        expect(
          RootClashHandler.supportsAction(method, backend: backend),
          isTrue,
          reason: method.name,
        );
      }
      expect(platform.calls, isEmpty);
    },
  );

  test(
    'stopped Root retains request history and initialized core access',
    () async {
      expect(await handler.isInit, isTrue);
      expect(
        await handler.invoke<String>(method: ActionMethod.getRequests),
        '[]',
      );
      expect(transport.calls.single.method, 'getRequests');
      expect(platform.calls, isEmpty);
    },
  );

  test(
    'network tools use daemon RPC with a bounded long-task timeout',
    () async {
      await handler.invoke<String>(
        method: ActionMethod.routeTrace,
        data: jsonEncode({'target': 'example.test'}),
      );
      expect(transport.calls.single.method, 'routeTrace');
      expect(transport.calls.single.timeout, const Duration(seconds: 45));
      expect(platform.calls, isEmpty);
    },
  );

  test(
    'GC targets the Root daemon rather than reporting a no-op success',
    () async {
      expect(
        await handler.forceGc(forceFreeOSMemory: true, purge: false),
        isTrue,
      );
      expect(transport.calls.single.method, 'forceGc');
      expect(transport.calls.single.data, 'free');
    },
  );

  test(
    'statistics preferences cannot send Android VPN or capture options',
    () async {
      expect(
        await handler.setState(
          const CoreState(
            vpnProps: VpnProps(accessControl: AccessControl(enable: true)),
            onlyStatisticsProxy: true,
            currentProfileName: 'different-local-profile',
            bypassDomain: ['example.test'],
            trafficStats: TrafficStatsOptions(
              enable: true,
              detail: true,
              retentionDays: 7,
              tzOffset: 480,
            ),
          ),
        ),
        isTrue,
      );
      final call = transport.calls.single;
      expect(call.method, 'setPresentationState');
      final data = call.data as Map;
      expect(data.keys.toSet(), {
        'only-statistics-proxy',
        'current-profile-name',
        'traffic-stats',
      });
      expect(data['current-profile-name'], 'active-root-profile');
      expect(platform.calls, isEmpty);
    },
  );

  test(
    'Root tool progress is forwarded to the existing message stream',
    () async {
      final received = clashMessage.controller.stream.firstWhere(
        (message) => message['type'] == 'speedTest',
      );
      transport.events.add(RootEvent('speedTest', {'phase': 'done'}));
      final message = await received.timeout(const Duration(seconds: 2));
      expect(message['data'], {'phase': 'done'});
    },
  );

  test('restoring tools never exposes Android VPN lifecycle calls', () async {
    for (final method in [
      ActionMethod.initClash,
      ActionMethod.startTun,
      ActionMethod.setupConfig,
      ActionMethod.crash,
    ]) {
      await expectLater(
        handler.invoke<bool>(method: method),
        throwsA(
          isA<RootControlException>().having(
            (error) => error.code,
            'code',
            'unsupported',
          ),
        ),
      );
    }
    expect(transport.calls, isEmpty);
    expect(platform.calls, isEmpty);
  });
}
