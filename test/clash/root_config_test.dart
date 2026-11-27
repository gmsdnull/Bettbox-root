import 'dart:convert';
import 'dart:io';

import 'package:bett_box/clash/root_client.dart';
import 'package:bett_box/clash/root_config.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;

void main() {
  late Directory home;
  late Directory profiles;
  late Directory cache;

  setUp(() async {
    home = await Directory.systemTemp.createTemp('bettbox-root-config-');
    addTearDown(() => home.delete(recursive: true));
    profiles = await Directory(p.join(home.path, 'profiles')).create();
    cache = await Directory(p.join(profiles.path, 'providers', '123'))
        .create(recursive: true);
  });

  Future<({String yaml, Map<String, String> files})> prepare(
    Map<String, Object?> config,
  ) => prepareRootConfig(
    jsonEncode(config),
    profileDir: profiles.path,
    profileCache: cache.path,
    appHome: home.path,
    appTemp: p.join(home.path, 'tmp'),
  );

  test(
    'uploads only local file provider contents and removes private paths',
    () async {
      final local = await File(p.join(cache.path, 'nodes.yaml'))
          .writeAsString('proxies: []');
      final result = await prepare({
        'external-controller-unix': p.join(home.path, 'local.sock'),
        'tun': {'enable': true},
        'proxy-providers': {
          'local': {'type': 'file', 'path': local.path},
          'remote': {
            'type': 'http',
            'url': 'https://example.test/nodes',
            'path': p.join(cache.path, 'remote'),
          },
        },
        'rule-providers': {
          'geo': {
            'type': 'file',
            'format': 'mrs',
            'path-in-bundle': 'geo/top.mrs',
            'path': p.join(home.path, 'rule'),
          },
        },
      });
      final config = jsonDecode(result.yaml) as Map<String, Object?>;
      expect(result.yaml, isNot(contains(home.path)));
      expect(config['tun'], {'enable': false});
      expect(config, isNot(contains('external-controller-unix')));
      final providers = config['proxy-providers'] as Map;
      final path = (providers['local'] as Map)['path'] as String;
      expect(path, startsWith('providers/'));
      expect(utf8.decode(base64Decode(result.files[path]!)), 'proxies: []');
      expect(providers['remote'], isNot(contains('path')));
      expect(result.files.length, 1);
    },
  );

  test('rejects file providers outside the profile directory', () async {
    final outside = await File(p.join(home.path, 'private'))
        .writeAsString('private');
    await expectLater(
      prepare({
        'proxy-providers': {
          'private': {'type': 'file', 'path': outside.path},
        },
      }),
      throwsA(
        isA<RootControlException>().having(
          (e) => e.code,
          'code',
          'unsupported_file_provider',
        ),
      ),
    );
  });

  test('rejects over-limit provider data before base64 transfer', () async {
    final oversized = File(p.join(cache.path, 'big.mrs'));
    final handle = await oversized.open(mode: FileMode.write);
    await handle.truncate(rootMaxYamlLength + 1);
    await handle.close();
    await expectLater(
      prepare({
        'rule-providers': {
          'big': {'type': 'file', 'path': oversized.path},
        },
      }),
      throwsA(
        isA<RootControlException>().having(
          (e) => e.code,
          'code',
          'config_too_large',
        ),
      ),
    );
  });
}
