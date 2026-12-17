import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_web_auth_2/flutter_web_auth_2.dart';

const oidcCallbackScheme = 'sodapop';
const oidcCallbackHost = 'auth';

typedef OidcBrowserAuth =
    Future<String> Function(String url, String callbackScheme);

/// Platform hook for the system-browser Custom Tab flow. Tests override this
/// provider instead of invoking the native plugin.
final oidcBrowserAuthProvider = Provider<OidcBrowserAuth>((ref) {
  return (url, callbackScheme) =>
      FlutterWebAuth2.authenticate(url: url, callbackUrlScheme: callbackScheme);
});

class OidcCallbackResult {
  const OidcCallbackResult._({this.code, this.error});

  final String? code;
  final String? error;

  bool get isSuccess => code != null && error == null;
}

/// Parses the sodapop://auth callback into either a one-time code or an
/// error token from the OIDC callback.
OidcCallbackResult parseOidcCallback(String raw) {
  final uri = Uri.tryParse(raw);
  if (uri == null ||
      uri.scheme != oidcCallbackScheme ||
      uri.host != oidcCallbackHost) {
    return const OidcCallbackResult._(error: 'invalid_callback');
  }
  final error = uri.queryParameters['error'];
  if (error != null && error.isNotEmpty) {
    return OidcCallbackResult._(error: error);
  }
  final code = uri.queryParameters['code'];
  if (code == null || code.isEmpty) {
    return const OidcCallbackResult._(error: 'missing_code');
  }
  return OidcCallbackResult._(code: code);
}

String oidcErrorMessage(String code) {
  switch (code) {
    case 'oidc_email':
      return 'Your Authelia account needs a verified email address.';
    case 'oidc_inactive':
      return 'This account is disabled.';
    case 'oidc_state':
      return 'Sign-in could not be verified. Please try again.';
    case 'oidc_handoff':
      return 'Sign-in could not be handed to the app. Please try again.';
    case 'oidc_disabled':
      return 'Single sign-on is not available on this server.';
    case 'invalid_callback':
      return 'Sign-in returned an unexpected response.';
    case 'missing_code':
      return 'Sign-in did not return a code.';
    default:
      return 'Single sign-on did not complete. Please try again.';
  }
}
