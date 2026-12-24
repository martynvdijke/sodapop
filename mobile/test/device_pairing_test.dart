import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:sodapop/src/auth/auth_controller.dart';
import 'package:sodapop/src/auth/device_pairing.dart';
import 'package:sodapop/src/screens/onboarding_screen.dart';
import 'package:sodapop/src/theme/soda_theme.dart';

class _StubResponse {
  _StubResponse(this.status, this.body, {this.headers = const {}});

  final int status;
  final String body;
  final Map<String, List<String>> headers;
}

class _StubAdapter implements HttpClientAdapter {
  _StubAdapter(this.responses);

  final List<_StubResponse> responses;
  final List<RequestOptions> requests = [];
  int _index = 0;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    final response =
        responses[_index < responses.length ? _index++ : responses.length - 1];
    return ResponseBody.fromString(
      response.body,
      response.status,
      headers: {
        Headers.contentTypeHeader: [Headers.jsonContentType],
        ...response.headers,
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

DevicePairingClient _clientWith(_StubAdapter adapter) =>
    DevicePairingClient(dio: Dio()..httpClientAdapter = adapter);

Future<String> _responseBody(dynamic body) async =>
    body is String ? body : jsonEncode(body);

class _FakePairingClient extends DevicePairingClient {
  _FakePairingClient({required this.startResult, this.polls = const []})
    : super(dio: Dio());

  final PairingStart startResult;
  final List<Object> polls;
  int starts = 0;
  int pollsCount = 0;
  String? lastServer;

  @override
  Future<PairingStart> start(String serverUrl, {String? deviceName}) async {
    starts++;
    lastServer = serverUrl;
    return startResult;
  }

  @override
  Future<PairingPollResult> poll(String serverUrl, String deviceCode) async {
    pollsCount++;
    if (polls.isEmpty) return const PairingPending();
    final next = polls.removeAt(0);
    if (next is Exception) throw next;
    return next as PairingPollResult;
  }
}

class _FakePairingAuth extends AuthController {
  _FakePairingAuth(this.initial);

  final AuthState initial;
  String? signedInToken;
  String? lastError;

  @override
  AuthState build() => initial;

  @override
  Future<bool> signInWithToken(String rawToken) async {
    signedInToken = rawToken;
    return true;
  }

  @override
  void reportError(String message) {
    lastError = message;
    state = state.copyWith(busy: false, error: message);
  }
}

Future<void> _pumpOnboarding(
  WidgetTester tester, {
  required _FakePairingAuth auth,
  required _FakePairingClient client,
  PairingBrowserLauncher? launcher,
}) async {
  tester.view.physicalSize = const Size(420, 1800);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        authProvider.overrideWith(() => auth),
        devicePairingClientProvider.overrideWithValue(client),
        if (launcher != null)
          pairingBrowserLauncherProvider.overrideWithValue(launcher),
      ],
      child: MaterialApp(
        theme: sodaTheme(Brightness.light),
        home: const OnboardingScreen(),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _tapStart(WidgetTester tester) async {
  final button = find.byKey(const Key('onboarding-device-pairing'));
  await tester.ensureVisible(button);
  await tester.pumpAndSettle();
  await tester.tap(button);
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 50));
}

PairingStart _start({
  String userCode = 'K7M4QX',
  String server = 'https://soda.example',
}) => PairingStart(
  deviceCode: 'device-code-value',
  userCode: userCode,
  verificationUri: '$server/auth/device',
  verificationUriComplete: '$server/auth/device?code=$userCode',
  expiresIn: 600,
  interval: 2,
);

void main() {
  group('DevicePairingClient', () {
    test('start posts device_name and parses the top-level response', () async {
      final adapter = _StubAdapter([
        _StubResponse(
          200,
          await _responseBody({
            'device_code': 'd' * 43,
            'user_code': 'K7M4QX',
            'verification_uri': 'https://soda.test/auth/device',
            'verification_uri_complete':
                'https://soda.test/auth/device?code=K7M4QX',
            'expires_in': 600,
            'interval': 2,
          }),
        ),
      ]);
      final client = _clientWith(adapter);
      final start = await client.start(
        'https://soda.test/',
        deviceName: 'Living room TV',
      );

      final request = adapter.requests.single;
      expect(request.method, 'POST');
      expect(request.uri.toString(), 'https://soda.test/auth/device/start');
      expect(request.data, {'device_name': 'Living room TV'});
      expect(request.headers['Authorization'], isNull);
      expect(start.deviceCode, 'd' * 43);
      expect(start.userCode, 'K7M4QX');
      expect(start.verificationUri, 'https://soda.test/auth/device');
      expect(start.verificationUriComplete, contains('K7M4QX'));
      expect(start.expiresIn, 600);
      expect(start.interval, 2);
    });

    test('start accepts a data wrapper and validates fields', () async {
      final adapter = _StubAdapter([
        _StubResponse(
          200,
          await _responseBody({
            'data': {
              'device_code': 'd' * 43,
              'user_code': 'K7M4QX',
              'verification_uri': 'https://soda.test/auth/device',
              'verification_uri_complete':
                  'https://soda.test/auth/device?code=K7M4QX',
              'expires_in': 600,
              'interval': 2,
            },
          }),
        ),
        _StubResponse(
          200,
          await _responseBody({
            'device_code': 'd',
            'user_code': 'BAD1',
            'verification_uri': 'https://soda.test/auth/device',
            'expires_in': 600,
            'interval': 2,
          }),
        ),
      ]);
      final client = _clientWith(adapter);
      final start = await client.start('https://soda.test');
      expect(start.userCode, 'K7M4QX');
      expect(
        () => client.start('https://soda.test'),
        throwsA(isA<DevicePairingException>()),
      );
    });

    test('poll maps pending, slow_down, terminal errors and success', () async {
      final adapter = _StubAdapter([
        _StubResponse(
          400,
          await _responseBody({'error': 'authorization_pending'}),
          headers: {
            'retry-after': ['2'],
          },
        ),
        _StubResponse(
          400,
          await _responseBody({'error': 'slow_down'}),
          headers: {
            'retry-after': ['7'],
          },
        ),
        _StubResponse(400, await _responseBody({'error': 'access_denied'})),
        _StubResponse(400, await _responseBody({'error': 'expired_token'})),
        _StubResponse(400, await _responseBody({'error': 'invalid_grant'})),
        _StubResponse(
          200,
          await _responseBody({
            'token': 'sd_paired_token_1234567890',
            'token_type': 'Bearer',
            'expires_in': 0,
            'user': {
              'id': 'u1',
              'name': 'Ada',
              'username': 'ada',
              'email': 'ada@example.com',
              'role': 'user',
            },
          }),
        ),
      ]);
      final client = _clientWith(adapter);

      expect(
        await client.poll('https://soda.test', 'dev-code'),
        isA<PairingPending>(),
      );
      final slow = await client.poll('https://soda.test', 'dev-code');
      expect(slow, isA<PairingSlowDown>());
      expect((slow as PairingSlowDown).retryAfterSeconds, 7);
      final denied = await client.poll('https://soda.test', 'dev-code');
      expect((denied as PairingFailed).code, 'access_denied');
      final expired = await client.poll('https://soda.test', 'dev-code');
      expect((expired as PairingFailed).code, 'expired_token');
      final invalid = await client.poll('https://soda.test', 'dev-code');
      expect((invalid as PairingFailed).code, 'invalid_grant');
      final approved = await client.poll('https://soda.test', 'dev-code');
      expect(approved, isA<PairingApproved>());
      final ok = approved as PairingApproved;
      expect(ok.token, 'sd_paired_token_1234567890');
      expect(ok.tokenType, 'Bearer');
      expect(ok.user?.username, 'ada');
      expect(ok.user?.email, 'ada@example.com');

      final request = adapter.requests.first;
      expect(request.method, 'POST');
      expect(request.uri.toString(), 'https://soda.test/auth/device/poll');
      expect(request.data, {'device_code': 'dev-code'});
    });
  });

  group('onboarding device pairing UI', () {
    testWidgets('shows code, opens browser, copies code and cancels', (
      tester,
    ) async {
      final auth = _FakePairingAuth(
        const AuthState(
          loading: false,
          serverUrl: 'https://soda.example',
          hasSavedServer: true,
        ),
      );
      final client = _FakePairingClient(startResult: _start());
      String? openedUrl;
      String? copied;
      tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        (call) async {
          if (call.method == 'Clipboard.setData') {
            copied = (call.arguments as Map)['text'] as String?;
          }
          if (call.method == 'Clipboard.getData') {
            return <String, dynamic>{'text': copied};
          }
          return null;
        },
      );
      addTearDown(
        () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          SystemChannels.platform,
          null,
        ),
      );

      await _pumpOnboarding(
        tester,
        auth: auth,
        client: client,
        launcher: (url) async {
          openedUrl = url;
          return true;
        },
      );
      await _tapStart(tester);

      expect(find.byKey(const Key('device-pairing-card')), findsOneWidget);
      expect(find.byKey(const Key('pairing-code')), findsOneWidget);
      expect(find.text('K7M4QX'), findsOneWidget);
      expect(
        find.text(
          'On a signed-in phone or computer, open https://soda.example/auth/device and enter this code.',
        ),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const Key('pairing-open-browser')));
      await tester.pump();
      expect(openedUrl, 'https://soda.example/auth/device?code=K7M4QX');

      await tester.tap(find.byKey(const Key('pairing-copy-code')));
      await tester.pump();
      expect(copied, 'K7M4QX');
      expect(find.text('Code copied'), findsOneWidget);

      await tester.tap(find.byKey(const Key('pairing-cancel')));
      await tester.pump();
      expect(find.byKey(const Key('device-pairing-card')), findsNothing);
      expect(client.starts, 1);
      await tester.pump(const Duration(seconds: 5));
      expect(client.pollsCount, 0);
    });

    testWidgets('polls pending then hands approved token to auth controller', (
      tester,
    ) async {
      final auth = _FakePairingAuth(
        const AuthState(
          loading: false,
          serverUrl: 'https://soda.example',
          hasSavedServer: true,
        ),
      );
      final client = _FakePairingClient(
        startResult: _start(),
        polls: [
          const PairingPending(),
          const PairingApproved(
            token: 'sd_paired_token_1234567890',
            user: PairingUser(username: 'ada'),
          ),
        ],
      );

      await _pumpOnboarding(tester, auth: auth, client: client);
      await _tapStart(tester);

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(client.pollsCount, 1);
      expect(auth.signedInToken, isNull);

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      await tester.pump();
      expect(client.pollsCount, 2);
      expect(auth.signedInToken, 'sd_paired_token_1234567890');
      expect(find.text('Device approved'), findsOneWidget);
    });

    testWidgets('slow_down waits five extra seconds before polling again', (
      tester,
    ) async {
      final auth = _FakePairingAuth(
        const AuthState(
          loading: false,
          serverUrl: 'https://soda.example',
          hasSavedServer: true,
        ),
      );
      final client = _FakePairingClient(
        startResult: _start(),
        polls: [
          const PairingSlowDown(5),
          const PairingApproved(token: 'sd_token_slow_down_123456'),
        ],
      );

      await _pumpOnboarding(tester, auth: auth, client: client);
      await _tapStart(tester);

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(client.pollsCount, 1);

      await tester.pump(const Duration(seconds: 4));
      expect(client.pollsCount, 1);
      expect(auth.signedInToken, isNull);

      await tester.pump(const Duration(seconds: 1));
      await tester.pump();
      await tester.pump();
      expect(client.pollsCount, 2);
      expect(auth.signedInToken, 'sd_token_slow_down_123456');
    });

    testWidgets('a terminal pairing error stops polling and shows a message', (
      tester,
    ) async {
      final auth = _FakePairingAuth(
        const AuthState(
          loading: false,
          serverUrl: 'https://soda.example',
          hasSavedServer: true,
        ),
      );
      final client = _FakePairingClient(
        startResult: _start(),
        polls: [
          const PairingFailed(
            code: 'expired_token',
            message: 'This code has expired. Start again for a new code.',
          ),
        ],
      );

      await _pumpOnboarding(tester, auth: auth, client: client);
      await _tapStart(tester);

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(
        find.text('This code has expired. Start again for a new code.'),
        findsOneWidget,
      );
      await tester.pump(const Duration(seconds: 10));
      expect(client.pollsCount, 1);
      expect(auth.signedInToken, isNull);
    });

    testWidgets('network errors retry with backoff then recover', (
      tester,
    ) async {
      final auth = _FakePairingAuth(
        const AuthState(
          loading: false,
          serverUrl: 'https://soda.example',
          hasSavedServer: true,
        ),
      );
      final client = _FakePairingClient(
        startResult: _start(),
        polls: [
          Exception('offline'),
          const PairingApproved(token: 'sd_token_recovered_123456'),
        ],
      );

      await _pumpOnboarding(tester, auth: auth, client: client);
      await _tapStart(tester);

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(client.pollsCount, 1);
      // First transient failure backs off 2 seconds.
      await tester.pump(const Duration(seconds: 1));
      expect(client.pollsCount, 1);
      await tester.pump(const Duration(seconds: 1));
      await tester.pump();
      await tester.pump();
      expect(client.pollsCount, 2);
      expect(auth.signedInToken, 'sd_token_recovered_123456');
    });
  });
}
