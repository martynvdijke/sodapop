import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'cast_models.dart';

const String castMethodChannelName = 'xyz.vandijke.sodapop.cast';
const String castEventChannelName = 'xyz.vandijke.sodapop.cast/events';

class CastException implements Exception {
  CastException(this.message);

  final String message;

  @override
  String toString() => message;
}

/// Platform boundary for Cast discovery, session control and media loading.
/// Tests substitute a fake implementation; production uses the method/event
/// channels bridged by CastBridge.kt.
abstract class CastPlatform {
  Future<bool> isAvailable();

  Future<void> startDiscovery();

  Future<void> stopDiscovery();

  Future<void> selectDevice(String id);

  Future<void> disconnect();

  Future<void> loadMedia(CastMediaRequest request);

  Stream<List<CastDevice>> get devices;

  Stream<CastSessionState> get session;

  Stream<CastMediaStatus> get mediaStatus;

  Stream<String> get errors;
}

class MethodChannelCastPlatform implements CastPlatform {
  MethodChannelCastPlatform({
    MethodChannel? methodChannel,
    EventChannel? eventChannel,
  }) : _methods = methodChannel ?? const MethodChannel(castMethodChannelName),
       _events = eventChannel ?? const EventChannel(castEventChannelName);

  final MethodChannel _methods;
  final EventChannel _events;

  late final Stream<Map<String, dynamic>> _eventStream = _events
      .receiveBroadcastStream()
      .map(
        (event) =>
            Map<String, dynamic>.from((event as Map).cast<dynamic, dynamic>()),
      )
      .handleError((Object _) {});

  @override
  Future<bool> isAvailable() async {
    try {
      return await _methods.invokeMethod<bool>('isAvailable') ?? false;
    } on MissingPluginException {
      return false;
    } on PlatformException {
      return false;
    }
  }

  Future<void> _invoke(String method, [Map<String, Object?>? arguments]) async {
    try {
      await _methods.invokeMethod<void>(method, arguments);
    } on MissingPluginException {
      throw CastException('Casting is not available on this device.');
    } on PlatformException catch (error) {
      throw CastException(error.message ?? 'Cast request failed.');
    }
  }

  @override
  Future<void> startDiscovery() => _invoke('startDiscovery');

  @override
  Future<void> stopDiscovery() => _invoke('stopDiscovery');

  @override
  Future<void> selectDevice(String id) => _invoke('selectDevice', {'id': id});

  @override
  Future<void> disconnect() => _invoke('disconnect');

  @override
  Future<void> loadMedia(CastMediaRequest request) =>
      _invoke('loadMedia', request.toMap());

  @override
  Stream<List<CastDevice>> get devices =>
      _eventStream.where((event) => event['type'] == 'devices').map((event) {
        final rows = event['devices'];
        if (rows is! List) return const <CastDevice>[];
        return rows
            .whereType<Map>()
            .map(CastDevice.fromMap)
            .where((device) => device.id.isNotEmpty)
            .toList(growable: false);
      });

  @override
  Stream<CastSessionState> get session => _eventStream
      .where((event) => event['type'] == 'state')
      .map(CastSessionState.fromMap);

  @override
  Stream<CastMediaStatus> get mediaStatus => _eventStream
      .where((event) => event['type'] == 'mediaStatus')
      .map(CastMediaStatus.fromMap);

  @override
  Stream<String> get errors => _eventStream
      .where((event) => event['type'] == 'error')
      .map((event) => '${event['message'] ?? 'Cast failed'}');
}

final castPlatformProvider = Provider<CastPlatform>(
  (ref) => MethodChannelCastPlatform(),
);

final castControllerProvider = NotifierProvider<CastController, CastState>(
  CastController.new,
);

/// App-level Cast coordinator. It owns the discovered device list, the current
/// session, and the media to load when a connection comes up. Reloads are
/// guarded by a sequence token so stale async completions are discarded.
class CastController extends Notifier<CastState> {
  CastPlatform get _platform => ref.read(castPlatformProvider);

  bool _initialized = false;
  int _loadSeq = 0;
  int _errorSeq = 0;

  @override
  CastState build() {
    _initialized = false;
    _loadSeq = 0;
    _errorSeq = 0;
    final subscriptions = <StreamSubscription<dynamic>>[];
    final platform = ref.watch(castPlatformProvider);
    subscriptions.add(
      platform.devices.listen((devices) {
        state = state.copyWith(devices: devices);
      }),
    );
    subscriptions.add(platform.session.listen(_onSession));
    subscriptions.add(
      platform.mediaStatus.listen((status) {
        state = state.copyWith(mediaStatus: status);
      }),
    );
    subscriptions.add(
      platform.errors.listen((message) {
        _pushError(message);
      }),
    );
    ref.onDispose(() {
      for (final subscription in subscriptions) {
        unawaited(subscription.cancel());
      }
    });
    return const CastState();
  }

  Future<void> init() async {
    if (_initialized) return;
    _initialized = true;
    try {
      final available = await _platform.isAvailable();
      state = state.copyWith(available: available, initialized: true);
    } catch (_) {
      state = state.copyWith(available: false, initialized: true);
    }
  }

  Future<void> startDiscovery() async {
    if (!state.available) return;
    if (state.devices.isNotEmpty) {
      state = state.copyWith(devices: const []);
    }
    try {
      await _platform.startDiscovery();
    } catch (error) {
      _pushError(_describe(error));
    }
  }

  Future<void> stopDiscovery() async {
    try {
      await _platform.stopDiscovery();
    } catch (_) {
      // Discovery teardown is best effort when a sheet or route closes.
    }
  }

  Future<void> selectDevice(CastDevice device) async {
    await stopDiscovery();
    state = state.copyWith(
      session: CastSessionState(
        status: CastSessionStatus.connecting,
        deviceName: device.name,
      ),
    );
    try {
      await _platform.selectDevice(device.id);
    } catch (error) {
      final message = _describe(error);
      state = state.copyWith(
        session: CastSessionState(
          status: CastSessionStatus.failed,
          deviceName: device.name,
          error: message,
        ),
      );
      _pushError(message);
    }
  }

  Future<void> disconnect() async {
    _loadSeq += 1;
    try {
      await _platform.disconnect();
      state = state.copyWith(
        session: const CastSessionState(),
        mediaStatus: null,
      );
    } catch (error) {
      _pushError(_describe(error));
    }
  }

  /// Selects the item to cast. While connected the new item loads immediately;
  /// while disconnected it is held until a connection is established.
  Future<void> setMedia(CastMediaRequest? request) async {
    if (request == null) {
      _loadSeq += 1;
      state = state.copyWith(clearMedia: true);
      return;
    }
    _loadSeq += 1;
    state = state.copyWith(media: request);
    if (state.session.isConnected) {
      await _load(request);
    }
  }

  void _onSession(CastSessionState next) {
    final previous = state.session;
    state = state.copyWith(session: next);
    if (next.status == CastSessionStatus.failed &&
        next.error != null &&
        next.error!.isNotEmpty) {
      _pushError(next.error!);
      return;
    }
    if (next.isConnected && !previous.isConnected) {
      final media = state.media;
      if (media != null) {
        unawaited(_load(media));
      }
    }
  }

  Future<void> _load(CastMediaRequest request) async {
    final seq = ++_loadSeq;
    try {
      await _platform.loadMedia(request);
    } catch (error) {
      if (seq != _loadSeq) return;
      _pushError(_describe(error));
    }
  }

  void _pushError(String message) {
    _errorSeq += 1;
    state = state.copyWith(error: message, errorSeq: _errorSeq);
  }

  String _describe(Object error) {
    if (error is CastException) return error.message;
    if (error is PlatformException) {
      return error.message ?? 'Cast request failed.';
    }
    if (error is MissingPluginException) {
      return 'Casting is not available on this device.';
    }
    return error.toString();
  }
}
