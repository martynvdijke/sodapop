import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:sodapop/src/auth/auth_controller.dart';
import 'package:sodapop/src/auth/oidc_flow.dart';
import 'package:sodapop/src/auth/server_defaults.dart';
import 'package:sodapop/src/screens/onboarding_screen.dart';
import 'package:sodapop/src/theme/soda_theme.dart';

class _FakeAuth extends AuthController {
  _FakeAuth(this.initial);

  final AuthState initial;
  int connects = 0;
  String? lastProbed;
  String? lastConnected;
  String? oidcCode;
  String? reportedError;

  @override
  AuthState build() => initial;

  @override
  Future<bool> connect(String rawUrl) async {
    connects++;
    lastProbed = rawUrl;
    lastConnected = rawUrl;
    state = state.copyWith(serverUrl: rawUrl, busy: false, clearError: true);
    return true;
  }

  @override
  Future<bool> completeOidcWithCode(String code) async {
    oidcCode = code;
    return true;
  }

  @override
  void reportError(String message) {
    reportedError = message;
    state = state.copyWith(busy: false, error: message);
  }
}

Widget _app(AuthController auth) => ProviderScope(
  overrides: [authProvider.overrideWith(() => auth)],
  child: MaterialApp(
    theme: sodaTheme(Brightness.light),
    home: const OnboardingScreen(),
  ),
);

Future<void> _pump(WidgetTester tester, _FakeAuth auth) async {
  tester.view.physicalSize = const Size(420, 1200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(_app(auth));
  await tester.pumpAndSettle();
}

String _serverText(WidgetTester tester) => tester
    .widget<TextField>(find.byKey(const Key('onboarding-server')))
    .controller!
    .text;

void main() {
  testWidgets('first run prefills the hosted default and probes it', (
    tester,
  ) async {
    final auth = _FakeAuth(const AuthState(loading: false));
    await _pump(tester, auth);

    expect(_serverText(tester), defaultServerUrl);
    expect(
      find.text(
        'Use the default instance below, or enter another self-hosted Sodapop server.',
      ),
      findsOneWidget,
    );
    expect(auth.connects, 1);
    expect(auth.lastProbed, defaultServerUrl);
  });

  testWidgets('a saved server URL wins and is not replaced', (tester) async {
    final auth = _FakeAuth(
      const AuthState(
        loading: false,
        serverUrl: 'https://soda.example',
        hasSavedServer: true,
      ),
    );
    await _pump(tester, auth);

    expect(_serverText(tester), 'https://soda.example');
    expect(auth.connects, 0);
    expect(auth.lastProbed, isNull);
  });

  testWidgets('Authelia opens the Custom Tab with mobile=1 and redeems code', (
    tester,
  ) async {
    final auth = _FakeAuth(
      const AuthState(
        loading: false,
        serverUrl: 'https://soda.example',
        hasSavedServer: true,
        oidcEnabled: true,
        passwordFallback: false,
      ),
    );
    String? openedUrl;
    String? openedScheme;
    tester.view.physicalSize = const Size(420, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          authProvider.overrideWith(() => auth),
          oidcBrowserAuthProvider.overrideWithValue((url, scheme) async {
            openedUrl = url;
            openedScheme = scheme;
            return 'sodapop://auth?code=handoff-123';
          }),
        ],
        child: MaterialApp(
          theme: sodaTheme(Brightness.light),
          home: const OnboardingScreen(),
        ),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text('Sign in with Authelia'));
    await tester.pumpAndSettle();

    expect(openedUrl, 'https://soda.example/auth/oidc/login?mobile=1');
    expect(openedScheme, 'sodapop');
    expect(auth.oidcCode, 'handoff-123');
    expect(auth.reportedError, isNull);
  });

  testWidgets('an OIDC callback error uses the auth error message', (
    tester,
  ) async {
    final auth = _FakeAuth(
      const AuthState(
        loading: false,
        serverUrl: 'https://soda.example',
        hasSavedServer: true,
        oidcEnabled: true,
        passwordFallback: false,
      ),
    );
    tester.view.physicalSize = const Size(420, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          authProvider.overrideWith(() => auth),
          oidcBrowserAuthProvider.overrideWithValue(
            (url, scheme) async => 'sodapop://auth?error=oidc_email',
          ),
        ],
        child: MaterialApp(
          theme: sodaTheme(Brightness.light),
          home: const OnboardingScreen(),
        ),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text('Sign in with Authelia'));
    await tester.pumpAndSettle();

    expect(
      auth.reportedError,
      'Your Authelia account needs a verified email address.',
    );
    expect(auth.oidcCode, isNull);
    expect(
      find.text('Your Authelia account needs a verified email address.'),
      findsOneWidget,
    );
  });
}
