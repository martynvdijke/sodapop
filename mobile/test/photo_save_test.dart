import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:gal/gal.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:sodapop/src/api/api_client.dart';
import 'package:sodapop/src/api/models.dart';
import 'package:sodapop/src/auth/auth_controller.dart';
import 'package:sodapop/src/media/image_saver.dart';
import 'package:sodapop/src/screens/checkin_detail_screen.dart';
import 'package:sodapop/src/screens/feed_screen.dart';
import 'package:sodapop/src/screens/venue_detail_screen.dart';
import 'package:sodapop/src/theme/soda_theme.dart';
import 'package:sodapop/src/widgets/public_preview.dart';

/// Records what the save flow asked for and lets each test decide the outcome.
class _RecordingSaver {
  final List<({String url, Map<String, String> headers, String name})> calls =
      [];
  final List<Uint8List> written = [];
  Object? fetchError;
  Object? writeError;
  Completer<void>? gate;

  ImageSaver saver() => ImageSaver(
    fetch: (url, {headers = const {}}) async {
      calls.add((url: url, headers: headers, name: ''));
      if (gate != null) await gate!.future;
      if (fetchError != null) throw fetchError!;
      return Uint8List.fromList(const [1, 2, 3, 4]);
    },
    write: (bytes, {required name}) async {
      calls[calls.length - 1] = (
        url: calls.last.url,
        headers: calls.last.headers,
        name: name,
      );
      if (writeError != null) throw writeError!;
      written.add(bytes);
    },
  );
}

class _StubAdapter implements HttpClientAdapter {
  _StubAdapter({this.bytes = const [9, 8, 7], this.status = 200});

  final List<int> bytes;
  final int status;
  final List<RequestOptions> requests = [];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return ResponseBody.fromBytes(
      Uint8List.fromList(bytes),
      status,
      headers: {
        Headers.contentTypeHeader: ['image/jpeg'],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

Dio _dioWith(_StubAdapter adapter) => Dio()..httpClientAdapter = adapter;

class _FeedApi extends ApiClient {
  _FeedApi() {
    configure('https://soda.test', token: 'sd_test');
  }

  @override
  Future<List<FeedItem>> feed({int limit = 30}) async => const [
    FeedItem(
      id: 'c-photo',
      handle: 'ada',
      displayName: 'Ada Lovelace',
      drinkName: 'Cherry Cola',
      drinkSlug: 'cherry-cola',
      photoId: 'm9',
      photoMime: 'image/jpeg',
    ),
    FeedItem(
      id: 'c-video',
      handle: 'grace',
      displayName: 'Grace Hopper',
      drinkName: 'Lime Soda',
      drinkSlug: 'lime-soda',
      photoId: 'm10',
      photoMime: 'video/mp4',
    ),
  ];
}

class _DetailApi extends ApiClient {
  _DetailApi() {
    configure('https://soda.test', token: 'sd_test');
  }

  @override
  Future<CheckinDetail> getCheckin(String id) async => const CheckinDetail(
    id: 'c-detail',
    handle: 'ada',
    displayName: 'Ada Lovelace',
    initial: 'A',
    drinkSlug: 'cherry-cola',
    drinkName: 'Cherry Cola',
    atHome: true,
    photoId: 'm9',
    photoMime: 'image/jpeg',
    canToast: true,
    canComment: true,
  );

  @override
  Future<CommentPage> commentPage(
    String checkinId, {
    String? before,
    int limit = 50,
  }) async => const CommentPage();
}

class _VenueApi extends ApiClient {
  _VenueApi() {
    configure('https://soda.test', token: 'sd_test');
  }

  @override
  Future<VenueDetail> venue(int id) async => VenueDetail(
    venue: Venue(
      id: id,
      slug: 'corner-shop',
      name: 'Corner Shop',
      kind: 'shop',
      city: 'Leeds',
      address: '1 High Street',
    ),
  );

  @override
  Future<List<VenueMedia>> venueMedia(int id) async => const [
    VenueMedia(
      id: 'm1',
      mediaId: 'media-photo',
      kind: 'photo',
      label: 'Fridge shelf',
      uploaderHandle: 'ada',
      createdAt: '2026-10-27T09:00:00Z',
    ),
  ];

  @override
  Future<List<SavedVenue>> savedVenues() async => const [];
}

const _publicItem = FeedItem(
  id: 'c-public',
  handle: 'ada',
  displayName: 'Ada Lovelace',
  drinkName: 'Cherry Cola',
  drinkSlug: 'cherry-cola',
  photoId: 'm-public',
  photoMime: 'image/jpeg',
);

Widget _app(ApiClient api, Widget home, {ImageSaver? saver}) => ProviderScope(
  overrides: [
    apiProvider.overrideWithValue(api),
    if (saver != null) imageSaverProvider.overrideWithValue(saver),
  ],
  child: MaterialApp(theme: sodaTheme(Brightness.light), home: home),
);

void _size(WidgetTester tester, Size size) {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('image saver', () {
    test(
      'Dio fetcher returns bytes and sends bearer headers only when given',
      () async {
        final adapter = _StubAdapter(bytes: const [1, 2, 3, 4]);
        final bytes = await fetchImageBytesWithDio(
          'https://soda.test/api/v1/media/m9',
          headers: const {'Authorization': 'Bearer sd_test'},
          dio: _dioWith(adapter),
        );
        expect(bytes, [1, 2, 3, 4]);
        expect(
          adapter.requests.single.headers['Authorization'],
          'Bearer sd_test',
        );
        expect(adapter.requests.single.responseType, ResponseType.bytes);

        final publicAdapter = _StubAdapter();
        await fetchImageBytesWithDio(
          'https://soda.test/api/v1/public/media/m9',
          dio: _dioWith(publicAdapter),
        );
        expect(publicAdapter.requests.single.headers['Authorization'], isNull);
      },
    );

    test('Dio fetcher turns errors and empty bodies into failures', () async {
      await expectLater(
        fetchImageBytesWithDio(
          'https://soda.test/api/v1/media/m9',
          dio: _dioWith(_StubAdapter(status: 404)),
        ),
        throwsA(isA<ImageSaveException>()),
      );
      await expectLater(
        fetchImageBytesWithDio(
          'https://soda.test/api/v1/media/m9',
          dio: _dioWith(_StubAdapter(bytes: const [])),
        ),
        throwsA(isA<ImageSaveException>()),
      );
    });

    test('gallery writer asks for permission only when missing', () async {
      var asked = 0;
      var checks = 0;
      Uint8List? written;
      String? writtenName;

      await writeImageBytesToGallery(
        Uint8List.fromList(const [5, 6]),
        name: 'sodapop_m9_1',
        hasPermission: () async {
          checks++;
          return true;
        },
        requestPermission: () async {
          asked++;
          return true;
        },
        putImageBytes: (bytes, {album, name = 'image'}) async {
          written = bytes;
          writtenName = name;
        },
      );
      expect(checks, 1);
      expect(asked, 0);
      expect(written, [5, 6]);
      expect(writtenName, 'sodapop_m9_1');
    });

    test(
      'gallery writer requests access on legacy Android and fails when denied',
      () async {
        var asked = 0;
        var wrote = false;

        await writeImageBytesToGallery(
          Uint8List.fromList(const [5]),
          name: 'sodapop_m9_1',
          hasPermission: () async => false,
          requestPermission: () async {
            asked++;
            return true;
          },
          putImageBytes: (bytes, {album, name = 'image'}) async {
            wrote = true;
          },
        );
        expect(asked, 1);
        expect(wrote, isTrue);

        await expectLater(
          writeImageBytesToGallery(
            Uint8List.fromList(const [5]),
            name: 'sodapop_m9_1',
            hasPermission: () async => false,
            requestPermission: () async => false,
            putImageBytes: (bytes, {album, name = 'image'}) async {
              fail('must not write without permission');
            },
          ),
          throwsA(
            isA<GalException>().having(
              (error) => error.type,
              'type',
              GalExceptionType.permissionDenied,
            ),
          ),
        );
      },
    );

    test(
      'saver passes headers, name and bytes; fetch failure skips write',
      () async {
        final recorder = _RecordingSaver();
        await recorder.saver().save(
          url: 'https://soda.test/api/v1/media/m9',
          headers: const {'Authorization': 'Bearer sd_test'},
          name: 'sodapop_m9_1',
        );
        expect(recorder.calls.single.url, 'https://soda.test/api/v1/media/m9');
        expect(recorder.calls.single.headers, {
          'Authorization': 'Bearer sd_test',
        });
        expect(recorder.calls.single.name, 'sodapop_m9_1');
        expect(recorder.written.single, [1, 2, 3, 4]);

        final failing = _RecordingSaver()
          ..fetchError = const ImageSaveException('down');
        await expectLater(
          failing.saver().save(url: 'x', name: 'n'),
          throwsA(isA<ImageSaveException>()),
        );
        expect(failing.written, isEmpty);
      },
    );

    test('photoSaveName keeps ids filename-safe', () {
      expect(
        photoSaveName(
          'media/with space',
          now: DateTime.fromMillisecondsSinceEpoch(42),
        ),
        'sodapop_media_with_space_42',
      );
      expect(
        photoSaveName('', now: DateTime.fromMillisecondsSinceEpoch(42)),
        'sodapop_photo_42',
      );
    });
  });

  group('feed photo save', () {
    testWidgets(
      'tapping save downloads authenticated bytes without navigating',
      (tester) async {
        _size(tester, const Size(420, 1200));
        final recorder = _RecordingSaver();
        final api = _FeedApi();

        await tester.pumpWidget(
          _app(api, const FeedScreen(), saver: recorder.saver()),
        );
        await tester.pumpAndSettle();

        // The video row has no save button.
        expect(find.byKey(const Key('feed-save-photo-c-video')), findsNothing);

        await tester.tap(find.byKey(const Key('feed-save-photo-c-photo')));
        await tester.pumpAndSettle();

        expect(recorder.calls, hasLength(1));
        expect(recorder.calls.single.url, 'https://soda.test/api/v1/media/m9');
        expect(recorder.calls.single.headers, {
          'Authorization': 'Bearer sd_test',
        });
        expect(recorder.calls.single.name, startsWith('sodapop_m9_'));
        expect(recorder.written.single, [1, 2, 3, 4]);
        expect(find.text('Photo saved to your device'), findsOneWidget);
        expect(find.byType(CheckinDetailScreen), findsNothing);
        expect(find.byKey(const Key('feed-photo-c-photo')), findsOneWidget);
        expect(tester.takeException(), isNull);
      },
    );

    testWidgets('gallery failure shows an error and keeps the photo', (
      tester,
    ) async {
      _size(tester, const Size(420, 1200));
      final recorder = _RecordingSaver()
        ..writeError = GalException(
          type: GalExceptionType.unexpected,
          platformException: PlatformException(code: 'DENIED'),
          stackTrace: StackTrace.empty,
        );

      await tester.pumpWidget(
        _app(_FeedApi(), const FeedScreen(), saver: recorder.saver()),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('feed-save-photo-c-photo')));
      await tester.pumpAndSettle();

      expect(
        find.text('Could not save the photo to your device'),
        findsOneWidget,
      );
      expect(find.byKey(const Key('feed-photo-c-photo')), findsOneWidget);
      expect(tester.takeException(), isNull);
    });

    testWidgets('permission denial explains how to allow access', (
      tester,
    ) async {
      _size(tester, const Size(420, 1200));
      final recorder = _RecordingSaver()
        ..writeError = GalException(
          type: GalExceptionType.permissionDenied,
          platformException: PlatformException(code: 'PERMISSION_DENIED'),
          stackTrace: StackTrace.empty,
        );

      await tester.pumpWidget(
        _app(_FeedApi(), const FeedScreen(), saver: recorder.saver()),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('feed-save-photo-c-photo')));
      await tester.pumpAndSettle();

      expect(
        find.text('Allow photo access to save pictures to your device'),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
    });

    testWidgets('save button is disabled while busy', (tester) async {
      _size(tester, const Size(420, 1200));
      final recorder = _RecordingSaver()..gate = Completer<void>();

      await tester.pumpWidget(
        _app(_FeedApi(), const FeedScreen(), saver: recorder.saver()),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('feed-save-photo-c-photo')));
      await tester.pump();

      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      await tester.tap(
        find.byKey(const Key('feed-save-photo-c-photo')),
        warnIfMissed: false,
      );
      expect(recorder.calls, hasLength(1));

      recorder.gate!.complete();
      await tester.pumpAndSettle();
      expect(find.text('Photo saved to your device'), findsOneWidget);
    });
  });

  testWidgets('public photo save uses the public URL and never sends auth', (
    tester,
  ) async {
    _size(tester, const Size(420, 900));
    final recorder = _RecordingSaver();
    final api = _FeedApi();
    var tapped = 0;

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiProvider.overrideWithValue(api),
          imageSaverProvider.overrideWithValue(recorder.saver()),
        ],
        child: MaterialApp(
          theme: sodaTheme(Brightness.light),
          home: Scaffold(
            body: SingleChildScrollView(
              child: PublicCheckinCard(
                item: _publicItem,
                api: api,
                onTap: () => tapped++,
              ),
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('public-save-photo-c-public')));
    await tester.pumpAndSettle();

    expect(recorder.calls, hasLength(1));
    expect(
      recorder.calls.single.url,
      'https://soda.test/api/v1/public/media/m-public',
    );
    expect(recorder.calls.single.headers, isEmpty);
    expect(recorder.calls.single.name, startsWith('sodapop_m-public_'));
    expect(find.text('Photo saved to your device'), findsOneWidget);
    expect(tapped, 0);
    expect(tester.takeException(), isNull);
  });

  testWidgets('check-in detail photo saves the authenticated original', (
    tester,
  ) async {
    _size(tester, const Size(420, 1000));
    final recorder = _RecordingSaver();

    await tester.pumpWidget(
      _app(
        _DetailApi(),
        const CheckinDetailScreen(checkinId: 'c-detail'),
        saver: recorder.saver(),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('detail-save-photo-c-detail')));
    await tester.pumpAndSettle();

    expect(recorder.calls, hasLength(1));
    expect(recorder.calls.single.url, 'https://soda.test/api/v1/media/m9');
    expect(recorder.calls.single.headers, {'Authorization': 'Bearer sd_test'});
    expect(recorder.written.single, [1, 2, 3, 4]);
    expect(find.text('Photo saved to your device'), findsOneWidget);
    expect(find.byKey(const Key('detail-photo')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('venue gallery viewer saves the full image and stays open', (
    tester,
  ) async {
    _size(tester, const Size(420, 1000));
    final recorder = _RecordingSaver();

    await tester.pumpWidget(
      _app(
        _VenueApi(),
        const VenueDetailScreen(venueId: 4),
        saver: recorder.saver(),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text('Fridge shelf'));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('venue-save-photo-m1')));
    await tester.pumpAndSettle();

    expect(recorder.calls, hasLength(1));
    expect(
      recorder.calls.single.url,
      'https://soda.test/api/v1/media/media-photo',
    );
    expect(recorder.calls.single.headers, {'Authorization': 'Bearer sd_test'});
    expect(recorder.calls.single.name, startsWith('sodapop_media-photo_'));
    expect(find.text('Photo saved to your device'), findsOneWidget);
    expect(find.byTooltip('Close'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
