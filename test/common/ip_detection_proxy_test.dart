import 'package:bett_box/common/request.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('Root IP detection bypasses the VPN mixed-port override', () {
    expect(ipDetectionProxyOverride(rootMode: true), 'DIRECT');
  });

  test('VPN IP detection retains the default proxy override', () {
    expect(ipDetectionProxyOverride(rootMode: false), isNull);
  });

  for (final rootMode in [false, true]) {
    test('An explicit IP detection proxy takes priority (root: $rootMode)', () {
      const proxy = 'PROXY 127.0.0.1:18000';
      expect(
        ipDetectionProxyOverride(rootMode: rootMode, explicitProxy: proxy),
        proxy,
      );
    });
  }
}
