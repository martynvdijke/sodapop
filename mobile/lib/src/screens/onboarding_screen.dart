import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../api/api_client.dart';
import '../auth/auth_controller.dart';
import '../auth/oidc_flow.dart';
import '../auth/server_defaults.dart';
import '../theme/soda_theme.dart';
import 'password_reset_screen.dart';
import 'register_screen.dart';

class OnboardingScreen extends ConsumerStatefulWidget {
  const OnboardingScreen({super.key});

  @override
  ConsumerState<OnboardingScreen> createState() => _OnboardingScreenState();
}

class _OnboardingScreenState extends ConsumerState<OnboardingScreen> {
  final _server = TextEditingController();
  final _token = TextEditingController();
  final _login = TextEditingController();
  final _password = TextEditingController();
  bool _showToken = false;
  bool _showPassword = false;
  bool _connected = false;

  @override
  void initState() {
    super.initState();
    final auth = ref.read(authProvider);
    // A stored server always wins; only a true first run falls back to the
    // hosted default (already the default value of AuthState.serverUrl).
    // The hosted instance is always the default. A stored server is used only
    // when the user explicitly connected to another one on a previous run.
    _server.text = auth.serverUrl.isEmpty ? defaultServerUrl : auth.serverUrl;
    _connected = auth.hasSavedServer && _server.text.isNotEmpty;
    if (!auth.hasSavedServer) {
      WidgetsBinding.instance.addPostFrameCallback((_) => _probeDefault());
    }
  }

  /// Probes the default instance once so first-run users can go straight to
  /// logging in. Connection details are only persisted after a successful
  /// sign-in, so this never overwrites a saved server URL.
  Future<void> _probeDefault() async {
    if (!mounted) return;
    final auth = ref.read(authProvider);
    if (auth.hasSavedServer || auth.serverUrl.isEmpty) return;
    final ok = await ref.read(authProvider.notifier).connect(auth.serverUrl);
    if (ok && mounted) setState(() => _connected = true);
  }

  @override
  void dispose() {
    _server.dispose();
    _token.dispose();
    _login.dispose();
    _password.dispose();
    super.dispose();
  }

  Future<void> _connect() async {
    final ok = await ref.read(authProvider.notifier).connect(_server.text);
    if (ok && mounted) setState(() => _connected = true);
  }

  Future<void> _oidc() async {
    final auth = ref.read(authProvider.notifier);
    final serverUrl = ref.read(authProvider).serverUrl;
    try {
      final raw = await ref.read(oidcBrowserAuthProvider)(
        '$serverUrl/auth/oidc/login?mobile=1',
        oidcCallbackScheme,
      );
      if (!mounted) return;
      final callback = parseOidcCallback(raw);
      if (!callback.isSuccess) {
        auth.reportError(oidcErrorMessage(callback.error!));
        return;
      }
      await auth.completeOidcWithCode(callback.code!);
    } on PlatformException catch (error) {
      if (error.code.toUpperCase() == 'CANCELED') return;
      if (!mounted) return;
      auth.reportError('Single sign-on did not complete. Please try again.');
    } catch (error) {
      if (!mounted) return;
      auth.reportError(ApiClient.describe(error).message);
    }
  }

  Future<void> _openRegister() async {
    final created = await RegisterScreen.open(context);
    if (!mounted || created != true) return;
    setState(() => _showPassword = true);
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(
        content: Text('Account created. Sign in with your email and password.'),
      ),
    );
  }

  Future<void> _openReset() => PasswordResetScreen.open(context);

  @override
  Widget build(BuildContext context) {
    final auth = ref.watch(authProvider);
    final theme = Theme.of(context);
    final link = TextButton.styleFrom(
      foregroundColor: theme.colorScheme.onSurface,
      textStyle: const TextStyle(fontWeight: FontWeight.w700),
      visualDensity: VisualDensity.compact,
      padding: const EdgeInsets.symmetric(horizontal: 8),
    );
    return Scaffold(
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(24, 40, 24, 32),
          children: [
            Container(
              width: 64,
              height: 64,
              decoration: const BoxDecoration(
                color: Soda.lime,
                shape: BoxShape.circle,
              ),
              child: const Icon(
                Icons.bolt_rounded,
                color: Soda.forest,
                size: 36,
              ),
            ),
            const SizedBox(height: 24),
            Text(
              'Sodapop',
              style: theme.textTheme.displaySmall?.copyWith(
                fontWeight: FontWeight.w800,
              ),
            ),
            const SizedBox(height: 8),
            Text(
              'A quiet place for loud fizz. Scan a can, rate it, and see what your friends are drinking.',
              style: theme.textTheme.bodyLarge?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
            const SizedBox(height: 32),
            Card(
              child: Padding(
                padding: const EdgeInsets.all(20),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text('Your server', style: theme.textTheme.titleMedium),
                    const SizedBox(height: 6),
                    Text(
                      'Use the default instance below, or enter another self-hosted Sodapop server.',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                    const SizedBox(height: 12),
                    TextField(
                      key: const Key('onboarding-server'),
                      controller: _server,
                      keyboardType: TextInputType.url,
                      autocorrect: false,
                      decoration: const InputDecoration(
                        hintText: 'https://soda.example.com',
                      ),
                      onSubmitted: (_) => _connect(),
                    ),
                    const SizedBox(height: 12),
                    SizedBox(
                      width: double.infinity,
                      child: OutlinedButton.icon(
                        onPressed: auth.busy ? null : _connect,
                        icon: const Icon(Icons.cable_rounded),
                        label: Text(_connected ? 'Check again' : 'Connect'),
                      ),
                    ),
                  ],
                ),
              ),
            ),
            if (_connected) ...[
              const SizedBox(height: 12),
              OutlinedButton.icon(
                onPressed: auth.busy
                    ? null
                    : () => ref.read(authProvider.notifier).startPreview(),
                icon: const Icon(Icons.visibility_outlined),
                label: const Text('Browse without signing in'),
              ),
              if (auth.demoEnabled) ...[
                const SizedBox(height: 12),
                FilledButton.icon(
                  onPressed: auth.busy
                      ? null
                      : () => ref.read(authProvider.notifier).signInWithDemo(),
                  icon: const Icon(Icons.science_outlined),
                  label: const Text('Try the demo account'),
                ),
                const SizedBox(height: 6),
                Text(
                  'Shared account @${auth.demoHandle} with password ${auth.demoPassword}. Anyone can post with it.',
                  textAlign: TextAlign.center,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.onSurfaceVariant,
                  ),
                ),
              ],
              const SizedBox(height: 20),
              if (auth.oidcEnabled) ...[
                FilledButton.icon(
                  onPressed: auth.busy ? null : _oidc,
                  icon: const Icon(Icons.lock_open_rounded),
                  label: const Text('Sign in with Authelia'),
                ),
                const SizedBox(height: 12),
              ],
              if (auth.passwordFallback) ...[
                OutlinedButton(
                  onPressed: () =>
                      setState(() => _showPassword = !_showPassword),
                  child: const Text('Use email and password'),
                ),
                const SizedBox(height: 4),
                Wrap(
                  alignment: WrapAlignment.center,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(
                      'New here?',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                    TextButton(
                      onPressed: auth.busy ? null : _openRegister,
                      style: link,
                      child: const Text('Create an account'),
                    ),
                    TextButton(
                      onPressed: auth.busy ? null : _openReset,
                      style: link,
                      child: const Text('Forgot password?'),
                    ),
                  ],
                ),
                if (_showPassword) ...[
                  const SizedBox(height: 12),
                  TextField(
                    controller: _login,
                    decoration: const InputDecoration(
                      hintText: 'Email or handle',
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _password,
                    obscureText: true,
                    decoration: const InputDecoration(hintText: 'Password'),
                  ),
                  const SizedBox(height: 8),
                  FilledButton(
                    onPressed: auth.busy
                        ? null
                        : () => ref
                              .read(authProvider.notifier)
                              .signInWithPassword(_login.text, _password.text),
                    child: const Text('Sign in'),
                  ),
                ],
              ],
              const SizedBox(height: 12),
              OutlinedButton(
                onPressed: () => setState(() => _showToken = !_showToken),
                child: const Text('Use a personal API token'),
              ),
              if (_showToken) ...[
                const SizedBox(height: 12),
                TextField(
                  controller: _token,
                  autocorrect: false,
                  decoration: const InputDecoration(hintText: 'sd_…'),
                ),
                const SizedBox(height: 8),
                FilledButton(
                  onPressed: auth.busy
                      ? null
                      : () => ref
                            .read(authProvider.notifier)
                            .signInWithToken(_token.text),
                  child: const Text('Use token'),
                ),
              ],
            ],
            if (auth.error != null) ...[
              const SizedBox(height: 16),
              Container(
                padding: const EdgeInsets.all(12),
                decoration: BoxDecoration(
                  color: theme.colorScheme.errorContainer,
                  borderRadius: BorderRadius.circular(12),
                ),
                child: Text(
                  auth.error!,
                  style: TextStyle(color: theme.colorScheme.onErrorContainer),
                ),
              ),
            ],
            const SizedBox(height: 24),
            Text(
              'Tokens are stored in Android encrypted storage. The app never sends your password anywhere except your own server.',
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
