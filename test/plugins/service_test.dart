import 'package:bett_box/plugins/service.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel('service');
  final messenger =
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;

  tearDown(() => messenger.setMockMethodCallHandler(channel, null));

  test('cold-start native gate blocks Root and backend transitions', () async {
    messenger.setMockMethodCallHandler(channel, (call) async {
      expect(call.method, 'isVpnBlocked');
      return true;
    });
    expect(await Service().isVpnBlocked(), isTrue);
  });

  test('cold-start native gate permits an explicitly selected VPN', () async {
    messenger.setMockMethodCallHandler(channel, (call) async {
      expect(call.method, 'isVpnBlocked');
      return false;
    });
    expect(await Service().isVpnBlocked(), isFalse);
  });

  test('cold-start native gate fails closed without a result', () async {
    messenger.setMockMethodCallHandler(channel, (_) async => null);
    expect(await Service().isVpnBlocked(), isTrue);
  });
}
