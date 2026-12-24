import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:sodapop/core/cast/cast_button.dart';
import 'package:sodapop/core/cast/cast_models.dart';
import 'package:sodapop/core/cast/cast_service.dart';
import 'package:sodapop/src/api/api_client.dart';
import 'package:sodapop/src/api/models.dart';
import 'package:sodapop/src/auth/auth_controller.dart';
import 'package:sodapop/src/screens/checkin_detail_screen.dart';
import 'package:sodapop/src/theme/soda_theme.dart';

class _FakeCastPlatform implements CastPlatform {
  _FakeCastPlatform({this.available = true});

  bool available;
  bool manualLoads = false;
  int discoveryStarts = 0;
  int discoveryStops = 0;
  final List<String> selected = [];
  int disconnects = 0;
  final List<CastMediaRequest> loads = [];
  final List<Completer<void>> pendingLoads = [];

  final _devices = StreamController<List<CastDevice>>.broadcast();
  final _session = StreamController<CastSessionState>.broadcast();
  final _media = StreamController<CastMediaStatus>.broadcast();
  final _errors = StreamController<String>.broadcast();

  void emitDevices(List<CastDevice> devices) => _devices.add(devices);
  void emitSession(CastSessionState session) => _session.add(session);
  void emitMedia(CastMediaStatus status) => _media.add(status);
  void emitError(String message) => _errors.add(message);

  Future<void> dispose() async {
    await _devices.close();
    await _session.close();
    await _media.close();
    await _errors.close();
  }

  @override
  Future<bool> isAvailable() async => available;

  @override
  Future<void> startDiscovery() async {
    discoveryStarts += 1;
  }

  @override
  Future<void> stopDiscovery() async {
    discoveryStops += 1;
  }

  @override
  Future<void> selectDevice(String id) async {
    selected.add(id);
  }

  @override
  Future<void> disconnect() async {
    disconnects += 1;
  }

  @override
  Future<void> loadMedia(CastMediaRequest request) {
    loads.add(request);
    if (!manualLoads) return Future<void>.value();
    final completer = Completer<void>();
    pendingLoads.add(completer);
    return completer.future;
  }

  @override
  Stream<List<CastDevice>> get devices => _devices.stream;

  @override
  Stream<CastSessionState> get session => _session.stream;

  @override
  Stream<CastMediaStatus> get mediaStatus => _media.stream;

  @override
  Stream<String> get errors => _errors.stream;
}

const _mediaA = CastMediaRequest(
  url: 'https://soda.test/api/v1/cast/media/a',
  contentType: 'image/jpeg',
  title: 'Cola A',
);

const _mediaB = CastMediaRequest(
  url: 'https://soda.test/api/v1/cast/media/b',
  contentType: 'video/mp4',
  title: 'Cola B',
  isVideo: true,
);

Widget _host(Widget child, _FakeCastPlatform platform) => ProviderScope(
  overrides: [castPlatformProvider.overrideWithValue(platform)],
  child: MaterialApp(
    theme: sodaTheme(Brightness.light),
    home: Scaffold(
      appBar: AppBar(actions: [child]),
      body: const SizedBox(),
    ),
  ),
);

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('CastController', () {
    test('discovers, connects, loads on connect and disconnects', () async {
      final platform = _FakeCastPlatform();
      addTearDown(platform.dispose);
      final container = ProviderContainer(
        overrides: [castPlatformProvider.overrideWithValue(platform)],
      );
      addTearDown(container.dispose);

      final controller = container.read(castControllerProvider.notifier);
      await controller.init();
      expect(container.read(castControllerProvider).available, isTrue);

      // Pending media selected before connecting stays unloaded until then.
      await controller.setMedia(_mediaA);
      expect(platform.loads, isEmpty);

      await controller.startDiscovery();
      expect(platform.discoveryStarts, 1);
      platform.emitDevices(const [
        CastDevice(id: 'r1', name: 'Living Room TV', description: 'Chromecast'),
      ]);
      await pumpEventQueue();
      expect(container.read(castControllerProvider).devices.single.id, 'r1');

      await controller.selectDevice(
        container.read(castControllerProvider).devices.single,
      );
      expect(platform.selected, ['r1']);
      expect(platform.discoveryStops, 1);
      expect(
        container.read(castControllerProvider).session.status,
        CastSessionStatus.connecting,
      );

      platform.emitSession(
        const CastSessionState(
          status: CastSessionStatus.connected,
          deviceName: 'Living Room TV',
        ),
      );
      await pumpEventQueue();
      expect(
        container.read(castControllerProvider).session.status,
        CastSessionStatus.connected,
      );
      expect(platform.loads, [_mediaA]);

      await controller.disconnect();
      expect(platform.disconnects, 1);
      expect(
        container.read(castControllerProvider).session.status,
        CastSessionStatus.idle,
      );
    });

    test(
      'connected item changes reload; stale completions are suppressed',
      () async {
        final platform = _FakeCastPlatform()..manualLoads = true;
        addTearDown(platform.dispose);
        final container = ProviderContainer(
          overrides: [castPlatformProvider.overrideWithValue(platform)],
        );
        addTearDown(container.dispose);

        final controller = container.read(castControllerProvider.notifier);
        await controller.init();
        platform.emitSession(
          const CastSessionState(
            status: CastSessionStatus.connected,
            deviceName: 'TV',
          ),
        );
        await pumpEventQueue();

        final first = controller.setMedia(_mediaA);
        await pumpEventQueue();
        final second = controller.setMedia(_mediaB);
        await pumpEventQueue();
        expect(platform.loads, [_mediaA, _mediaB]);
        expect(platform.pendingLoads, hasLength(2));

        // The first, now-stale load fails; its error must not surface.
        platform.pendingLoads[0].completeError(CastException('stale failure'));
        await first;
        await pumpEventQueue();
        expect(container.read(castControllerProvider).errorSeq, 0);
        expect(container.read(castControllerProvider).error, isNull);

        // The latest load fails; that error does surface once.
        platform.pendingLoads[1].completeError(CastException('latest failure'));
        await second;
        await pumpEventQueue();
        final state = container.read(castControllerProvider);
        expect(state.errorSeq, 1);
        expect(state.error, 'latest failure');
      },
    );

    test('surfaces platform errors and session failures', () async {
      final platform = _FakeCastPlatform();
      addTearDown(platform.dispose);
      final container = ProviderContainer(
        overrides: [castPlatformProvider.overrideWithValue(platform)],
      );
      addTearDown(container.dispose);
      final controller = container.read(castControllerProvider.notifier);
      await controller.init();
      platform.emitError('Receiver unavailable');
      await pumpEventQueue();
      expect(
        container.read(castControllerProvider).error,
        'Receiver unavailable',
      );

      platform.emitSession(
        const CastSessionState(
          status: CastSessionStatus.failed,
          error: 'Connection refused',
        ),
      );
      await pumpEventQueue();
      expect(
        container.read(castControllerProvider).error,
        'Connection refused',
      );
      expect(container.read(castControllerProvider).errorSeq, 2);
    });
  });

  group('CastButton', () {
    testWidgets('hides when Cast is unavailable', (tester) async {
      final platform = _FakeCastPlatform(available: false);
      addTearDown(platform.dispose);
      await tester.pumpWidget(_host(const CastButton(), platform));
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.cast_rounded), findsNothing);
    });

    testWidgets('opens the sheet, shows discovered devices and stops casting', (
      tester,
    ) async {
      final platform = _FakeCastPlatform();
      addTearDown(platform.dispose);
      await tester.pumpWidget(_host(const CastButton(), platform));
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.cast_rounded), findsOneWidget);

      await tester.tap(find.byIcon(Icons.cast_rounded));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(platform.discoveryStarts, 1);
      expect(find.text('Looking for Cast devices…'), findsOneWidget);

      platform.emitDevices(const [
        CastDevice(
          id: 'r1',
          name: 'Kitchen Display',
          description: 'Chromecast',
        ),
      ]);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('cast-device-r1')), findsOneWidget);

      await tester.tap(find.byKey(const Key('cast-device-r1')));
      await tester.pump();
      expect(platform.selected, ['r1']);

      platform.emitSession(
        const CastSessionState(
          status: CastSessionStatus.connected,
          deviceName: 'Kitchen Display',
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Stop casting'), findsOneWidget);

      await tester.tap(find.byKey(const Key('cast-stop-button')));
      await tester.pumpAndSettle();
      expect(platform.disconnects, 1);
      expect(find.text('Cast to a device'), findsNothing);
    });

    testWidgets('shows a SnackBar when a load fails', (tester) async {
      final platform = _FakeCastPlatform()..manualLoads = true;
      addTearDown(platform.dispose);
      await tester.pumpWidget(
        ProviderScope(
          overrides: [castPlatformProvider.overrideWithValue(platform)],
          child: MaterialApp(
            theme: sodaTheme(Brightness.light),
            home: Scaffold(
              appBar: AppBar(
                actions: [
                  CastButton(resolveMedia: (_) async => _mediaA),
                ],
              ),
              body: const SizedBox(),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      platform.emitSession(
        const CastSessionState(
          status: CastSessionStatus.connected,
          deviceName: 'TV',
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byIcon(Icons.cast_connected_rounded));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(platform.loads, [_mediaA]);
      platform.pendingLoads.single.completeError(
        CastException('Receiver rejected the photo'),
      );
      await tester.pumpAndSettle();
      expect(find.text('Receiver rejected the photo'), findsOneWidget);
    });
  });

  group('Cast channels', () {
    test(
      'MethodChannelCastPlatform maps calls over the platform channel',
      () async {
        final calls = <String>[];
        final messenger =
            TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
        messenger.setMockMethodCallHandler(
          const MethodChannel(castMethodChannelName),
          (call) async {
            calls.add(call.method);
            if (call.method == 'isAvailable') return true;
            return null;
          },
        );
        addTearDown(
          () => messenger.setMockMethodCallHandler(
            const MethodChannel(castMethodChannelName),
            null,
          ),
        );
        final platform = MethodChannelCastPlatform();
        expect(await platform.isAvailable(), isTrue);
        await platform.selectDevice('route-1');
        await platform.loadMedia(_mediaA);
        expect(calls, ['isAvailable', 'selectDevice', 'loadMedia']);
      },
    );

    testWidgets('Cast action on check-in detail casts only when tapped', (
      tester,
    ) async {
      final platform = _FakeCastPlatform();
      addTearDown(platform.dispose);
      final api = _CastDetailApi();
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            castPlatformProvider.overrideWithValue(platform),
            apiProvider.overrideWithValue(api),
          ],
          child: MaterialApp(
            theme: sodaTheme(Brightness.light),
            home: const CheckinDetailScreen(checkinId: 'c1'),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('checkin-cast-button')), findsOneWidget);
      expect(api.linkCalls, isEmpty);
      expect(platform.loads, isEmpty);

      await tester.tap(find.byKey(const Key('checkin-cast-button')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 300));
      expect(api.linkCalls, ['m-video']);
      expect(find.text('Looking for Cast devices…'), findsOneWidget);

      platform.emitDevices(const [CastDevice(id: 'r1', name: 'TV')]);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('cast-device-r1')));
      await tester.pump();
      platform.emitSession(
        const CastSessionState(
          status: CastSessionStatus.connected,
          deviceName: 'TV',
        ),
      );
      await tester.pumpAndSettle();
      expect(platform.loads, hasLength(1));
      final loaded = platform.loads.single;
      expect(loaded.url, 'https://soda.test/api/v1/cast/media/cast-token');
      expect(loaded.contentType, 'video/mp4');
      expect(loaded.isVideo, isTrue);
      expect(loaded.title, 'Cherry Cola');
    });
  });
}

class _CastDetailApi extends ApiClient {
  _CastDetailApi() {
    configure('https://soda.test', token: 'sd_test');
  }

  final List<String> linkCalls = [];

  @override
  Future<CheckinDetail> getCheckin(String id) async => const CheckinDetail(
    id: 'c1',
    handle: 'ada',
    displayName: 'Ada Lovelace',
    initial: 'A',
    drinkSlug: 'cherry-cola',
    drinkName: 'Cherry Cola',
    photoId: 'm-video',
    photoMime: 'video/mp4',
  );

  @override
  Future<CommentPage> commentPage(
    String checkinId, {
    String? before,
    int limit = 50,
  }) async => const CommentPage();

  @override
  Future<CastLink> createCastLink(String mediaId) async {
    linkCalls.add(mediaId);
    return const CastLink(
      token: 'cast-token',
      path: '/api/v1/cast/media/cast-token',
      expiresAt: '2026-01-01T00:10:00Z',
    );
  }
}
