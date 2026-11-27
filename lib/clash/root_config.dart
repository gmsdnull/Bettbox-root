import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:path/path.dart' as p;
import 'package:yaml/yaml.dart';

import 'root_client.dart';

// Leave room for both JSON encodings, HMAC/envelope and the profile metadata.
const _maxFilesBytes = 4 * 1024 * 1024;
const _maxFiles = 48;

/// Translates local file providers into owned daemon-relative files. HTTP
/// provider cache paths are omitted; the daemon constructs its own paths.
Future<({String yaml, Map<String, String> files})> prepareRootConfig(
  String runtimeYaml, {
  required String profileDir,
  required String profileCache,
  required String appHome,
  required String appTemp,
}) async {
  if (utf8.encode(runtimeYaml).length > rootMaxYamlLength) throw _tooLarge;
  Object? document;
  try {
    document = loadYaml(runtimeYaml);
  } on YamlException {
    throw const RootControlException(
      'invalid_config',
      'Could not parse the selected runtime configuration.',
    );
  }
  if (document is! Map || document.isEmpty) {
    throw const RootControlException(
      'invalid_config',
      'The selected runtime configuration is empty.',
    );
  }

  final config = Map<String, Object?>.from(document);
  for (final name in const [
    'external-controller',
    'external-controller-tls',
    'external-controller-unix',
    'external-controller-pipe',
    'external-ui',
    'external-ui-url',
    'external-ui-name',
    'external-controller-cors',
    'secret',
  ]) {
    config.remove(name);
  }
  config['tun'] = {'enable': false};

  final files = <String, String>{};
  final uploaded = <String, String>{};
  var length = 0;
  final allowed = <String>[];
  for (final directory in [profileDir, profileCache]) {
    try {
      final real = await Directory(directory).resolveSymbolicLinks();
      final home = await Directory(appHome).resolveSymbolicLinks();
      if (p.isWithin(home, real)) allowed.add(real);
    } on FileSystemException {
      // It is normal for a profile not to have a provider cache yet.
    }
  }
  final bundlePath = RegExp(r'^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$');
  for (final section in ['proxy-providers', 'rule-providers']) {
    final providers = config[section];
    if (providers is! Map) continue;
    final rewritten = <String, Object?>{};
    for (final entry in providers.entries) {
      final name = entry.key as String;
      if (entry.value is! Map) {
        rewritten[name] = entry.value;
        continue;
      }
      final provider = Map<String, Object?>.from(entry.value as Map);
      rewritten[name] = provider;
      if (provider['type'] != 'file') {
        provider.remove('path');
        continue;
      }
      final inBundle = provider['path-in-bundle'];
      if (section == 'rule-providers' &&
          inBundle is String &&
          bundlePath.hasMatch(inBundle) &&
          !inBundle.split('/').any((part) => part == '.' || part == '..')) {
        provider['path'] =
            'providers/bundle-${sha256.convert(utf8.encode(inBundle))}.mrs';
        continue;
      }
      final filePath = provider['path'];
      if (filePath is! String || filePath.isEmpty) {
        throw _unavailableProvider(name);
      }
      final candidates = p.isAbsolute(filePath)
          ? [filePath]
          : [
              for (final base in [profileCache, profileDir, appHome])
                p.join(base, filePath),
            ];
      String? resolved;
      for (final candidate in candidates) {
        if (!allowed.any((dir) => p.isWithin(dir, p.normalize(candidate))) &&
            !p.isWithin(profileDir, p.normalize(candidate)) &&
            !p.isWithin(profileCache, p.normalize(candidate))) {
          continue;
        }
        try {
          final real = await File(candidate).resolveSymbolicLinks();
          if (allowed.any((dir) => p.isWithin(dir, real)) &&
              await FileSystemEntity.type(real, followLinks: false) ==
                  FileSystemEntityType.file) {
            resolved = real;
            break;
          }
        } on FileSystemException {
          // Try the other allowed App profile/cache locations.
        }
      }
      if (resolved == null) throw _unavailableProvider(name);
      if (uploaded[resolved] case final target?) {
        provider['path'] = target;
        continue;
      }
      if (files.length >= _maxFiles) throw _tooLarge;
      final file = File(resolved);
      final remaining = _maxFilesBytes - length;
      final handle = await file.open();
      try {
        final size = await handle.length();
        if (size == 0) throw _unavailableProvider(name);
        if (size > remaining) throw _tooLarge;
        final bytes = await handle.read(size + 1);
        if (bytes.length > remaining || bytes.length != size) throw _tooLarge;
        length += bytes.length;
        final target = 'providers/file-${sha256.convert(bytes)}';
        provider['path'] = target;
        uploaded[resolved] = target;
        files[target] = base64Encode(bytes);
      } finally {
        await handle.close();
      }
    }
    config[section] = rewritten;
  }

  // JSON is a valid YAML document and preserves the values after path rewrites.
  final sink = _BoundedConfigSink();
  final encoder = JsonUtf8Encoder().startChunkedConversion(sink);
  try {
    encoder.add(config);
    encoder.close();
  } on JsonUnsupportedObjectError {
    throw const RootControlException(
      'invalid_config',
      'A configuration field cannot be migrated to Root.',
    );
  }
  final yaml = utf8.decode(sink.bytes.takeBytes());
  if (utf8.encode(yaml).length > rootMaxYamlLength) throw _tooLarge;
  if ([
        appHome,
        appTemp,
      ].any((dir) => dir.isNotEmpty && yaml.contains(p.normalize(dir))) ||
      RegExp(r'/data/(user(?:_de)?/\d+|data)/').hasMatch(yaml)) {
    throw const RootControlException(
      'private_path',
      'The configuration contains an app-private path that Root cannot import.',
    );
  }
  return (yaml: yaml, files: files);
}

RootControlException _unavailableProvider(String name) => RootControlException(
  'unsupported_file_provider',
  'File provider “$name” is missing from the app profile/cache or outside it. '
      'Use an HTTP/inline provider or place the file in the app profile directory.',
);

const _tooLarge = RootControlException(
  'config_too_large',
  'Root accepts up to 4 MiB of YAML and 4 MiB of provider files.',
);

class _BoundedConfigSink extends ByteConversionSink {
  final bytes = BytesBuilder();

  @override
  void add(List<int> chunk) {
    if (bytes.length + chunk.length > rootMaxYamlLength) throw _tooLarge;
    bytes.add(chunk);
  }

  @override
  void close() {}
}
