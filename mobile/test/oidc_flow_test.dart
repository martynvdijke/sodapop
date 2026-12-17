import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:sodapop/src/api/api_client.dart';
import 'package:sodapop/src/auth/auth_controller.dart';
import 'package:sodapop/src/auth/oidc_flow.dart';

class _FakeApi extends ApiClient {
  _FakeApi({this.error});

  final Object? error;
  String? code;
  String? serverUrl;

  @override
  Future<MobileOidcSession> exchangeMobileCode({
    required String code,
    required String serverUrl,
  }) async {
    this.code = code;
    this.serverUrl = serverUrl;
    if (error != null) throw error!;
    return const MobileOidcSession(
      session: 'sess-1',
      csrf: 'csrf-1',
      cookie: 'sd_session=sess-1',
    );
  }
}

class _TestAuth extends AuthController {
  String? cookie;
  String? csrf;

  @override
  AuthState build() => const AuthState(
    loading: false,
    serverUrl: 'https://soda.test',
    hasSavedServer: true,
  );

  @override
  Future<bool> completeOidc(String cookie, String csrf) async {
    this.cookie = cookie;
    this.csrf = csrf;
    return true;
  }
}

void main() {
  group('parseOidcCallback', () {
    test('extracts a one-time code from sodapop://auth', () {
      final result = parseOidcCallback('sodapop://auth?code=abc123');
      expect(result.isSuccess, isTrue);
      expect(result.code, 'abc123');
      expect(result.error, isNull);
    });

    test('extracts a url-encoded error', () {
      final result = parseOidcCallback('sodapop://auth?error=oidc_email');
      expect(result.isSuccess, isFalse);
      expect(result.error, 'oidc_email');
      expect(
        oidcErrorMessage(result.error!),
        'Your Authelia account needs a verified email address.',
      );
    });

    test('rejects another scheme or host', () {
      expect(
        parseOidcCallback('https://auth?code=abc').error,
        'invalid_callback',
      );
      expect(
        parseOidcCallback('sodapop://other?code=abc').error,
        'invalid_callback',
      );
      expect(parseOidcCallback('not a uri').error, 'invalid_callback');
    });

    test('rejects a callback without code or error', () {
      expect(parseOidcCallback('sodapop://auth').error, 'missing_code');
      expect(parseOidcCallback('sodapop://auth?code=').error, 'missing_code');
    });

    test('maps backend error codes to friendly copy', () {
      expect(oidcErrorMessage('oidc_state'), contains('could not be verified'));
      expect(oidcErrorMessage('oidc_handoff'), contains('handed to the app'));
      expect(oidcErrorMessage('oidc_failed'), contains('did not complete'));
      expect(oidcErrorMessage('something_else'), contains('did not complete'));
    });
  });

  group('AuthController.completeOidcWithCode', () {
    test('redeems the code and hands cookie + csrf to completeOidc', () async {
      final api = _FakeApi();
      final auth = _TestAuth();
      final container = ProviderContainer(
        overrides: [
          apiProvider.overrideWithValue(api),
          authProvider.overrideWith(() => auth),
        ],
      );
      addTearDown(container.dispose);

      final ok = await container
          .read(authProvider.notifier)
          .completeOidcWithCode('one-time-code');

      expect(ok, isTrue);
      expect(api.code, 'one-time-code');
      expect(api.serverUrl, 'https://soda.test');
      expect(auth.cookie, 'sd_session=sess-1');
      expect(auth.csrf, 'csrf-1');
    });

    test('surfaces an exchange failure in auth state', () async {
      final api = _FakeApi(
        error: ApiException(
          'the sign-in code is invalid or expired',
          statusCode: 400,
          code: 'invalid_code',
        ),
      );
      final auth = _TestAuth();
      final container = ProviderContainer(
        overrides: [
          apiProvider.overrideWithValue(api),
          authProvider.overrideWith(() => auth),
        ],
      );
      addTearDown(container.dispose);

      final ok = await container
          .read(authProvider.notifier)
          .completeOidcWithCode('expired-code');

      expect(ok, isFalse);
      final state = container.read(authProvider);
      expect(state.error, 'the sign-in code is invalid or expired');
      expect(state.busy, isFalse);
    });
  });
}
