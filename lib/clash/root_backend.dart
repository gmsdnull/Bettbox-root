import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:synchronized/synchronized.dart';

import 'root_client.dart';

enum AndroidBackendMode { vpn, root }

abstract interface class AndroidBackendPlatform {
  Future<AndroidBackendMode> readMode();
  Future<void> writeMode(AndroidBackendMode value);
  Future<void> quiesceVpn();
  Future<void> pair();
  Future<String?> readToken();
}

abstract interface class AndroidBackendSwitchGuard {
  Future<void> beginBackendSwitch();
  Future<void> endBackendSwitch();
}

class _AndroidBackendChannel
    implements AndroidBackendPlatform, AndroidBackendSwitchGuard {
  static const _channel = MethodChannel('bettbox/android_backend');

  Future<T?> _call<T>(String method, [Object? arguments]) async {
    try {
      return await _channel.invokeMethod<T>(method, arguments);
    } on PlatformException catch (error) {
      throw RootControlException(
        error.code,
        error.message ?? 'Android 连接控制失败。',
      );
    }
  }

  @override
  Future<AndroidBackendMode> readMode() async =>
      switch (await _call<String>('getMode')) {
        'vpn' => AndroidBackendMode.vpn,
        'root' => AndroidBackendMode.root,
        _ => throw StateError('Android 连接模式无效'),
      };

  @override
  Future<void> writeMode(AndroidBackendMode value) async {
    await _call<void>('setMode', value.name);
  }

  @override
  Future<void> beginBackendSwitch() => _call<void>('beginBackendSwitch');

  @override
  Future<void> endBackendSwitch() => _call<void>('endBackendSwitch');

  @override
  Future<void> quiesceVpn() => _call<void>('quiesceVpn');

  @override
  Future<void> pair() => _call<void>('pair');

  @override
  Future<String?> readToken() => _call<String>('cachedToken');
}

class RootRuntimeInfo {
  const RootRuntimeInfo({
    required this.payloadAvailable,
    required this.bundledVersion,
    required this.installed,
    required this.installedVersion,
    required this.manager,
    required this.serviceStarted,
  });

  factory RootRuntimeInfo.fromData(Map<String, Object?> data) {
    T field<T>(String key) {
      final value = data[key];
      if (value is T) return value;
      throw const RootControlException(
        'protocol_error',
        'Android 返回的 Root 管理状态无效。',
      );
    }

    return RootRuntimeInfo(
      payloadAvailable: field<bool>('payloadAvailable'),
      bundledVersion: field<String>('bundledVersion'),
      installed: field<bool>('installed'),
      installedVersion: field<String>('installedVersion'),
      manager: field<String>('manager'),
      serviceStarted: field<bool>('serviceStarted'),
    );
  }

  final bool payloadAvailable;
  final String bundledVersion;
  final bool installed;
  final String installedVersion;
  final String manager;
  final bool serviceStarted;
}

class RootRuntimeManager extends ChangeNotifier {
  static const _channel = MethodChannel('bettbox/android_backend');

  RootRuntimeInfo? _info;
  RootControlException? _error;
  bool _working = false;

  RootRuntimeInfo? get info => _info;
  RootControlException? get error => _error;
  bool get working => _working;

  Future<RootRuntimeInfo> load() => _invoke('rootRuntimeInfo');

  Future<RootRuntimeInfo> install() =>
      _invoke('installRootRuntime', refreshBackend: true);

  Future<RootRuntimeInfo> uninstall() =>
      _invoke('uninstallRootRuntime', syncMode: true);

  Future<RootRuntimeInfo> _invoke(
    String method, {
    bool refreshBackend = false,
    bool syncMode = false,
  }) async {
    if (_working) {
      throw const RootControlException(
        'root_busy',
        '另一项 Root 管理操作正在进行中，请稍后重试。',
      );
    }
    _working = true;
    _error = null;
    notifyListeners();
    try {
      final data = await _channel.invokeMapMethod<String, Object?>(method);
      if (data == null) {
        throw const RootControlException(
          'protocol_error',
          'Android 未返回 Root 管理状态。',
        );
      }
      final next = RootRuntimeInfo.fromData(data);
      _info = next;
      if (syncMode) await androidBackend.syncModeFromPlatform();
      if (refreshBackend && androidBackend.isRoot && next.serviceStarted) {
        await androidBackend.refresh(forceHello: true);
      }
      return next;
    } on PlatformException catch (error) {
      final converted = RootControlException(
        error.code,
        error.message ?? 'Android Root 管理操作失败。',
      );
      _error = converted;
      throw converted;
    } on RootControlException catch (error) {
      _error = error;
      rethrow;
    } finally {
      _working = false;
      notifyListeners();
    }
  }
}

class RootHello {
  RootHello.fromData(Object? value) {
    final data = _object(value);
    if (data['protocolVersion'] != rootProtocolVersion) {
      throw const RootControlException(
        'version_mismatch',
        'Bettbox Root 服务协议不兼容，请更新应用和 Root 后台服务。',
      );
    }
    final methods = data['capabilities'];
    if (methods is! List || methods.any((item) => item is! String)) {
      throw _invalidStatus;
    }
    capabilities = Set<String>.unmodifiable(methods.cast<String>());
    coreVersion = _text(data, 'coreVersion');
    sourceCommit = _text(data, 'sourceCommit');
    abi = _text(data, 'abi');
  }

  late final Set<String> capabilities;
  late final String coreVersion;
  late final String sourceCommit;
  late final String abi;
}

class RootStatus {
  RootStatus.fromData(Object? value) {
    final data = _object(value);
    if (data['controlAlive'] != true) throw _invalidStatus;
    coreReady = _bool(data, 'coreReady');
    final configured = data['configReady'];
    if (configured != null && configured is! bool) throw _invalidStatus;
    configReady = configured == true;
    networkReady = _bool(data, 'networkReady');
    desiredRunning = _bool(data, 'desiredRunning');
    smartStopped = data['smartStopped'] == null
        ? false
        : _bool(data, 'smartStopped');
    dozeSuspended = data['dozeSuspended'] == null
        ? false
        : _bool(data, 'dozeSuspended');
    instanceId = _text(data, 'instanceId');
    revision = _int(data, 'revision');
    runningSince = _int(data, 'runningSince');
    lastError = _text(data, 'lastError');
    errorCode = _text(data, 'errorCode');
    profileId = _text(data, 'profileId');
    profileName = _text(data, 'profileName');
    mode = _text(data, 'mode');
    networkMode = _text(data, 'networkMode');
    final selectedData = data['selected'];
    if (selectedData == null) {
      selected = const {};
    } else if (selectedData is Map<String, Object?> &&
        selectedData.values.every((item) => item is String)) {
      selected = Map.unmodifiable(selectedData.cast<String, String>());
    } else {
      throw _invalidStatus;
    }
  }

  late final bool coreReady;
  late final bool configReady;
  late final bool networkReady;
  late final bool desiredRunning;
  late final bool smartStopped;
  late final bool dozeSuspended;
  late final String instanceId;
  late final int revision;
  late final int runningSince;
  late final String lastError;
  late final String errorCode;
  late final String profileId;
  late final String profileName;
  late final String mode;
  late final Map<String, String> selected;
  late final String networkMode;

  bool get isRunning =>
      coreReady &&
      runningSince > 0 &&
      (networkReady || networkMode == 'explicit');
  bool get needsStop =>
      coreReady || desiredRunning || runningSince > 0 || networkReady;

  bool sameAs(RootStatus? other) =>
      other != null &&
      coreReady == other.coreReady &&
      configReady == other.configReady &&
      networkReady == other.networkReady &&
      desiredRunning == other.desiredRunning &&
      smartStopped == other.smartStopped &&
      dozeSuspended == other.dozeSuspended &&
      instanceId == other.instanceId &&
      revision == other.revision &&
      runningSince == other.runningSince &&
      lastError == other.lastError &&
      errorCode == other.errorCode &&
      profileId == other.profileId &&
      profileName == other.profileName &&
      mode == other.mode &&
      networkMode == other.networkMode &&
      mapEquals(selected, other.selected);
}

const _invalidStatus = RootControlException(
  'protocol_error',
  'Bettbox Root 后台服务返回的状态或版本信息无效。',
);
const _detached = RootControlException('detached', 'Root 控制连接已断开。');
const _vpnNotStopped = RootControlException(
  'vpn_not_stopped',
  '无法确认 VPN 已停止，未启用 Root 模式。',
);
const _rootNotStopped = RootControlException(
  'root_not_stopped',
  '无法确认 Root 服务已停止，未启用 VPN 模式。',
);

Map<String, Object?> _object(Object? value) {
  if (value is Map<String, Object?>) return value;
  throw _invalidStatus;
}

String _text(Map<String, Object?> data, String key) => switch (data[key]) {
  final String value => value,
  null => '',
  _ => throw _invalidStatus,
};

bool _bool(Map<String, Object?> data, String key) => switch (data[key]) {
  final bool value => value,
  _ => throw _invalidStatus,
};

int _int(Map<String, Object?> data, String key) => switch (data[key]) {
  final int value when value >= 0 => value,
  _ => throw _invalidStatus,
};

RootControlException unsupportedRootOperation(String method) =>
    RootControlException('unsupported', 'Root 模式不支持 $method 操作。');

/// The app's connection selection and foreground-only, read-only attachment.
/// All writes (including mode transitions) go through the same lock; attachment
/// never calls start, stop, apply or the in-process core.
class AndroidBackendController extends ChangeNotifier {
  AndroidBackendController({
    required AndroidBackendPlatform platform,
    RootTransport? transport,
    this.pollInterval = const Duration(seconds: 4),
  }) : _platform = platform,
       _transport = transport ?? BettboxdClient(readToken: platform.readToken);

  final AndroidBackendPlatform _platform;
  final RootTransport _transport;
  final Duration pollInterval;
  final _operations = Lock(reentrant: true);
  final _leaseKey = Object();
  final _events = StreamController<RootEvent>.broadcast();
  // Cancelled synchronously by _closeEvents on detach or a stale daemon.
  // ignore: cancel_subscriptions
  StreamSubscription<RootEvent>? _subscription;
  Timer? _poller;
  bool _foreground = false;
  bool _disposed = false;
  Future<RootStatus?>? _refreshTask;
  bool _switching = false;
  int _attachment = 0;
  String? _instanceId;
  AndroidBackendMode _mode = AndroidBackendMode.vpn;
  RootHello? _hello;
  RootStatus? _status;
  RootControlException? _error;

  AndroidBackendMode get mode => _mode;
  bool get isRoot => _mode == AndroidBackendMode.root;
  bool get switching => _switching;
  RootStatus? get status => _status;
  RootHello? get hello => _hello;
  RootControlException? get error => _error;
  Stream<RootEvent> get events => _events.stream;
  int get _lease => Zone.current[_leaseKey] as int? ?? _attachment;

  bool supports(String method) =>
      _hello?.capabilities.contains(method) ?? false;

  Future<void> load() async {
    _mode = await _platform.readMode();
  }

  Future<void> syncModeFromPlatform() => _operations.synchronized(() async {
    final wasRoot = isRoot;
    _mode = await _platform.readMode();
    if (isRoot) {
      _attach();
    } else if (wasRoot) {
      _detach(notify: false);
    }
    if (!_disposed) notifyListeners();
  });

  void setForeground(bool value) {
    if (_disposed || _foreground == value) return;
    _foreground = value;
    if (!value) {
      _detach();
    } else if (isRoot) {
      _attach();
    }
  }

  /// Pause the foreground-only transport while keeping the last known
  /// presentation state available for Android's recent-task snapshot.
  /// Commands remain unavailable until [setForeground] attaches again.
  void suspend() {
    if (_disposed || !_foreground) return;
    _foreground = false;
    _detach(preserveState: true);
  }

  void _attach() {
    if (!_foreground || !isRoot || _disposed) return;
    Zone.root.run(() {
      _poller ??= Timer.periodic(pollInterval, (_) => unawaited(refresh()));
      unawaited(refresh());
    });
  }

  void _closeEvents() {
    final subscription = _subscription;
    _subscription = null;
    if (subscription != null) unawaited(subscription.cancel());
  }

  void _detach({bool notify = true, bool preserveState = false}) {
    _attachment++;
    _poller?.cancel();
    _poller = null;
    _closeEvents();
    _transport.cancelActive();
    if (!preserveState) {
      _hello = null;
      _instanceId = null;
      _status = null;
      _error = null;
    }
    if (notify && !_disposed) notifyListeners();
  }

  void _listen() {
    if (!_foreground ||
        !isRoot ||
        !supports('subscribeLogs') ||
        _subscription != null) {
      return;
    }
    final attachment = _attachment;
    _subscription = _transport.subscribeLogs().listen(
      (event) {
        if (attachment != _attachment || event.type == 'heartbeat') return;
        _events.add(event);
        if (event.type == 'groupsChanged') {
          Zone.root.run(() => unawaited(refresh()));
        }
      },
      onError: (Object _) {},
      onDone: () {
        if (attachment == _attachment) _subscription = null;
      },
      cancelOnError: false,
    );
  }

  Future<RootStatus?> refresh({bool forceHello = false}) {
    if (!_foreground || _disposed) return Future.value(_status);
    return _refreshTask ??= _refresh(forceHello, _attachment);
  }

  Future<RootStatus?> _refresh(bool forceHello, int attachment) async {
    try {
      return await _operations.synchronized(() {
        if (attachment != _attachment) return null;
        return _readStatus(forceHello: forceHello);
      });
    } on RootControlException {
      return null;
    } finally {
      _refreshTask = null;
      if (attachment != _attachment && _foreground && isRoot && !_disposed) {
        Zone.root.run(() => unawaited(refresh()));
      }
    }
  }

  void _setStatus(RootStatus status, {bool helloChanged = false}) {
    final changed = helloChanged || _error != null || !status.sameAs(_status);
    _status = status;
    _error = null;
    if (changed) notifyListeners();
    _listen();
  }

  void _setError(RootControlException error) {
    final changed =
        _status != null ||
        _error?.code != error.code ||
        _error?.message != error.message;
    _status = null;
    _hello = null;
    _instanceId = null;
    _error = error;
    _closeEvents();
    if (changed) notifyListeners();
  }

  void _requireForeground(int attachment) {
    if (!_foreground || _disposed || attachment != _attachment) throw _detached;
  }

  Future<RootStatus> _readStatus({bool forceHello = false}) async {
    final attachment = _lease;
    _requireForeground(attachment);
    try {
      final status = RootStatus.fromData(await _transport.request('status'));
      _requireForeground(attachment);
      final helloChanged =
          forceHello || _hello == null || _instanceId != status.instanceId;
      if (helloChanged) {
        final hello = RootHello.fromData(await _transport.request('hello'));
        _requireForeground(attachment);
        if (_instanceId != status.instanceId) _closeEvents();
        _hello = hello;
        _instanceId = status.instanceId;
      }
      _setStatus(status, helloChanged: helloChanged);
      return status;
    } on RootControlException catch (error) {
      if (attachment == _attachment) _setError(error);
      rethrow;
    }
  }

  /// A user-invoked operation; loading/resuming only ever reads the cached token.
  Future<void> pair() => _operations.synchronized(() async {
    _requireForeground(_attachment);
    await _platform.pair();
    if (_foreground && !_disposed) await _readStatus(forceHello: true);
  });

  Future<T> mutate<T>(Future<T> Function() action) {
    final attachment = _lease;
    return _operations.synchronized(() {
      _requireForeground(attachment);
      if (!isRoot) throw _detached;
      return runZoned(action, zoneValues: {_leaseKey: attachment});
    });
  }

  Future<RootStatus> requireStatus() => mutate(_readStatus);

  Future<Object?> rpc(String method, {Object? data, Duration? timeout}) async {
    final attachment = _lease;
    _requireForeground(attachment);
    if (!isRoot) throw _detached;
    if (_status == null) {
      throw _error ??
          const RootControlException(
            'not_connected',
            '尚未连接 Root 控制服务，请刷新状态或在授权后连接服务。',
          );
    }
    if (!supports(method)) throw unsupportedRootOperation(method);
    final result = await _transport.request(
      method,
      data: data,
      timeout: timeout,
    );
    _requireForeground(attachment);
    return result;
  }

  Future<RootStatus> command(String method, {Object? data}) => mutate(() async {
    final result = RootStatus.fromData(
      await rpc(method, data: data, timeout: const Duration(seconds: 90)),
    );
    _setStatus(result);
    return result;
  });

  Future<void> select(
    AndroidBackendMode target, {
    required Future<void> Function() shutdownVpn,
    required Future<void> Function(bool restoreRunning) prepareVpn,
    required bool vpnWasRunning,
  }) {
    final attachment = _attachment;
    return _operations.synchronized(() async {
      _requireForeground(attachment);
      if (target == _mode) return;
      _switching = true;
      notifyListeners();
      final guard = _platform is AndroidBackendSwitchGuard
          ? _platform as AndroidBackendSwitchGuard
          : null;
      var nativeSwitchHeld = false;
      try {
        await guard?.beginBackendSwitch();
        nativeSwitchHeld = guard != null;
        if (target == AndroidBackendMode.root) {
          // A failed probe leaves the working VPN untouched. Pairing is explicit.
          await _readStatus(forceHello: true);
          _requireForeground(attachment);
          await _platform.writeMode(AndroidBackendMode.root);
          try {
            await _platform.quiesceVpn();
            await shutdownVpn();
          } catch (error) {
            try {
              await _platform.writeMode(AndroidBackendMode.vpn);
              await prepareVpn(vpnWasRunning);
            } catch (_) {
              // Stay on whichever native mode was durably recorded.
              await _reloadMode();
              throw const RootControlException(
                'switch_rollback_failed',
                'VPN 停止失败，且未能完整恢复原状态。启动前请先检查 VPN 状态。',
              );
            }
            if (error is RootControlException) rethrow;
            throw _vpnNotStopped;
          }
          _mode = target;
          _attach();
        } else {
          final previous = await _readStatus(forceHello: true);
          if (previous.needsStop) {
            await command('stop');
          }
          final stopped = await _readStatus();
          if (stopped.needsStop || stopped.instanceId != previous.instanceId) {
            throw _rootNotStopped;
          }
          _requireForeground(attachment);
          await _platform.writeMode(AndroidBackendMode.vpn);
          _mode = target;
          _detach(notify: false);
          try {
            await prepareVpn(false);
          } catch (_) {
            // Block a possible native VPN start before restoring the old backend.
            try {
              await _platform.writeMode(AndroidBackendMode.root);
              await _platform.quiesceVpn();
              await shutdownVpn();
              _mode = AndroidBackendMode.root;
              if (_foreground &&
                  _attachment == attachment + 1 &&
                  previous.desiredRunning) {
                final current = await _readStatus();
                if (current.instanceId == stopped.instanceId &&
                    current.revision == stopped.revision &&
                    !current.needsStop) {
                  final restored = await command('start');
                  if (previous.isRunning
                      ? !restored.isRunning
                      : !restored.desiredRunning) {
                    throw const RootControlException(
                      'root_restore_failed',
                      '无法恢复之前的 Root 运行状态。',
                    );
                  }
                }
              }
              _attach();
            } catch (_) {
              await _reloadMode();
              throw const RootControlException(
                'switch_rollback_failed',
                'VPN 初始化失败，且未能完整恢复原状态。启动前请先检查 Root 状态。',
              );
            }
            throw const RootControlException(
              'vpn_unavailable',
              'VPN 初始化失败，已恢复 Root 模式。',
            );
          }
        }
      } finally {
        try {
          if (nativeSwitchHeld) await guard!.endBackendSwitch();
        } finally {
          _switching = false;
          if (!_disposed) notifyListeners();
        }
      }
    });
  }

  Future<void> _reloadMode() async {
    _mode = await _platform.readMode();
    if (isRoot) _attach();
  }

  @override
  void dispose() {
    _disposed = true;
    _detach(notify: false);
    unawaited(_events.close());
    super.dispose();
  }
}

final androidBackend = AndroidBackendController(
  platform: _AndroidBackendChannel(),
);

final rootRuntimeManager = RootRuntimeManager();
