import 'dart:async';

import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/clash/root_client.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

class _Platform implements AndroidBackendPlatform, AndroidBackendSwitchGuard {
  _Platform(this.mode, this.operations);

  AndroidBackendMode mode;
  final List<String> operations;
  bool failVpnStop = false;
  bool rejectSwitch = false;
  bool switchHeld = false;
  int switchReleases = 0;

  @override
  Future<void> beginBackendSwitch() async {
    if (rejectSwitch) {
      throw const RootControlException('root_shortcut_busy', 'unconfirmed');
    }
    expect(switchHeld, isFalse);
    switchHeld = true;
  }

  @override
  Future<void> endBackendSwitch() async {
    expect(switchHeld, isTrue);
    switchHeld = false;
    switchReleases++;
  }

  @override
  Future<AndroidBackendMode> readMode() async => mode;

  @override
  Future<void> writeMode(AndroidBackendMode value) async {
    expect(switchHeld, isTrue);
    operations.add('store-${value.name}');
    mode = value;
  }

  @override
  Future<void> quiesceVpn() async {
    operations.add('quiesce-vpn');
    if (failVpnStop) throw StateError('not stopped');
  }

  @override
  Future<void> pair() async => operations.add('pair-native');

  @override
  Future<String?> readToken() async => null;
}

class _Daemon implements RootTransport {
  _Daemon(this.operations);
  final List<String> operations;
  bool running = true;
  bool smartStopped = false;
  bool dozeSuspended = false;
  bool failStop = false;
  bool inaccessible = false;
  bool startRemainsPaused = false;
  final capabilities = ['hello', 'status', 'start', 'stop', 'subscribeLogs'];

  Map<String, Object?> get status => {
    'controlAlive': true,
    'coreReady': running,
    'networkReady': running,
    'desiredRunning': running || smartStopped,
    'smartStopped': smartStopped,
    'dozeSuspended': dozeSuspended,
    'instanceId': 'server-one',
    'revision': 4,
    'runningSince': running ? 12345 : 0,
    'profileId': 'remote-id',
    'profileName': 'Remote profile',
    'mode': 'global',
    'networkMode': 'tproxy',
    'selected': {'Auto': 'Node A'},
  };

  @override
  Future<Object?> request(
    String method, {
    Object? data,
    Duration? timeout,
  }) async {
    operations.add(method);
    if (inaccessible) {
      throw const RootControlException('disconnected', 'not reachable');
    }
    switch (method) {
      case 'hello':
        return {'protocolVersion': 1, 'capabilities': capabilities};
      case 'status':
        return status;
      case 'stop':
        if (!failStop) {
          running = false;
          smartStopped = false;
          dozeSuspended = false;
        }
        return status;
      case 'start':
        running = !startRemainsPaused;
        smartStopped = startRemainsPaused;
        return status;
      default:
        throw StateError('Unexpected RPC $method');
    }
  }

  @override
  Stream<RootEvent> subscribeLogs() {
    operations.add('subscribeLogs');
    // Closing in onCancel is enough because this fixture sends no events.
    // ignore: close_sinks
    late final StreamController<RootEvent> stream;
    stream = StreamController<RootEvent>(
      onCancel: () {
        operations.add('cancel-logs');
        unawaited(stream.close());
      },
    );
    return stream.stream;
  }

  @override
  void cancelActive() => operations.add('cancel-sockets');
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  const runtimeData = <String, Object?>{
    'payloadAvailable': true,
    'bundledVersion': '1.19.10-app-root',
    'installed': true,
    'installedVersion': '1.19.10-app-root',
    'manager': 'App Root',
    'serviceStarted': true,
  };

  test('App Root runtime fields parse and reject invalid types', () {
    final info = RootRuntimeInfo.fromData(runtimeData);
    expect(info.payloadAvailable, isTrue);
    expect(info.installed, isTrue);
    expect(info.manager, 'App Root');
    expect(info.serviceStarted, isTrue);
    expect(
      () => RootRuntimeInfo.fromData({...runtimeData, 'manager': true}),
      throwsA(isA<RootControlException>()),
    );
    expect(
      () => RootRuntimeInfo.fromData({'installed': true}),
      throwsA(isA<RootControlException>()),
    );
  });

  test('Root runtime is not running until network capture is ready', () {
    final status = RootStatus.fromData({
      'controlAlive': true,
      'coreReady': true,
      'networkReady': false,
      'desiredRunning': true,
      'runningSince': 12345,
      'instanceId': 'server-one',
      'revision': 1,
      'profileId': 'profile',
      'profileName': 'Profile',
      'mode': 'rule',
      'networkMode': 'tproxy',
      'selected': <String, String>{},
    });
    expect(status.isRunning, isFalse);
    expect(status.needsStop, isTrue);
  });

  test(
    'App Root install uses one runtime channel without module fallback',
    () async {
      const channel = MethodChannel('bettbox/android_backend');
      final calls = <String>[];
      final manager = RootRuntimeManager();
      addTearDown(manager.dispose);
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(channel, (call) async {
            calls.add(call.method);
            return runtimeData;
          });
      addTearDown(() {
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(channel, null);
      });

      final installed = await manager.install();
      expect(installed.manager, 'App Root');
      expect(installed.serviceStarted, isTrue);
      expect(manager.info, same(installed));
      expect(calls, ['installRootRuntime']);
    },
  );

  test('App Root manager status parses without reboot state', () {
    final info = RootRuntimeInfo.fromData(runtimeData);
    expect(info.installedVersion, '1.19.10-app-root');
    expect(info.serviceStarted, isTrue);
  });

  late List<String> calls;
  late _Platform platform;
  late _Daemon daemon;
  late AndroidBackendController backend;

  Future<void> create(AndroidBackendMode mode) async {
    calls = [];
    platform = _Platform(mode, calls);
    daemon = _Daemon(calls);
    backend = AndroidBackendController(
      platform: platform,
      transport: daemon,
      pollInterval: const Duration(hours: 1),
    );
    addTearDown(backend.dispose);
    await backend.load();
    expect(calls, isEmpty);
    backend.setForeground(true);
    if (backend.isRoot) await backend.refresh();
  }

  Future<void> choose(AndroidBackendMode mode, {bool failPrepare = false}) =>
      backend.select(
        mode,
        shutdownVpn: () async => calls.add('shutdown-vpn-core'),
        prepareVpn: (restore) async {
          calls.add('prepare-vpn-$restore');
          if (failPrepare) throw StateError('cannot initialize VPN');
        },
        vpnWasRunning: true,
      );

  test(
    'cold Root attachment and foreground reattachment are read-only',
    () async {
      await create(AndroidBackendMode.root);
      expect(calls, ['status', 'hello', 'subscribeLogs']);
      expect(backend.status?.profileName, 'Remote profile');
      expect(backend.status?.revision, 4);
      expect(backend.status?.mode, 'global');
      expect(backend.status?.isRunning, isTrue);
      backend.setForeground(false);
      expect(calls, [
        'status',
        'hello',
        'subscribeLogs',
        'cancel-logs',
        'cancel-sockets',
      ]);
      expect(backend.status, isNull);
      expect(daemon.running, isTrue);
      calls.clear();
      backend.setForeground(true);
      await backend.refresh();
      expect(calls, ['status', 'hello', 'subscribeLogs']);
    },
  );

  test(
    'suspending Root transport preserves the recent-task presentation snapshot',
    () async {
      await create(AndroidBackendMode.root);
      final status = backend.status;
      final capabilities = backend.hello?.capabilities;
      expect(status, isNotNull);
      expect(capabilities, isNotNull);

      calls.clear();
      backend.suspend();
      expect(backend.status, same(status));
      expect(backend.hello?.capabilities, equals(capabilities));
      expect(calls, ['cancel-logs', 'cancel-sockets']);
      await expectLater(
        backend.command('stop'),
        throwsA(
          isA<RootControlException>().having((e) => e.code, 'code', 'detached'),
        ),
      );
      expect(calls, ['cancel-logs', 'cancel-sockets']);

      calls.clear();
      backend.setForeground(true);
      await backend.refresh();
      expect(backend.status?.profileName, 'Remote profile');
      expect(backend.hello?.capabilities, equals(capabilities));
      expect(calls, ['status', 'subscribeLogs']);
    },
  );

  test('Root 策略暂停状态变化会通知界面，切回 VPN 前仍必须停止', () async {
    await create(AndroidBackendMode.root);
    var updates = 0;
    backend.addListener(() => updates++);
    daemon.dozeSuspended = true;
    await backend.refresh();
    expect(backend.status?.dozeSuspended, isTrue);
    expect(updates, 1);
    daemon
      ..running = false
      ..dozeSuspended = false
      ..smartStopped = true;
    await backend.refresh();
    expect(backend.status?.smartStopped, isTrue);
    expect(backend.status?.isRunning, isFalse);
    expect(backend.status?.needsStop, isTrue);
    calls.clear();
    await choose(AndroidBackendMode.vpn);
    expect(calls, containsAllInOrder(['stop', 'status', 'store-vpn']));
    expect(daemon.smartStopped, isFalse);
  });

  test('旧版 Root 状态默认无策略暂停，非法字段不会静默接受', () async {
    await create(AndroidBackendMode.root);
    final old = Map<String, Object?>.of(daemon.status)
      ..remove('smartStopped')
      ..remove('dozeSuspended');
    final parsed = RootStatus.fromData(old);
    expect(parsed.smartStopped, isFalse);
    expect(parsed.dozeSuspended, isFalse);
    expect(parsed.sameAs(backend.status), isTrue);
    expect(
      () => RootStatus.fromData({...old, 'smartStopped': 'true'}),
      throwsA(isA<RootControlException>()),
    );
  });

  test(
    'VPN handoff blocks native launches, drains VPN, and only attaches to Root',
    () async {
      await create(AndroidBackendMode.vpn);
      final before = calls.length;
      await choose(AndroidBackendMode.root);
      await backend.refresh();
      expect(backend.mode, AndroidBackendMode.root);
      expect(calls.sublist(before, before + 5), [
        'status',
        'hello',
        'store-root',
        'quiesce-vpn',
        'shutdown-vpn-core',
      ]);
      expect(
        calls,
        isNot(contains(anyOf('pair-native', 'applyConfig', 'start', 'stop'))),
      );
      expect(backend.status?.isRunning, isTrue);
    },
  );

  test('cannot leave Root before confirming the daemon stopped', () async {
    await create(AndroidBackendMode.root);
    daemon.failStop = true;
    await expectLater(
      choose(AndroidBackendMode.vpn),
      throwsA(isA<RootControlException>()),
    );
    expect(platform.mode, AndroidBackendMode.root);
    expect(calls, contains('stop'));
    expect(calls, isNot(contains('store-vpn')));
    daemon.failStop = false;
    calls.clear();
    await choose(AndroidBackendMode.vpn);
    expect(platform.mode, AndroidBackendMode.vpn);
    expect(
      calls,
      containsAllInOrder(['stop', 'status', 'store-vpn', 'prepare-vpn-false']),
    );
  });

  test(
    'failed VPN shutdown rolls native selection back before restoring VPN',
    () async {
      await create(AndroidBackendMode.vpn);
      platform.failVpnStop = true;
      await expectLater(
        choose(AndroidBackendMode.root),
        throwsA(isA<RootControlException>()),
      );
      expect(backend.isRoot, isFalse);
      expect(
        calls,
        containsAllInOrder([
          'store-root',
          'quiesce-vpn',
          'store-vpn',
          'prepare-vpn-true',
        ]),
      );
    },
  );

  test(
    'failed VPN initialization restores the verified old Root runtime',
    () async {
      await create(AndroidBackendMode.root);
      calls.clear();
      await expectLater(
        choose(AndroidBackendMode.vpn, failPrepare: true),
        throwsA(isA<RootControlException>()),
      );
      expect(platform.mode, AndroidBackendMode.root);
      expect(backend.isRoot, isTrue);
      expect(daemon.running, isTrue);
      expect(
        calls,
        containsAllInOrder([
          'stop',
          'status',
          'store-vpn',
          'prepare-vpn-false',
          'store-root',
          'quiesce-vpn',
          'shutdown-vpn-core',
          'start',
        ]),
      );
    },
  );

  test(
    'failed VPN initialization preserves a smart-stopped Root run intent',
    () async {
      await create(AndroidBackendMode.root);
      daemon
        ..running = false
        ..smartStopped = true
        ..startRemainsPaused = true;
      await backend.refresh();
      expect(backend.status?.desiredRunning, isTrue);
      expect(backend.status?.isRunning, isFalse);
      calls.clear();

      await expectLater(
        choose(AndroidBackendMode.vpn, failPrepare: true),
        throwsA(
          isA<RootControlException>().having(
            (error) => error.code,
            'error code',
            'vpn_unavailable',
          ),
        ),
      );

      expect(platform.mode, AndroidBackendMode.root);
      expect(daemon.running, isFalse);
      expect(daemon.smartStopped, isTrue);
      expect(backend.status?.desiredRunning, isTrue);
      expect(backend.status?.isRunning, isFalse);
      expect(
        calls,
        containsAllInOrder([
          'stop',
          'status',
          'store-vpn',
          'prepare-vpn-false',
          'store-root',
          'quiesce-vpn',
          'shutdown-vpn-core',
          'start',
        ]),
      );
    },
  );

  test(
    'connection loss clears running state, blocks switch, and never auto-pairs',
    () async {
      await create(AndroidBackendMode.root);
      daemon.inaccessible = true;
      expect(await backend.refresh(), isNull);
      expect(backend.error?.code, 'disconnected');
      expect(backend.status, isNull);
      await expectLater(
        choose(AndroidBackendMode.vpn),
        throwsA(isA<RootControlException>()),
      );
      expect(calls, isNot(contains(anyOf('store-vpn', 'stop', 'pair-native'))));
    },
  );

  test(
    'an in-flight app mutation cannot continue after detach and resume',
    () async {
      await create(AndroidBackendMode.root);
      final entered = Completer<void>();
      final continueWork = Completer<void>();
      final mutation = backend.mutate(() async {
        entered.complete();
        await continueWork.future;
        await backend.command('stop');
      });
      final checked = expectLater(
        mutation,
        throwsA(
          isA<RootControlException>().having((e) => e.code, 'code', 'detached'),
        ),
      );
      await entered.future;
      backend.setForeground(false);
      backend.setForeground(true);
      continueWork.complete();
      await checked;
      await backend.refresh();
      expect(calls, isNot(contains('stop')));
      expect(daemon.running, isTrue);
    },
  );
  test(
    'native shortcut guard blocks a handoff before any daemon mutation',
    () async {
      await create(AndroidBackendMode.root);
      calls.clear();
      platform.rejectSwitch = true;
      await expectLater(
        choose(AndroidBackendMode.vpn),
        throwsA(isA<RootControlException>()),
      );
      expect(calls, isEmpty);
      expect(platform.switchReleases, 0);
      expect(backend.switching, isFalse);
      expect(daemon.running, isTrue);
    },
  );

  test(
    'native shortcut guard is released after successful and failed handoffs',
    () async {
      await create(AndroidBackendMode.root);
      daemon.failStop = true;
      await expectLater(
        choose(AndroidBackendMode.vpn),
        throwsA(isA<RootControlException>()),
      );
      expect(platform.switchHeld, isFalse);
      expect(platform.switchReleases, 1);
      daemon.failStop = false;
      await choose(AndroidBackendMode.vpn);
      expect(platform.switchHeld, isFalse);
      expect(platform.switchReleases, 2);
      expect(backend.mode, AndroidBackendMode.vpn);
    },
  );
}
