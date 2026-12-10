import 'dart:async';
import 'dart:convert';

import 'package:bett_box/common/system.dart';
import 'package:bett_box/state.dart';
import 'package:flutter/services.dart';

import '../clash/lib.dart';
import '../clash/root_backend.dart';

typedef NativeEventCallback = Future<void> Function(
  String method,
  dynamic arguments,
);

class Service {
  static final Service _instance = Service._internal();
  final MethodChannel methodChannel = const MethodChannel('service');

  final List<NativeEventCallback> _nativeEventCallbacks = [];

  Service._internal() {
    methodChannel.setMethodCallHandler(_handleMethodCall);
  }

  factory Service() => _instance;

  Future<dynamic> _handleMethodCall(MethodCall call) async {
    for (final callback in List.of(_nativeEventCallbacks)) {
      await callback(call.method, call.arguments);
    }
  }

  void addNativeEventCallback(NativeEventCallback callback) {
    _nativeEventCallbacks.add(callback);
  }

  void removeNativeEventCallback(NativeEventCallback callback) {
    _nativeEventCallbacks.remove(callback);
  }

  Future<bool?> requestNotificationsPermission() =>
      methodChannel.invokeMethod<bool>('requestNotificationsPermission');

  Future<bool?> syncColdStart(
    String data, {
    String? scriptProfile,
    String? scriptPath,
  }) {
    return methodChannel.invokeMethod<bool>('syncColdStart', {
      'data': data,
      'scriptProfile': scriptProfile,
      'scriptPath': scriptPath,
    });
  }

  Future<bool?> coldStartReady() =>
      methodChannel.invokeMethod<bool>('coldStartReady');

  Future<bool> isVpnBlocked() async =>
      await methodChannel.invokeMethod<bool>('isVpnBlocked') ?? true;

  Future<bool?> startVpn() async {
    final options = await clashLib?.getAndroidVpnOptions();
    return await methodChannel.invokeMethod<bool>('startVpn', {
      'data': json.encode(options),
    });
  }

  Future<bool?> stopVpn() => methodChannel.invokeMethod<bool>('stopVpn');

  Future<bool> isSmartStopped() async {
    return await methodChannel.invokeMethod<bool>('isSmartStopped') ?? false;
  }

  Future<void> requestSmartAutoStopCheck() =>
      methodChannel.invokeMethod<bool>('requestSmartAutoStopCheck');

  Future<String?> getCurrentDns() =>
      methodChannel.invokeMethod<String>('getCurrentDns');

  Future<bool> getStatus() async {
    return await methodChannel.invokeMethod<bool>('status') ?? false;
  }

  String? _speedNotificationProfile;

  bool needsSpeedNotificationSync(String profileName) =>
      _speedNotificationProfile != profileName;

  Future<void> updateNotificationSpeed(
    String profileName,
    String speedInfo,
  ) async {
    await methodChannel.invokeMethod<void>(
      androidBackend.isRoot
          ? 'rootNotificationSpeed'
          : 'updateNotificationSpeed',
      {'profileName': profileName, 'speedInfo': speedInfo},
    );
    _speedNotificationProfile = profileName;
  }

  Future<void> restoreNotification() async {
    _speedNotificationProfile = null;
    await methodChannel.invokeMethod<void>(
      androidBackend.isRoot ? 'restoreRootNotification' : 'restoreNotification',
    );
  }

  Future<bool?> setHighPriorityNotification(bool enabled) async {
    if (androidBackend.isRoot) {
      await methodChannel.invokeMethod<void>('setRootNotificationPriority', {
        'enabled': enabled,
      });
      return true;
    }
    return await methodChannel.invokeMethod<bool>(
      'setHighPriorityNotification',
      {'enabled': enabled},
    );
  }

  Future<void> setRootRuntimeState({
    required bool active,
    required String profileName,
    required bool smartStopped,
    required bool highPriorityNotification,
    required bool networkSpeedNotification,
  }) => methodChannel.invokeMethod<void>('rootRuntimeState', {
    'active': active,
    'profileName': profileName,
    'smartStopped': smartStopped,
    'highPriorityNotification': highPriorityNotification,
    'networkSpeedNotification': networkSpeedNotification,
  });

  Future<void> refreshRootNotification() =>
      methodChannel.invokeMethod<void>('refreshRootNotification');

  Future<bool?> resumeCore() => methodChannel.invokeMethod<bool>('resumeCore');
}

Service? get rootNotificationService =>
    system.isAndroid && !globalState.isService ? Service() : null;

Service? get service =>
    system.isAndroid && !androidBackend.isRoot ? Service() : null;
