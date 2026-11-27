import 'package:bett_box/clash/root_backend.dart';
import 'package:bett_box/enum/enum.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'config.dart';

final androidRootSelectedProvider = Provider<bool>((ref) {
  final selected = androidBackend.isRoot;
  void changed() {
    if (selected != androidBackend.isRoot) ref.invalidateSelf();
  }

  androidBackend.addListener(changed);
  ref.onDispose(() => androidBackend.removeListener(changed));
  return selected;
});

final rootStatusProvider = Provider<RootStatus?>((ref) {
  if (!ref.watch(androidRootSelectedProvider)) return null;
  final status = androidBackend.status;
  void changed() {
    final next = androidBackend.status;
    if (!identical(status, next) && !(next?.sameAs(status) ?? false)) {
      ref.invalidateSelf();
    }
  }

  androidBackend.addListener(changed);
  ref.onDispose(() => androidBackend.removeListener(changed));
  return status;
});

final rootCapabilitiesProvider = Provider<Set<String>>((ref) {
  if (!ref.watch(androidRootSelectedProvider)) return const {};
  final capabilities = androidBackend.hello?.capabilities;
  void changed() {
    if (!identical(capabilities, androidBackend.hello?.capabilities)) {
      ref.invalidateSelf();
    }
  }

  androidBackend.addListener(changed);
  ref.onDispose(() => androidBackend.removeListener(changed));
  return capabilities ?? const {};
});

/// Display the daemon's outbound mode without mutating the saved VPN defaults.
final activeOutboundModeProvider = Provider<Mode>((ref) {
  if (ref.watch(androidRootSelectedProvider)) {
    final name = ref.watch(rootStatusProvider.select((status) => status?.mode));
    return Mode.values.firstWhere(
      (mode) => mode.name == name,
      orElse: () => Mode.rule,
    );
  }
  return ref.watch(patchClashConfigProvider.select((config) => config.mode));
});
