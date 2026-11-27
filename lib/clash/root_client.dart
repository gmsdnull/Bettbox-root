import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:bett_box/utils/frame_codec.dart';
import 'package:crypto/crypto.dart';

const rootProtocolVersion = 1;
const rootMaxFrameLength = 12 * 1024 * 1024;
const rootMaxYamlLength = 4 * 1024 * 1024;

class RootControlException implements Exception {
  const RootControlException(this.code, this.message);

  final String code;
  final String message;

  @override
  String toString() => message;
}

const _disconnected = RootControlException(
  'disconnected',
  '无法连接 Bettbox Root 后台服务，请检查后台部署状态和 Root 授权，再连接服务。',
);
const _timeout = RootControlException('timeout', 'Bettbox Root 后台服务响应超时。');
const _cancelled = RootControlException('detached', 'Root 控制连接已断开。');
const _badProtocol = RootControlException(
  'protocol_error',
  'Bettbox Root 后台服务返回的消息无效。',
);
const _badProof = RootControlException(
  'auth_failed',
  '无法验证 Bettbox Root 后台服务身份，请重新连接服务。',
);
const _version = RootControlException(
  'version_mismatch',
  'Bettbox Root 服务协议不兼容，请更新应用和 Root 后台服务。',
);

class RootEvent {
  const RootEvent(this.type, this.data);

  final String type;
  final Object? data;
}

abstract interface class RootTransport {
  Future<Object?> request(String method, {Object? data, Duration? timeout});
  Stream<RootEvent> subscribeLogs();
  void cancelActive();
}

/// An authenticated, one-request-per-socket client. No failed request is retried.
class BettboxdClient implements RootTransport {
  BettboxdClient({
    required this._readToken,
    Future<ConnectionTask<Socket>> Function()? connect,
    this.handshakeTimeout = const Duration(seconds: 3),
    this.requestTimeout = const Duration(seconds: 8),
    this.heartbeatTimeout = const Duration(seconds: 35),
  }) : _connect = connect ?? _connectLoopback;

  final Future<String?> Function() _readToken;
  final Future<ConnectionTask<Socket>> Function() _connect;
  final Duration handshakeTimeout;
  final Duration requestTimeout;
  final Duration heartbeatTimeout;
  final Set<_RootExchange> _active = {};

  static Future<ConnectionTask<Socket>> _connectLoopback() =>
      Socket.startConnect(InternetAddress.loopbackIPv4, 17979);

  _RootExchange _exchange() {
    final exchange = _RootExchange(_connect, _readToken, handshakeTimeout);
    _active.add(exchange);
    return exchange;
  }

  void _release(_RootExchange exchange) {
    _active.remove(exchange);
    exchange.close();
  }

  @override
  void cancelActive() {
    for (final exchange in _active.toList()) {
      _release(exchange);
    }
  }

  @override
  Future<Object?> request(
    String method, {
    Object? data,
    Duration? timeout,
  }) async {
    final exchange = _exchange();
    try {
      await exchange.sendRequest(method, data);
      final result = await exchange.response(timeout ?? requestTimeout);
      if (result.containsKey('event')) throw _badProtocol;
      return result['data'];
    } finally {
      _release(exchange);
    }
  }

  @override
  Stream<RootEvent> subscribeLogs() {
    _RootExchange? exchange;
    late final StreamController<RootEvent> controller;

    Future<void> receive(_RootExchange session) async {
      try {
        await session.sendRequest('subscribeLogs', null);
        final ack = await session.response(requestTimeout);
        if (ack.containsKey('event')) throw _badProtocol;
        while (!session.isClosed) {
          final message = await session.response(heartbeatTimeout);
          final event = message['event'];
          if (event is! Map<String, Object?> || event['type'] is! String) {
            throw _badProtocol;
          }
          if (!session.isClosed) {
            controller.add(RootEvent(event['type'] as String, event['data']));
          }
        }
      } catch (error, stack) {
        if (!session.isClosed) controller.addError(error, stack);
      } finally {
        _release(session);
        unawaited(controller.close());
      }
    }

    controller = StreamController<RootEvent>(
      onListen: () => unawaited(receive(exchange = _exchange())),
      // Do not wait for a frame, heartbeat or even an unfinished connect.
      onCancel: () {
        if (exchange case final session?) _release(session);
      },
    );
    return controller.stream;
  }
}

final _hex64 = RegExp(r'^[0-9a-f]{64}$');

bool _isHex64(Object? value) =>
    value is String && value.length == 64 && _hex64.hasMatch(value);

List<int> _hexBytes(String value) => [
  for (var i = 0; i < value.length; i += 2)
    int.parse(value.substring(i, i + 2), radix: 16),
];

String _nonce() {
  final random = Random.secure();
  return List.generate(
    32,
    (_) => random.nextInt(256),
  ).map((byte) => byte.toRadixString(16).padLeft(2, '0')).join();
}

bool _verify(Hmac hmac, String message, Object? proof) {
  if (!_isHex64(proof)) return false;
  final actual = _hexBytes(proof as String);
  final expected = hmac.convert(utf8.encode(message)).bytes;
  var diff = 0;
  for (var i = 0; i < expected.length; i++) {
    diff |= actual[i] ^ expected[i];
  }
  return diff == 0;
}

Map<String, Object?> _object(String message) {
  try {
    final value = jsonDecode(message);
    if (value is Map<String, Object?>) return value;
  } on FormatException {
    // Never propagate a decoder error containing the message body.
  }
  throw _badProtocol;
}

class _RootExchange {
  _RootExchange(this._connect, this._readToken, this._handshakeTimeout);

  final Future<ConnectionTask<Socket>> Function() _connect;
  final Future<String?> Function() _readToken;
  final Duration _handshakeTimeout;
  ConnectionTask<Socket>? _pending;
  Socket? _socket;
  StreamIterator<String>? _frames;
  bool isClosed = false;
  late Hmac _hmac;
  late final String _clientNonce;
  late final String _serverNonce;
  int _sequence = 0;

  Future<void> sendRequest(String method, Object? data) async {
    final token = await _readToken();
    if (isClosed) throw _cancelled;
    if (!_isHex64(token)) {
      throw const RootControlException(
        'unpaired',
        '使用 Root 模式前，请先为 Bettbox 开启 Root 权限并连接服务。使用 KernelSU 时，需先进入 KernelSU App 手动授权，再返回连接。',
      );
    }
    _hmac = Hmac(sha256, _hexBytes(token!));
    try {
      final task = await _connect()
          .then((task) {
            if (isClosed) {
              // Observe a connection that wins the race with cancellation.
              unawaited(
                task.socket.then<void>(
                  (socket) => socket.destroy(),
                  onError: (Object _, StackTrace _) {},
                ),
              );
              task.cancel();
              throw _cancelled;
            }
            return _pending = task;
          })
          .timeout(_handshakeTimeout);
      final socket = await task.socket
          .then((socket) {
            if (isClosed) {
              socket.destroy();
              throw _cancelled;
            }
            return _socket = socket;
          })
          .timeout(_handshakeTimeout);
      _pending = null;
      unawaited(
        socket.done.then<void>((_) {}, onError: (Object _, StackTrace _) {}),
      );
      _frames = StreamIterator(
        socket.transform(
          FrameDecoderTransformer(maxLength: rootMaxFrameLength),
        ),
      );
      _clientNonce = _nonce();
      await _send({
        'protocolVersion': rootProtocolVersion,
        'nonce': _clientNonce,
      });
      final hello = await _read(_handshakeTimeout);
      final version = hello['protocolVersion'];
      if (version is! int || version != rootProtocolVersion) throw _version;
      final nonce = hello['nonce'];
      if (!_isHex64(nonce)) throw _badProtocol;
      _serverNonce = nonce as String;
      if (!_verify(
        _hmac,
        'bettboxd/1/server\n$_clientNonce\n$_serverNonce',
        hello['proof'],
      )) {
        throw _badProof;
      }
      final request = jsonEncode({'method': method, 'data': data});
      await _send({
        'request': request,
        'proof': _hmac
            .convert(
              utf8.encode(
                'bettboxd/1/request\n$_clientNonce\n$_serverNonce\n$request',
              ),
            )
            .toString(),
      });
    } on TimeoutException {
      throw _timeout;
    } on SocketException {
      throw isClosed ? _cancelled : _disconnected;
    }
  }

  Future<void> _send(Map<String, Object?> message) async {
    if (isClosed) throw _cancelled;
    final bytes = utf8.encode(jsonEncode(message));
    if (bytes.length > rootMaxFrameLength) {
      throw const RootControlException(
        'frame_too_large',
        'Root 请求超出了 12 MiB 控制消息大小限制。',
      );
    }
    final frame = Uint8List(4 + bytes.length);
    ByteData.sublistView(frame).setUint32(0, bytes.length, Endian.little);
    frame.setRange(4, frame.length, bytes);
    _socket!.add(frame);
    await _socket!.flush().timeout(_handshakeTimeout);
  }

  Future<Map<String, Object?>> _read(Duration timeout) async {
    if (isClosed) throw _cancelled;
    final frames = _frames!;
    try {
      if (!await frames.moveNext().timeout(timeout)) {
        throw isClosed ? _cancelled : _disconnected;
      }
      if (isClosed) throw _cancelled;
      return _object(frames.current);
    } on TimeoutException {
      throw _timeout;
    } on SocketException {
      throw isClosed ? _cancelled : _disconnected;
    } on FormatException {
      throw _badProtocol;
    }
  }

  Future<Map<String, Object?>> response(Duration timeout) async {
    final signed = await _read(timeout);
    final data = signed['response'];
    if (data is! String) throw _badProtocol;
    final sequence = ++_sequence;
    if (!_verify(
      _hmac,
      'bettboxd/1/response\n$_clientNonce\n$_serverNonce\n$sequence\n$data',
      signed['proof'],
    )) {
      throw _badProof;
    }
    final decoded = _object(data);
    if (decoded['ok'] == true) return decoded;
    final error = decoded['error'];
    if (decoded['ok'] != false ||
        error is! Map<String, Object?> ||
        error['code'] is! String ||
        error['message'] is! String) {
      throw _badProtocol;
    }
    throw RootControlException(
      error['code'] as String,
      error['message'] as String,
    );
  }

  void close() {
    if (isClosed) return;
    isClosed = true;
    _pending?.cancel();
    _socket?.destroy();
    final frames = _frames;
    if (frames != null) unawaited(frames.cancel());
  }
}
