import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:bett_box/clash/root_client.dart';
import 'package:bett_box/utils/frame_codec.dart';
import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';

final _token = List.generate(
  32,
  (i) => i.toRadixString(16).padLeft(2, '0'),
).join();
final _remoteNonce = 'ab' * 32;
final _hmac = Hmac(sha256, List<int>.generate(32, (i) => i));

String _proof(String body) => _hmac.convert(utf8.encode(body)).toString();

Matcher _code(String code) =>
    isA<RootControlException>().having((e) => e.code, 'code', code);

class _Peer {
  _Peer(this.socket)
    : frames = StreamIterator(socket.transform(FrameDecoderTransformer()));

  final Socket socket;
  final StreamIterator<String> frames;
  late final String clientNonce;
  int sequence = 0;

  Future<Map<String, Object?>> read() async {
    expect(await frames.moveNext().timeout(const Duration(seconds: 2)), isTrue);
    return jsonDecode(frames.current) as Map<String, Object?>;
  }

  Future<void> send(
    Map<String, Object?> packet, {
    bool fragment = false,
  }) async {
    final bytes = utf8.encode(jsonEncode(packet));
    final length = ByteData(4)..setUint32(0, bytes.length, Endian.little);
    socket.add(length.buffer.asUint8List());
    if (fragment) {
      await socket.flush();
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    socket.add(bytes);
    await socket.flush();
  }

  Future<void> hello({int version = 1, bool badProof = false}) async {
    final hello = await read();
    expect(hello.keys, unorderedEquals(['protocolVersion', 'nonce']));
    expect(hello['protocolVersion'], 1);
    clientNonce = hello['nonce'] as String;
    expect(clientNonce, matches(r'^[0-9a-f]{64}$'));
    await send({
      'protocolVersion': version,
      'nonce': _remoteNonce,
      'proof': badProof
          ? '0' * 64
          : _proof('bettboxd/1/server\n$clientNonce\n$_remoteNonce'),
    }, fragment: true);
  }

  Future<Map<String, Object?>> request() async {
    final envelope = await read();
    final request = envelope['request'] as String;
    expect(
      envelope['proof'],
      _proof('bettboxd/1/request\n$clientNonce\n$_remoteNonce\n$request'),
    );
    expect(request, isNot(contains(_token)));
    return jsonDecode(request) as Map<String, Object?>;
  }

  Future<void> response(Map<String, Object?> body, {int? fakeSequence}) async {
    final text = jsonEncode(body);
    await send({
      'response': text,
      'proof': _proof(
        'bettboxd/1/response\n$clientNonce\n$_remoteNonce\n${fakeSequence ?? ++sequence}\n$text',
      ),
    });
  }

  Future<void> close() async {
    socket.destroy();
    await frames.cancel();
  }
}

Future<void> _withPeer(
  Future<void> Function(BettboxdClient client) checkClient,
  Future<void> Function(_Peer peer) checkPeer,
) async {
  final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
  final client = BettboxdClient(
    readToken: () async => _token,
    connect: () =>
        Socket.startConnect(InternetAddress.loopbackIPv4, server.port),
  );
  final peer = server.first.then((socket) async {
    final peer = _Peer(socket);
    try {
      await checkPeer(peer);
    } finally {
      await peer.close();
    }
  });
  try {
    await Future.wait([checkClient(client), peer]);
  } finally {
    client.cancelActive();
    await server.close();
  }
}

void main() {
  test(
    'authenticates exact inner JSON over fragmented little-endian frames',
    () async {
      const data = '节点🌐\nline "two"';
      await _withPeer(
        (client) async {
          expect(await client.request('changeProxy', data: data), {
            'code': 123,
          });
        },
        (peer) async {
          await peer.hello();
          expect(await peer.request(), {'method': 'changeProxy', 'data': data});
          await peer.response({
            'ok': true,
            'data': {'code': 123},
          });
        },
      );
    },
  );

  for (final (version, badProof, code) in [
    (2, false, 'version_mismatch'),
    (1, true, 'auth_failed'),
  ]) {
    test('$code closes the socket without disclosing the request', () async {
      await _withPeer(
        (client) async {
          await expectLater(
            client.request('applyConfig', data: 'private'),
            throwsA(_code(code)),
          );
        },
        (peer) async {
          await peer.hello(version: version, badProof: badProof);
          expect(
            await peer.frames.moveNext().timeout(const Duration(seconds: 2)),
            isFalse,
          );
        },
      );
    });
  }

  test(
    'preserves signed RPC error codes and rejects an oversized frame header',
    () async {
      await _withPeer(
        (client) async {
          await expectLater(
            client.request('unsupported'),
            throwsA(_code('unsupported')),
          );
        },
        (peer) async {
          await peer.hello();
          await peer.request();
          await peer.response({
            'ok': false,
            'error': {'code': 'unsupported', 'message': 'Not supported'},
          });
        },
      );
      await _withPeer(
        (client) async {
          await expectLater(
            client.request('status'),
            throwsA(_code('protocol_error')),
          );
        },
        (peer) async {
          await peer.hello();
          await peer.request();
          final header = ByteData(4)
            ..setUint32(0, rootMaxFrameLength + 1, Endian.little);
          peer.socket.add(header.buffer.asUint8List());
          await peer.socket.flush();
        },
      );
    },
  );

  test(
    'log stream checks response sequence, even for heartbeat frames',
    () async {
      await _withPeer(
        (client) async {
          await expectLater(
            client.subscribeLogs(),
            emitsInOrder([
              isA<RootEvent>().having((e) => e.type, 'type', 'heartbeat'),
              emitsError(_code('auth_failed')),
              emitsDone,
            ]),
          );
        },
        (peer) async {
          await peer.hello();
          expect((await peer.request())['method'], 'subscribeLogs');
          await peer.response({'ok': true, 'data': true});
          await peer.response({
            'ok': true,
            'event': {'type': 'heartbeat'},
          });
          await peer.response({
            'ok': true,
            'event': {'type': 'heartbeat'},
          }, fakeSequence: 2);
        },
      );
    },
  );

  test(
    'cancellation closes a silent log socket without waiting for a heartbeat',
    () async {
      final ackSent = Completer<void>();
      await _withPeer(
        (client) async {
          final subscription = client.subscribeLogs().listen((_) {});
          await ackSent.future;
          await subscription.cancel().timeout(const Duration(seconds: 1));
        },
        (peer) async {
          await peer.hello();
          await peer.request();
          await peer.response({'ok': true, 'data': true});
          ackSent.complete();
          expect(
            await peer.frames.moveNext().timeout(const Duration(seconds: 1)),
            isFalse,
          );
        },
      );
    },
  );

  test(
    'detects EOF before authentication and does not connect without a token',
    () async {
      await _withPeer(
        (client) async {
          await expectLater(
            client.request('status'),
            throwsA(_code('disconnected')),
          );
        },
        (peer) async {
          await peer.read();
        },
      );
      final client = BettboxdClient(
        readToken: () async => null,
        connect: () async => throw StateError('Should not open a socket'),
      );
      await expectLater(client.request('status'), throwsA(_code('unpaired')));
    },
  );
}
