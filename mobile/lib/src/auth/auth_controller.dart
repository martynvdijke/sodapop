import 'dart:async';
import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';

import '../api/api_client.dart';
import '../api/models.dart';
import '../push/push_service.dart';
import '../utils/url.dart';
import 'server_defaults.dart';

final apiProvider = Provider<ApiClient>((ref) => ApiClient());

final authProvider = NotifierProvider<AuthController, AuthState>(
  AuthController.new,
);

class AuthState {
  const AuthState({
    this.loading = true,
    this.busy = false,
    this.serverUrl = defaultServerUrl,
    this.hasSavedServer = false,
    this.token = '',
    this.me,
    this.oidcEnabled = false,
    this.passwordFallback = true,
    this.demoEnabled = false,
    this.demoHandle = '',
    this.demoPassword = '',
    this.preview = false,
    this.offline = false,
    this.error,
  });

  final bool loading;
  final bool busy;
  final String serverUrl;

  /// Whether [serverUrl] came from storage, so onboarding must not replace it.
  final bool hasSavedServer;
  final String token;
  final Me? me;
  final bool oidcEnabled;
  final bool passwordFallback;

  /// The hosted instance may expose a shared demo account. Its credentials are
  /// public by design and come from `GET /api/v1/auth/config`.
  final bool demoEnabled;
  final String demoHandle;
  final String demoPassword;

  /// True while the app is showing the read-only logged-out preview.
  final bool preview;

  /// True when a stored session could not be verified because the server was
  /// unreachable. The token is kept and verified again in the background, so
  /// the member stays inside the app instead of being sent to onboarding.
  final bool offline;
  final String? error;

  bool get signedIn => token.isNotEmpty && (me != null || offline);

  AuthState copyWith({
    bool? loading,
    bool? busy,
    String? serverUrl,
    bool? hasSavedServer,
    String? token,
    Me? me,
    bool? oidcEnabled,
    bool? passwordFallback,
    bool? demoEnabled,
    String? demoHandle,
    String? demoPassword,
    bool? preview,
    bool? offline,
    String? error,
    bool clearError = false,
  }) => AuthState(
    loading: loading ?? this.loading,
    busy: busy ?? this.busy,
    serverUrl: serverUrl ?? this.serverUrl,
    hasSavedServer: hasSavedServer ?? this.hasSavedServer,
    token: token ?? this.token,
    me: me ?? this.me,
    oidcEnabled: oidcEnabled ?? this.oidcEnabled,
    passwordFallback: passwordFallback ?? this.passwordFallback,
    demoEnabled: demoEnabled ?? this.demoEnabled,
    demoHandle: demoHandle ?? this.demoHandle,
    demoPassword: demoPassword ?? this.demoPassword,
    preview: preview ?? this.preview,
    offline: offline ?? this.offline,
    error: clearError ? null : (error ?? this.error),
  );
}

class AuthController extends Notifier<AuthState> {
  static const _storage = FlutterSecureStorage();
  static const _serverKey = 'sodapop.server';
  static const _tokenKey = 'sodapop.token';

  static const _retryDelays = [
    Duration(seconds: 3),
    Duration(seconds: 10),
    Duration(seconds: 30),
    Duration(seconds: 60),
  ];

  Timer? _retryTimer;
  int _retryAttempt = 0;
  Future<void>? _signOutFuture;

  @override
  AuthState build() {
    // A rejected credential is handled in exactly one place: the API client's
    // interceptor clears the bearer header and calls this. Sign-out then
    // clears secure storage, the client token and the in-memory session
    // together, so the UI and the API can never disagree about being signed in.
    ref.read(apiProvider).onUnauthorized = () => unawaited(signOut());
    ref.onDispose(() => _retryTimer?.cancel());
    Future.microtask(_restore);
    return const AuthState();
  }

  Future<void> _restore() async {
    final server = await _storage.read(key: _serverKey);
    final token = await _storage.read(key: _tokenKey);
    final saved = server != null && server.isNotEmpty;
    if (!saved || token == null || token.isEmpty) {
      // No stored session, so the client must not keep a bearer token the
      // state does not reflect.
      final api = ref.read(apiProvider);
      if (saved) api.configure(server);
      api.setToken(null);
      state = AuthState(
        loading: false,
        serverUrl: saved ? server : defaultServerUrl,
        hasSavedServer: saved,
      );
      return;
    }
    await _verifySession(server, token);
  }

  /// Verifies a stored token against the server.
  ///
  /// A network or transient server failure keeps the session: the member stays
  /// signed in (offline) and the check is retried, because the token may still
  /// be valid. A 401/403 means the token is dead and is discarded through the
  /// single [signOut] path.
  Future<void> _verifySession(String server, String token) async {
    final api = ref.read(apiProvider);
    api.configure(server, token: token);
    try {
      final me = await api.me();
      final config = await api.authConfig();
      // A different session or a sign-out may have landed while this check was
      // in flight; never resurrect it.
      if (_superseded(token)) return;
      _retryAttempt = 0;
      _retryTimer?.cancel();
      state = AuthState(
        loading: false,
        serverUrl: server,
        hasSavedServer: true,
        token: token,
        me: me,
        oidcEnabled: config.oidcEnabled,
        passwordFallback: config.passwordFallback,
        demoEnabled: config.demoEnabled,
        demoHandle: config.demoHandle,
        demoPassword: config.demoPassword,
      );
      unawaited(PushService.instance.signIn(api));
    } catch (error) {
      if (_superseded(token)) return;
      final described = ApiClient.describe(error);
      if (_isRejected(described)) {
        _retryTimer?.cancel();
        // Keep the server so onboarding does not ask for it again, then drop
        // the dead token through the one sign-out path.
        state = AuthState(
          loading: false,
          serverUrl: server,
          hasSavedServer: true,
          token: token,
        );
        await signOut();
        return;
      }
      state = AuthState(
        loading: false,
        serverUrl: server,
        hasSavedServer: true,
        token: token,
        offline: true,
      );
      _scheduleRetry(server, token);
    }
  }

  static bool _isRejected(ApiException error) =>
      error.statusCode == 401 || error.statusCode == 403;

  /// True when this verification no longer applies: another session replaced
  /// it, or the member signed out while it was in flight.
  bool _superseded(String token) {
    if (state.token.isNotEmpty && state.token != token) return true;
    if (state.token.isEmpty && !state.loading) return true;
    return false;
  }

  void _scheduleRetry(String server, String token) {
    _retryTimer?.cancel();
    final index = _retryAttempt.clamp(0, _retryDelays.length - 1);
    _retryAttempt++;
    _retryTimer = Timer(_retryDelays[index], () {
      if (!state.offline || state.token != token) return;
      unawaited(_verifySession(server, token));
    });
  }

  /// Validates a server origin and probes its authentication capabilities.
  Future<bool> connect(String rawUrl) async {
    final server = normalizeServerUrl(rawUrl);
    if (server == null) {
      state = state.copyWith(
        busy: false,
        error: 'Enter a full http:// or https:// address, without a path.',
      );
      return false;
    }
    state = state.copyWith(busy: true, clearError: true);
    final api = ref.read(apiProvider);
    api.configure(server);
    try {
      final config = await api.authConfig();
      state = state.copyWith(
        busy: false,
        serverUrl: server,
        oidcEnabled: config.oidcEnabled,
        passwordFallback: config.passwordFallback,
        demoEnabled: config.demoEnabled,
        demoHandle: config.demoHandle,
        demoPassword: config.demoPassword,
        clearError: true,
      );
      return true;
    } catch (error) {
      state = state.copyWith(
        busy: false,
        error: ApiClient.describe(error).message,
      );
      return false;
    }
  }

  Future<bool> signInWithToken(String rawToken) async {
    final token = rawToken.trim();
    if (!token.startsWith('sd_') || token.length < 20) {
      state = state.copyWith(error: 'Personal tokens start with sd_');
      return false;
    }
    if (state.serverUrl.isEmpty) {
      state = state.copyWith(error: 'Connect to a server first');
      return false;
    }
    state = state.copyWith(busy: true, clearError: true);
    final api = ref.read(apiProvider);
    api.configure(state.serverUrl);
    api.setToken(token);
    try {
      final me = await api.me(tokenOverride: token);
      await _storage.write(key: _serverKey, value: state.serverUrl);
      await _storage.write(key: _tokenKey, value: token);
      api.setToken(token);
      state = state.copyWith(
        busy: false,
        token: token,
        me: me,
        clearError: true,
      );
      unawaited(PushService.instance.signIn(api));
      return true;
    } catch (error) {
      api.setToken(null);
      state = state.copyWith(
        busy: false,
        error: ApiClient.describe(error).message,
      );
      return false;
    }
  }

  Future<bool> signInWithPassword(String login, String password) async {
    state = state.copyWith(busy: true, clearError: true);
    try {
      final token = await ref.read(apiProvider).passwordToken(login, password);
      return await signInWithToken(token);
    } catch (error) {
      state = state.copyWith(
        busy: false,
        error: ApiClient.describe(error).message,
      );
      return false;
    }
  }

  Future<bool> completeOidc(String cookie, String csrf) async {
    state = state.copyWith(busy: true, clearError: true);
    try {
      final token = await ref
          .read(apiProvider)
          .exchangeBrowserSession(
            cookie: cookie,
            csrf: csrf,
            serverUrl: state.serverUrl,
          );
      return await signInWithToken(token);
    } catch (error) {
      state = state.copyWith(
        busy: false,
        error: ApiClient.describe(error).message,
      );
      return false;
    }
  }

  /// Redeems the OIDC callback's one-time code for a browser session, then
  /// reuses [completeOidc] to mint and persist the device token.
  Future<bool> completeOidcWithCode(String code) async {
    if (state.serverUrl.isEmpty) {
      state = state.copyWith(busy: false, error: 'Connect to a server first');
      return false;
    }
    state = state.copyWith(busy: true, clearError: true);
    try {
      final handoff = await ref
          .read(apiProvider)
          .exchangeMobileCode(code: code, serverUrl: state.serverUrl);
      return await completeOidc(handoff.cookie, handoff.csrf);
    } catch (error) {
      state = state.copyWith(
        busy: false,
        error: ApiClient.describe(error).message,
      );
      return false;
    }
  }

  /// Shows an auth-flow error after the Custom Tab returns before the code
  /// exchange starts (for example a callback `error=` token).
  void reportError(String message) {
    state = state.copyWith(busy: false, error: message);
  }

  Future<bool> signInWithDemo() =>
      signInWithPassword(state.demoHandle, state.demoPassword);

  /// Enters the logged-out preview without persisting anything. The API is
  /// configured for the selected server but receives no bearer token.
  void startPreview() {
    final api = ref.read(apiProvider);
    api.configure(state.serverUrl);
    api.setToken(null);
    state = state.copyWith(preview: true, loading: false, clearError: true);
  }

  /// Leaves the preview and returns to onboarding.
  void stopPreview() {
    state = state.copyWith(preview: false, clearError: true);
  }

  /// Re-reads `/me` after a profile change such as a new avatar or a pinned
  /// favourite soda. Failures are ignored: the mutation itself already
  /// succeeded, and the next restore will pick the change up.
  Future<bool> refreshMe() async {
    if (state.token.isEmpty) return false;
    try {
      final me = await ref.read(apiProvider).me();
      state = state.copyWith(me: me);
      return true;
    } catch (_) {
      return false;
    }
  }

  Future<void> signOut() {
    final inFlight = _signOutFuture;
    if (inFlight != null) return inFlight;
    // Already signed out: nothing to clear, and this also stops a rejected
    // push-unregister request from triggering another round.
    if (state.token.isEmpty && state.me == null && !state.offline) {
      return Future.value();
    }
    final future = _signOut();
    _signOutFuture = future.whenComplete(() => _signOutFuture = null);
    return _signOutFuture!;
  }

  Future<void> _signOut() async {
    _retryTimer?.cancel();
    _retryAttempt = 0;
    final api = ref.read(apiProvider);
    // Best effort: when the token is still valid this starts the device
    // removal while the bearer header is available; sign-out never waits for
    // the network.
    unawaited(PushService.instance.signOut(api));
    await _storage.delete(key: _tokenKey);
    api.setToken(null);
    state = AuthState(
      loading: false,
      serverUrl: state.serverUrl,
      hasSavedServer: true,
      oidcEnabled: state.oidcEnabled,
      passwordFallback: state.passwordFallback,
      demoEnabled: state.demoEnabled,
      demoHandle: state.demoHandle,
      demoPassword: state.demoPassword,
    );
  }

  void clearError() => state = state.copyWith(clearError: true);

  static String csrfFromJson(String payload) {
    final decoded = jsonDecode(payload);
    if (decoded is Map<String, dynamic> && decoded['csrf'] is String) {
      return decoded['csrf'] as String;
    }
    return '';
  }
}
