import 'dart:async';
import 'dart:convert';
import 'dart:ffi';
import 'dart:isolate';

import 'package:ffi/ffi.dart';
import 'package:bett_box/common/common.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:bett_box/models/models.dart';
import 'package:bett_box/state.dart';

import 'generated/clash_ffi.dart';
import 'interface.dart';
import 'root_backend.dart';

class ClashLib extends ClashHandlerInterface with AndroidClashInterface {
  static ClashLib? _instance;
  final ClashFFI _clashFFI;
  final _receiverPort = ReceivePort();
  bool _disposed = false;

  ClashLib._internal()
    : _clashFFI = ClashFFI(DynamicLibrary.open('libmeta.so')) {
    _clashFFI.initNativeApiBridge(NativeApi.initializeApiDLData);
    _receiverPort.listen((message) {
      if (message is String) {
        handleResultMessage(message);
      }
    });
    if (!globalState.isService) {
      _clashFFI.attachMessagePort(_receiverPort.sendPort.nativePort);
    }
  }

  factory ClashLib() => _instance ??= ClashLib._internal();

  /// Stop the in-process VPN core before handing traffic to the Root daemon.
  /// The native library is shared with JNI; there is no service Dart engine to
  /// destroy in the upstream FFI architecture.
  static Future<void> shutdownForBackendSwitch() async {
    final old = _instance;
    if (old == null) return;
    if (!await old.invoke<bool>(
      method: ActionMethod.shutdown,
      timeout: const Duration(seconds: 8),
    )) {
      throw StateError('Could not verify the VPN core shutdown');
    }
    _instance = null;
    old._disposed = true;
    old._clashFFI.attachMessagePort(0);
    old._receiverPort.close();
  }

  @override
  Future<bool> preload() async => true;

  @override
  bool destroy() => true;

  @override
  void reStart() {}

  @override
  Object? sendMessage(String message) {
    if (_disposed) throw const CoreDisconnectedException();
    final messageChar = message.toNativeUtf8().cast<Char>();
    try {
      _clashFFI.invokeAction(messageChar, _receiverPort.sendPort.nativePort);
    } finally {
      malloc.free(messageChar);
    }
    return null;
  }

  @override
  Future<AndroidVpnOptions?> getAndroidVpnOptions() async {
    final res = await invoke<String>(method: ActionMethod.getAndroidVpnOptions);
    if (res.isEmpty) return null;
    return AndroidVpnOptions.fromJson(json.decode(res) as Map<String, Object?>);
  }

  @override
  Future<bool> updateDns(String value) {
    return invoke<bool>(method: ActionMethod.updateDns, data: value);
  }

  @override
  Future<DateTime?> getRunTime() async {
    final runTimeString = await invoke<String>(method: ActionMethod.getRunTime);
    if (runTimeString.isEmpty) return null;
    return DateTime.fromMillisecondsSinceEpoch(int.parse(runTimeString));
  }

  @override
  Future<String> getCurrentProfileName() {
    return invoke<String>(method: ActionMethod.getCurrentProfileName);
  }
}

/// Raw, non-listening bridge used only for Root's offline profile tools.
/// Unlike [ClashLib], it never attaches a UI message port or starts VPN state.
class ClashLibHandler {
  static ClashLibHandler? _instance;
  final ClashFFI _clashFFI;

  ClashLibHandler._internal()
    : _clashFFI = ClashFFI(DynamicLibrary.open('libmeta.so')) {
    _clashFFI.initNativeApiBridge(NativeApi.initializeApiDLData);
  }

  factory ClashLibHandler() => _instance ??= ClashLibHandler._internal();

  Future<String> invokeAction(String actionParams, {Duration? timeout}) async {
    final completer = Completer<String>();
    final receiver = ReceivePort();
    receiver.listen((message) {
      if (!completer.isCompleted) completer.complete(message as String);
    });
    try {
      final action = actionParams.toNativeUtf8().cast<Char>();
      try {
        _clashFFI.invokeAction(action, receiver.sendPort.nativePort);
      } finally {
        malloc.free(action);
      }
      return await (timeout == null
          ? completer.future
          : completer.future.timeout(timeout));
    } finally {
      receiver.close();
    }
  }
}

ClashLib? get clashLib =>
    system.isAndroid && !androidBackend.isRoot ? ClashLib() : null;
