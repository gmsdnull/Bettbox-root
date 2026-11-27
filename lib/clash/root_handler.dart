import 'dart:async';
import 'dart:convert';

import 'package:bett_box/common/common.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/state.dart';

import 'core.dart';
import 'interface.dart';
import 'lib.dart';
import 'message.dart';
import 'root_backend.dart';
import 'root_client.dart';

/// Bridges the existing presentation API without letting an unsupported Root
/// operation fall through to a local Clash service/core.
class RootClashHandler extends ClashHandlerInterface {
  RootClashHandler(this.backend) {
    backend.events.listen(_onEvent);
  }

  final AndroidBackendController backend;
  Future<void>? _profileTools;

  static const offlineMethods = {
    ActionMethod.validateConfig,
    ActionMethod.importProfile,
    ActionMethod.downloadProfile,
    ActionMethod.getConfig,
    ActionMethod.getRuntimeConfig,
    ActionMethod.getProxyConfig,
    ActionMethod.updateExpandedProvider,
    ActionMethod.exportConfig,
    ActionMethod.mergeProfiles,
    ActionMethod.generateAgeKeyPair,
    ActionMethod.convertAgeSecretKeyToPublicKey,
    ActionMethod.decryptAgeConfig,
    ActionMethod.ageCrypt,
    ActionMethod.parseNodes,
    ActionMethod.registerWarp,
    ActionMethod.storeGet,
    ActionMethod.storeSet,
    ActionMethod.storeList,
    ActionMethod.storeClear,
    ActionMethod.mrsPrepare,
    ActionMethod.mrsLookup,
    ActionMethod.mrsDump,
    ActionMethod.cancelMrsLookup,
  };

  static const _reads = {
    ActionMethod.getProxies,
    ActionMethod.getMode,
    ActionMethod.getTraffic,
    ActionMethod.getTrafficSnapshot,
    ActionMethod.getConnections,
    ActionMethod.getConnectionsSummary,
    ActionMethod.getCoreStatus,
    ActionMethod.getLogs,
    ActionMethod.getExternalProviders,
    ActionMethod.getExternalProvider,
    ActionMethod.getDialerDependents,
    ActionMethod.checkDialerUdp,
    ActionMethod.asyncTestDelay,
    ActionMethod.asyncTestDelays,
    ActionMethod.getRequests,
    ActionMethod.getMemory,
    ActionMethod.getInterfaces,
    ActionMethod.getCountryCode,
    ActionMethod.parseExternalProviderContent,
    ActionMethod.probeSpeedTest,
    ActionMethod.getSpeedTestServers,
    ActionMethod.testNode,
    ActionMethod.routeTrace,
    ActionMethod.dnsQuery,
    ActionMethod.getTrafficStats,
  };

  static const _mutations = {
    ActionMethod.changeProxy,
    ActionMethod.resetTraffic,
    ActionMethod.closeConnection,
    ActionMethod.closeConnections,
    ActionMethod.closeGroupConnections,
    ActionMethod.resetConnections,
    ActionMethod.clearLogs,
    ActionMethod.flushFakeIP,
    ActionMethod.flushDnsCache,
    ActionMethod.clearRequests,
    ActionMethod.startTrackRequests,
    ActionMethod.stopTrackRequests,
    ActionMethod.updateGeoData,
    ActionMethod.updateExternalProvider,
    ActionMethod.sideLoadExternalProvider,
    ActionMethod.forceGc,
    ActionMethod.startSpeedTest,
    ActionMethod.cancelSpeedTest,
    ActionMethod.startStunTest,
    ActionMethod.cancelStunTest,
    ActionMethod.startIperfServer,
    ActionMethod.stopIperfServer,
    ActionMethod.startIperfClient,
    ActionMethod.cancelIperfClient,
    ActionMethod.startLocalPing,
    ActionMethod.cancelLocalPing,
    ActionMethod.clearTrafficStats,
    ActionMethod.startToolProxy,
    ActionMethod.stopToolProxy,
  };

  static bool supportsAction(
    ActionMethod method, {
    AndroidBackendController? backend,
  }) =>
      offlineMethods.contains(method) ||
      ((_reads.contains(method) || _mutations.contains(method)) &&
          (backend ?? androidBackend).supports(_rpcName(method)));

  static const _longActions = {
    ActionMethod.probeSpeedTest,
    ActionMethod.getSpeedTestServers,
    ActionMethod.testNode,
    ActionMethod.routeTrace,
    ActionMethod.dnsQuery,
    ActionMethod.updateGeoData,
    ActionMethod.updateExternalProvider,
  };

  static const presentationEvents = {
    'log',
    'delays',
    'groupsChanged',
    'request',
    'speedTest',
    'stunTest',
    'iperf',
    'localPing',
  };

  static String _rpcName(ActionMethod method) =>
      method == ActionMethod.resetConnections
      ? 'resetConnectionsMethod'
      : method.name;

  static const _resultMethods = {
    ActionMethod.getConfig,
    ActionMethod.getRuntimeConfig,
    ActionMethod.getProxyConfig,
    ActionMethod.updateExpandedProvider,
    ActionMethod.exportConfig,
    ActionMethod.mergeProfiles,
    ActionMethod.downloadProfile,
    ActionMethod.convertAgeSecretKeyToPublicKey,
  };

  // These are optional presentation polls. Socket failures are reflected by
  // the independent status poll, not as unhandled UI refresh exceptions.
  static const _polledReads = {
    ActionMethod.getProxies,
    ActionMethod.getTraffic,
    ActionMethod.getTrafficSnapshot,
    ActionMethod.getConnections,
    ActionMethod.getConnectionsSummary,
    ActionMethod.getCoreStatus,
    ActionMethod.getExternalProviders,
    ActionMethod.getLogs,
    ActionMethod.getRequests,
  };

  void _onEvent(RootEvent event) {
    if (!backend.isRoot || backend.status == null) return;
    final type = event.type;
    if (presentationEvents.contains(type) &&
        (event.data is Map<String, Object?> ||
            (type == 'delays' && event.data is List) ||
            type == 'groupsChanged')) {
      clashMessage.controller.add({'type': type, 'data': event.data});
    }
  }

  Future<void> _initProfileTools() async {
    await ClashCore.initGeo(profileTools: true);
    final method = 'initProfileTools';
    final id = '$method#${utils.id}';
    final response = await ClashLibHandler().invokeAction(
      jsonEncode({
        'id': id,
        'method': method,
        'data': jsonEncode(
          InitParams(
            homeDir: await appPath.homeDirPath,
            version: globalState.appState.version,
          ),
        ),
      }),
      timeout: const Duration(seconds: 15),
    );
    final separator = response.indexOf('\n');
    if (separator >= 0) {
      final header = jsonDecode(response.substring(0, separator));
      if (header is Map &&
          header['id'] == id &&
          header['method'] == method &&
          header['code'] == 0 &&
          response.substring(separator + 1) == 'true') {
        return;
      }
    }
    throw const RootControlException(
      'profile_tools_unavailable',
      '无法初始化本地配置工具，请更新应用内核。',
    );
  }

  Future<Object?> _offline(
    ActionMethod method,
    Object? data,
    Duration? timeout,
  ) async {
    // Root downloads are app-local; never use a leftover in-process tunnel.
    if (method == ActionMethod.downloadProfile) {
      final params = jsonDecode(data as String) as Map<String, Object?>;
      data = jsonEncode({...params, 'direct': true});
    }
    final ready = _profileTools ??= _initProfileTools();
    try {
      await ready;
    } catch (_) {
      if (identical(_profileTools, ready)) _profileTools = null;
      rethrow;
    }
    final id = '${method.name}#${utils.id}';
    final message = await ClashLibHandler().invokeAction(
      jsonEncode(Action(id: id, method: method, data: data)),
      timeout: timeout ?? const Duration(seconds: 30),
    );
    final result = decodeActionResult(message);
    if (result == null || result.method != method || result.id != id) {
      throw const RootControlException('profile_tools_error', '本地配置工具返回的数据无效。');
    }
    return _resultMethods.contains(method) ? result.toResult : result.data;
  }

  @override
  Future<T> invoke<T>({
    required ActionMethod method,
    dynamic data,
    Duration? timeout,
    FutureOr<T> Function()? onTimeout,
    T? defaultValue,
  }) async {
    Object? value;
    if (offlineMethods.contains(method)) {
      value = await _offline(method, data, timeout);
    } else if (_reads.contains(method) || _mutations.contains(method)) {
      final name = _rpcName(method);
      Future<Object?> request() => backend.rpc(
        name,
        data: data,
        timeout:
            timeout ??
            (_longActions.contains(method)
                ? const Duration(seconds: 45)
                : null),
      );
      try {
        value = _mutations.contains(method)
            ? await backend.mutate(request)
            : await request();
      } on RootControlException catch (error) {
        if (error.code == 'timeout' && onTimeout != null) {
          return await onTimeout();
        }
        if (_polledReads.contains(method) &&
            T == String &&
            const {
              'not_connected',
              'unpaired',
              'disconnected',
              'detached',
              'timeout',
              'auth_failed',
              'version_mismatch',
            }.contains(error.code)) {
          return '' as T;
        }
        rethrow;
      }
    } else {
      throw unsupportedRootOperation(method.name);
    }
    if (value is T) return value;
    if (T == String) return (value == null ? '' : jsonEncode(value)) as T;
    if (value == null && T == bool) return true as T;
    throw RootControlException('protocol_error', '${method.name} 返回的数据无效。');
  }

  @override
  Future<bool> preload() async => true;

  @override
  Future<bool> get isInit async => backend.status != null;

  @override
  Future<bool> setState(CoreState state) async {
    if (!backend.supports('setPresentationState')) return false;
    final settings = {
      'only-statistics-proxy': state.onlyStatisticsProxy,
      'current-profile-name':
          backend.status?.profileName ?? state.currentProfileName,
      'traffic-stats': state.trafficStats.toJson(),
    };
    final result = await backend.mutate(
      () => backend.rpc('setPresentationState', data: settings),
    );
    return result == true;
  }

  @override
  Future<bool> setForeground(bool value) async => false;

  @override
  Future<bool> forceGc({bool forceFreeOSMemory = false, bool purge = true}) =>
      invoke<bool>(
        method: ActionMethod.forceGc,
        data: forceFreeOSMemory ? (purge ? 'true' : 'free') : 'false',
      );

  // Log subscription is read-only and follows attachment, not daemon policy.
  @override
  void startLog() {}

  @override
  void stopLog() {}

  @override
  void startTrackRequests() => unawaited(_trackRequests(true));

  @override
  void stopTrackRequests() => unawaited(_trackRequests(false));

  Future<void> _trackRequests(bool enabled) async {
    final method = enabled
        ? ActionMethod.startTrackRequests
        : ActionMethod.stopTrackRequests;
    if (!backend.isRoot || !backend.supports(method.name)) return;
    try {
      await invoke<bool>(method: method);
    } on RootControlException catch (error) {
      commonPrint.warn('Root 请求记录状态更新失败：${error.message}');
    }
  }

  @override
  Future<bool> shutdown() async {
    backend.setForeground(false);
    return true;
  }

  @override
  Future<bool> destroy() => shutdown();

  @override
  void reStart() => throw unsupportedRootOperation('restart');

  @override
  FutureOr<Object?> sendMessage(String message) =>
      throw UnsupportedError('Root actions must use the explicit allowlist.');
}
