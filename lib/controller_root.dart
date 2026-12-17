part of 'controller.dart';

extension AndroidRootAppController on AppController {
  void _observeAndroidBackend() {
    if (!system.isAndroid) return;
    if (!_observingRoot) {
      _observingRoot = true;
      androidBackend.addListener(_syncRootRuntime);
    }
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    androidBackend.setForeground(
      (lifecycle == null ||
              lifecycle == AppLifecycleState.resumed ||
              lifecycle == AppLifecycleState.inactive) &&
          !globalState.isExiting,
    );
    _syncRootRuntime();
  }

  void detachAndroidBackend() {
    if (_observingRoot) {
      androidBackend.removeListener(_syncRootRuntime);
      _observingRoot = false;
    }
    _unregisterVpnEvents();
    androidBackend.setForeground(false);
  }

  void _registerVpnEvents() {
    final native = vpn_service.service;
    if (native == null || _vpnEventCallback != null) return;
    _vpnEventSource = native;
    _vpnEventCallback = (method, arguments) async {
      if (androidBackend.isRoot || androidBackend.switching) return;
      if (method == 'log') {
        final data = arguments as Map? ?? const {};
        final message = '${data['message'] ?? ''}';
        if (data['level'] == 'error') {
          commonPrint.error(message, module: 'VPN');
        } else {
          commonPrint.warn(message, module: 'VPN');
        }
      } else if (method == 'vpnStartFailed') {
        globalState.showNotifier('Failed, Please try again later');
        await updateStatus(false);
      } else if (method == 'runStateChanged') {
        if (arguments == 'STOP' && globalState.isStart) {
          await updateStatus(false);
        } else if (arguments == 'START' && !globalState.isStart) {
          await globalState.syncVpnState();
        }
      } else if (method == 'screenStateChanged') {
        await globalState.handleScreenStateChanged(arguments as bool? ?? true);
      }
    };
    native.addNativeEventCallback(_vpnEventCallback!);
  }

  void _unregisterVpnEvents() {
    if (_vpnEventCallback case final callback?) {
      _vpnEventSource?.removeNativeEventCallback(callback);
      _vpnEventCallback = null;
      _vpnEventSource = null;
    }
  }

  void _syncRootRuntime() {
    if (!androidBackend.isRoot || globalState.isExiting) return;
    final status = androidBackend.status;
    final old = _observedRootStatus;
    if (identical(status, old) || (status?.sameAs(old) ?? false)) return;
    _observedRootStatus = status;
    if (status != null) {
      _ref.read(isSmartStoppedProvider.notifier).set(status.smartStopped);
    }
    final start = status?.isRunning == true
        ? DateTime.fromMillisecondsSinceEpoch(status!.runningSince)
        : null;
    final previousStart = globalState.startTime;
    globalState.startTime = start;
    if (start != previousStart) {
      if (start == null) {
        _ref.read(runTimeProvider.notifier).value = null;
        _ref.read(trafficsProvider.notifier).clear();
        _ref.read(totalTrafficProvider.notifier).value = Traffic();
        globalState.stopUpdateTasks();
      } else {
        unawaited(updateRunTime());
        if (!globalState.backgroundMode.value) {
          unawaited(
            globalState.startUpdateTasks([updateRunTime, updateTraffic]),
          );
        }
      }
      addCheckIpNumDebounce();
    }
    if (status == null ||
        old?.instanceId != status.instanceId ||
        old?.revision != status.revision) {
      _invalidateCoreReads();
      _ref.read(groupsProvider.notifier).value = [];
      _ref.read(providersProvider.notifier).value = [];
    }
    if (status != null && status.revision > 0) {
      updateGroupsDebounce();
      unawaited(updateProviders().catchError((Object _) {}));
    }
    if (status != null && old?.instanceId != status.instanceId) {
      unawaited(syncRootPresentationState().catchError((Object _) {}));
      unawaited(
        syncRootServiceSettings().catchError((Object error) {
          commonPrint.warn('Root settings sync failed: $error');
        }),
      );
    }
    unawaited(_syncRootNotification(status));
  }

  Future<void> _syncRootNotification(RootStatus? status) async {
    if (status == null) return;
    final smartStopped = status.smartStopped;
    try {
      final props = _ref.read(vpnSettingProvider);
      await vpn_service.rootNotificationService?.setRootRuntimeState(
        active: status.isRunning || status.desiredRunning,
        profileName: status.profileName.isEmpty
            ? 'Bettbox'
            : status.profileName,
        smartStopped: smartStopped,
        highPriorityNotification: props.highPriorityNotification,
        networkSpeedNotification: props.networkSpeedNotification,
      );
    } catch (error) {
      commonPrint.warn('Root notification update failed: $error');
    }
  }

  Future<void> syncRootServiceSettings() async {
    if (!androidBackend.isRoot ||
        androidBackend.switching ||
        androidBackend.status == null ||
        !_ref.read(initProvider)) {
      return;
    }
    final props = _ref.read(vpnSettingProvider);
    await androidBackend.mutate(() async {
      if (androidBackend.supports('setRuntimePolicy')) {
        await androidBackend.command(
          'setRuntimePolicy',
          data: {
            'smartAutoStop': props.smartAutoStop,
            'smartAutoStopNetworks': props.smartAutoStopNetworks,
            'dozeSuspend': props.dozeSuspend,
          },
        );
      } else if (props.smartAutoStop || props.dozeSuspend) {
        throw const RootControlException(
          'update_required',
          '请先更新 Root 服务，再使用智能停止和 Doze 暂停。',
        );
      }
      await _syncRootNotification(androidBackend.status);
    });
  }

  Future<void> selectAndroidBackend(AndroidBackendMode target) =>
      _coreLifecycleLock.synchronized(() async {
        if (!system.isAndroid || target == androidBackend.mode) return;
        final native = vpn_service.service;
        final running =
            (await native?.getStatus() ?? false) ||
            (await native?.isSmartStopped() ?? false);
        await androidBackend.select(
          target,
          vpnWasRunning: running,
          shutdownVpn: () async {
            await ClashLib.shutdownForBackendSwitch();
            _unregisterVpnEvents();
            final prefs = await preferences.sharedPreferencesCompleter.future;
            await prefs?.setBool('is_vpn_running', false);
            await prefs?.remove(restartAutoStartKey);
            _clearBackendViews();
          },
          prepareVpn: (restoreRunning) async {
            _registerVpnEvents();
            final connected = await clashCore.preload().timeout(
              const Duration(seconds: 12),
            );
            if (!connected) throw StateError('VPN core IPC unavailable');
            await _initCore();
            clashCore.setForeground(!globalState.backgroundMode.value);
            if (!await clashCore.isInit) {
              throw StateError('VPN core did not initialize');
            }
            if (restoreRunning &&
                (await vpn_service.service?.getStatus() ?? false)) {
              return;
            }
            _clearBackendViews();
            await _setupCoreConfig();
            if (restoreRunning) await _fastStart();
          },
        );
        if (androidBackend.isRoot) {
          _syncRootRuntime();
          await syncRootServiceSettings();
        } else {
          updateGroupsDebounce();
          unawaited(updateProviders().catchError((Object _) {}));
        }
      });

  void _clearBackendViews() {
    debouncer.cancel(FunctionTag.setupClashConfig);
    debouncer.cancel(FunctionTag.updateClashConfig);
    debouncer.cancel(FunctionTag.applyProfile);
    debouncer.cancel(FunctionTag.changeProxy);
    _expandedUpdateTimer?.cancel();
    _expandedUpdateTimer = null;
    _invalidateCoreReads();
    _cancelDelayTests();
    _observedRootStatus = null;
    _loadedProfileId = null;
    lastProfileModified = null;
    globalState.startTime = null;
    globalState.stopUpdateTasks();
    _ref.read(runTimeProvider.notifier).value = null;
    _ref.read(isSmartStoppedProvider.notifier).set(false);
    _ref.read(groupsProvider.notifier).value = [];
    _ref.read(providersProvider.notifier).value = [];
    _ref.read(trafficsProvider.notifier).clear();
    _ref.read(totalTrafficProvider.notifier).value = Traffic();
    _ref.read(logsProvider.notifier).clearCoreLogs();
    _ref.read(requestsProvider.notifier).value = FixedList(maxLength);
  }

  Future<void> syncRootPresentationState() async {
    if (!androidBackend.isRoot ||
        androidBackend.status == null ||
        !_ref.read(initProvider)) {
      return;
    }
    await clashCore.setState(_ref.read(coreStateProvider));
  }

  Future<void> syncRootAccessControl(AccessControl access) =>
      _coreLifecycleLock.synchronized(
        () => androidBackend.mutate(() async {
          if (!androidBackend.supports('getNetworkOptions') ||
              !androidBackend.supports('setNetworkOptions')) {
            throw const RootControlException(
              'update_required',
              '请先更新 Root 服务，再使用应用访问控制。',
            );
          }
          final options = await androidBackend.rpc('getNetworkOptions');
          if (options is! Map<String, Object?>) {
            throw const RootControlException('protocol_error', 'Root 网络设置无效。');
          }
          await androidBackend.rpc(
            'setNetworkOptions',
            data: {
              ...options,
              'accessControl': {
                'enable': access.enable,
                'mode': access.mode.name,
                'acceptList': access.acceptList,
                'rejectList': access.rejectList,
              },
            },
            timeout: const Duration(seconds: 45),
          );
          await androidBackend.requireStatus();
        }),
      );

  Future<bool> _setupRootConfigFromApp({bool onlyCurrent = false}) async {
    final profile = _ref.read(currentProfileProvider);
    if (profile == null) return false;
    return androidBackend.mutate(() async {
      final previous = await androidBackend.requireStatus();
      if (onlyCurrent &&
          previous.profileId.isNotEmpty &&
          previous.profileId != profile.id) {
        return false;
      }
      await _applyRootConfig(previous);
      _ref.read(delayDataSourceProvider.notifier).clear();
      await _updateRootGroups();
      await updateProviders();
      return true;
    });
  }

  Future<void> _restartRootCore({bool setupConfig = true}) =>
      androidBackend.mutate(() async {
        final previous = await androidBackend.requireStatus();
        final wasRunning = previous.isRunning;
        final keepAutomaticPause =
            previous.smartStopped && previous.desiredRunning;
        _invalidateCoreReads();
        _cancelDelayTests();
        try {
          if (!keepAutomaticPause && previous.needsStop) {
            await androidBackend.command('stop');
          }
          if (setupConfig && _ref.read(currentProfileProvider) != null) {
            await _applyRootConfig(await androidBackend.requireStatus());
          }
          if (wasRunning) await androidBackend.command('start');
        } catch (_) {
          if (wasRunning && androidBackend.status?.isRunning != true) {
            try {
              await androidBackend.command('start');
            } catch (_) {}
          }
          rethrow;
        }
        await _updateRootGroups();
        await updateProviders();
      });

  Future<void> _handleRootProfileChange({required bool hardRestart}) async {
    final previousProfile = androidBackend.status?.profileId;
    try {
      if (hardRestart) {
        await _restartRootCore();
      } else {
        await _applyProfile();
      }
      await clashCore.closeConnections();
      await clashCore.flushFakeIP();
      await clashCore.flushDnsCache();
      _ref.read(logsProvider.notifier).clearCoreLogs();
      _ref.read(requestsProvider.notifier).value = FixedList(maxLength);
      globalState.computeHeightMapCache = {};
      addCheckIpNumDebounce();
    } catch (error) {
      if (previousProfile != null &&
          _ref.read(profilesProvider).getProfile(previousProfile) != null) {
        _ref.read(currentProfileIdProvider.notifier).value = previousProfile;
      }
      globalState.showNotifier(error.toString());
      rethrow;
    }
  }

  Future<void> applyRootProfile() => _coreLifecycleLock.synchronized(
    () => androidBackend.mutate(() async {
      await _applyRootConfig(await androidBackend.requireStatus());
    }),
  );

  Future<void> setRootRunning(bool run) => _coreLifecycleLock.synchronized(
    () => androidBackend.mutate(() async {
      var status = await androidBackend.requireStatus();
      if (run) {
        if (status.isRunning) return;
        final profile = _ref.read(currentProfileProvider);
        if (profile != null &&
            (status.revision == 0 ||
                status.profileId != profile.id ||
                await _checkIfNeedReapply())) {
          status = await _applyRootConfig(status);
        }
        if (!status.isRunning) {
          final started = await androidBackend.command('start');
          if (!started.isRunning &&
              !(started.desiredRunning && started.smartStopped)) {
            throw RootControlException(
              started.errorCode.isEmpty ? 'not_running' : started.errorCode,
              started.lastError.isEmpty ? 'Root 内核未能启动。' : started.lastError,
            );
          }
        }
      } else if (status.needsStop) {
        await androidBackend.command('stop');
        if ((await androidBackend.requireStatus()).needsStop) {
          throw const RootControlException(
            'root_not_stopped',
            'Root 后台服务未能停止。',
          );
        }
      }
    }),
  );

  Future<RootStatus> _applyRootConfig(RootStatus previous) async {
    if (!androidBackend.supports('applyConfig')) {
      throw unsupportedRootOperation('applyConfig');
    }
    if (!androidBackend.supports('validateConfig')) {
      throw unsupportedRootOperation('validateConfig');
    }
    final profile = _ref.read(currentProfileProvider);
    if (profile == null) {
      throw const RootControlException('no_profile', '请先选择要应用到 Root 服务的配置。');
    }
    if (!await profile.check()) await profile.checkAndUpdate();
    var patch = _ref.read(patchClashConfigProvider).copyWith.tun(enable: false);
    if (previous.profileId == profile.id) {
      final mode = Mode.values.firstWhereOrNull(
        (mode) => mode.name == previous.mode,
      );
      if (mode != null) patch = patch.copyWith(mode: mode);
    }
    final params = await globalState.buildSetupParams(
      patchConfig: patch,
      profile: profile,
    );
    final runtimeYaml = await clashCore.getRuntimeConfig(params);
    final config = await prepareRootConfig(
      runtimeYaml,
      profileDir: await appPath.profilesPath,
      profileCache: await appPath.getProvidersDirPath(profile.id),
      appHome: await appPath.homeDirPath,
      appTemp: await appPath.tempPath,
    );
    final selected = previous.profileId == profile.id
        ? {...params.selectedMap, ...previous.selected}
        : params.selectedMap;
    final payload = {
      'yaml': config.yaml,
      'profileId': profile.id,
      'profileName': profile.label,
      'selected': selected,
      'expectedRevision': previous.revision,
      if (config.files.isNotEmpty) 'files': config.files,
    };
    final validated = await androidBackend.rpc(
      'validateConfig',
      data: payload,
      timeout: const Duration(seconds: 90),
    );
    if (validated == false) {
      throw const RootControlException('invalid_config', 'Root 后台服务拒绝了该配置。');
    }
    final live = await androidBackend.requireStatus();
    if (live.instanceId != previous.instanceId ||
        live.revision != previous.revision) {
      throw const RootControlException(
        'revision_conflict',
        'Root 配置已更改，请刷新后重试。',
      );
    }
    final applied = await androidBackend.command('applyConfig', data: payload);
    _loadedProfileId = profile.id;
    lastProfileModified = await profile.profileLastModified;
    _setupGeneration = _coreGeneration;
    await syncRootPresentationState();
    return applied;
  }

  Future<void> _changeRootMode(Mode mode) async {
    try {
      await _coreLifecycleLock.synchronized(
        () => androidBackend.mutate(() async {
          final before = await androidBackend.requireStatus();
          if (before.mode == mode.name) return;
          await androidBackend.command('setMode', data: mode.name);
          updateGroupsDebounce();
          addCheckIpNumDebounce();
        }),
      );
    } catch (error) {
      globalState.showNotifier(error.toString());
    }
  }

  Future<void> _changeRootProxy(String group, String proxy) async {
    try {
      await _coreLifecycleLock.synchronized(
        () => androidBackend.mutate(() async {
          final message = await clashCore.changeProxy(
            ChangeProxyParams(groupName: group, proxyName: proxy),
          );
          if (message.isNotEmpty) {
            throw RootControlException('proxy_error', message);
          }
          await androidBackend.requireStatus();
          await _updateRootGroups();
          if (_ref.read(vpnSettingProvider).quickResponse &&
              clashCore.supportsAction(ActionMethod.closeGroupConnections)) {
            await clashCore.closeGroupConnections(group);
          }
          // Root updates its selected map in the daemon, not in the app profile.
          // Force the explicit user action through the detection path after the
          // fresh group snapshot is visible, even if the old and new keys race.
          detectionState.startCheck(
            immediate: true,
            showLoading: true,
            force: true,
          );
        }),
      );
    } catch (error) {
      globalState.showNotifier(error.toString());
    }
  }

  Future<void> _updateRootGroups() async {
    if ((androidBackend.status?.revision ?? 0) == 0 ||
        !clashCore.supportsAction(ActionMethod.getProxies)) {
      return;
    }
    final generation = _coreGeneration;
    try {
      final groups = await clashCore.getProxiesGroups();
      if (generation != _coreGeneration || !androidBackend.isRoot) return;
      applyListIconStyle(groups);
      if (!listEquals(_ref.read(groupsProvider), groups)) {
        _ref.read(groupsProvider.notifier).value = groups;
      }
    } catch (_) {
      // Keep the last result until the authenticated status poll says it is stale.
    }
  }
}
