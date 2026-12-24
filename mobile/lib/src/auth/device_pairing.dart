import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

/// A failure in the device pairing protocol or its response shape.
class DevicePairingException implements Exception {
  const DevicePairingException(this.message, {this.code});

  final String message;
  final String? code;

  @override
  String toString() => message;
}

/// The response from `POST /auth/device/start`.
class PairingStart {
  const PairingStart({
    required this.deviceCode,
    required this.userCode,
    required this.verificationUri,
    required this.verificationUriComplete,
    required this.expiresIn,
    required this.interval,
  });

  final String deviceCode;
  final String userCode;
  final String verificationUri;
  final String verificationUriComplete;
  final int expiresIn;
  final int interval;

  factory PairingStart.fromJson(Map<String, dynamic> json) {
    final deviceCode = _string(json['device_code']).trim();
    final userCode = _string(json['user_code']).trim();
    final verificationUri = _string(json['verification_uri']).trim();
    final complete = _string(json['verification_uri_complete']).trim();
    final expiresIn = _int(json['expires_in']);
    final interval = _int(json['interval']);
    if (deviceCode.isEmpty ||
        !_userCodePattern.hasMatch(userCode) ||
        verificationUri.isEmpty ||
        expiresIn == null ||
        expiresIn <= 0 ||
        interval == null ||
        interval <= 0) {
      throw const DevicePairingException(
        'The server returned an invalid pairing response',
      );
    }
    return PairingStart(
      deviceCode: deviceCode,
      userCode: userCode,
      verificationUri: verificationUri,
      verificationUriComplete: complete.isNotEmpty
          ? complete
          : '$verificationUri?code=$userCode',
      expiresIn: expiresIn,
      interval: interval,
    );
  }
}

final _userCodePattern = RegExp(r'^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{6}$');

/// The account returned with an approved pairing.
class PairingUser {
  const PairingUser({
    this.id = '',
    this.name = '',
    this.username = '',
    this.email = '',
    this.role = '',
  });

  final String id;
  final String name;
  final String username;
  final String email;
  final String role;

  factory PairingUser.fromJson(Map<String, dynamic> json) {
    String pick(List<Object?> values) {
      for (final value in values) {
        final text = _string(value).trim();
        if (text.isNotEmpty) return text;
      }
      return '';
    }

    return PairingUser(
      id: _string(json['id']),
      name: pick([json['name'], json['display_name'], json['username']]),
      username: pick([json['username'], json['handle']]),
      email: _string(json['email']),
      role: _string(json['role']),
    );
  }
}

/// One typed result from `POST /auth/device/poll`.
sealed class PairingPollResult {
  const PairingPollResult();
}

class PairingPending extends PairingPollResult {
  const PairingPending();
}

class PairingSlowDown extends PairingPollResult {
  const PairingSlowDown(this.retryAfterSeconds);

  final int retryAfterSeconds;
}

class PairingApproved extends PairingPollResult {
  const PairingApproved({
    required this.token,
    this.tokenType = 'Bearer',
    this.expiresIn = 0,
    this.user,
  });

  final String token;
  final String tokenType;
  final int expiresIn;
  final PairingUser? user;
}

class PairingFailed extends PairingPollResult {
  const PairingFailed({required this.code, required this.message});

  final String code;
  final String message;
}

String _string(Object? value) => value == null ? '' : '$value';

int? _int(Object? value) =>
    value is num ? value.toInt() : int.tryParse('${value ?? ''}');

Map<String, dynamic>? _rootMap(Object? body) {
  if (body is! Map) return null;
  final map = body.cast<String, dynamic>();
  final data = map['data'];
  if (data is Map) return data.cast<String, dynamic>();
  return map;
}

String _errorCode(Map<String, dynamic>? map) {
  final error = map?['error'];
  if (error is String) return error;
  if (error is Map) return _string(error['code']);
  return '';
}

String _errorDescription(Map<String, dynamic>? map) {
  final description = map?['error_description'];
  if (description is String && description.isNotEmpty) return description;
  final error = map?['error'];
  if (error is Map) return _string(error['message']);
  return '';
}

final devicePairingClientProvider = Provider<DevicePairingClient>(
  (ref) => DevicePairingClient(),
);

typedef PairingBrowserLauncher = Future<bool> Function(String url);

/// Opens the verification page in the system browser. Tests override this
/// provider instead of invoking the native plugin.
final pairingBrowserLauncherProvider = Provider<PairingBrowserLauncher>((ref) {
  return (url) async {
    final uri = Uri.tryParse(url);
    if (uri == null) return false;
    return launchUrl(uri, mode: LaunchMode.externalApplication);
  };
});

/// Client for the Device Pairing v1 JSON endpoints.
class DevicePairingClient {
  DevicePairingClient({Dio? dio})
    : _dio =
          dio ??
          Dio(
            BaseOptions(
              connectTimeout: const Duration(seconds: 10),
              receiveTimeout: const Duration(seconds: 25),
              headers: {
                'Accept': 'application/json',
                'User-Agent': 'sodapop-android',
              },
            ),
          );

  final Dio _dio;

  String _base(String serverUrl) => serverUrl.replaceFirst(RegExp(r'/+$'), '');

  Options _options() => Options(
    headers: const {'Accept': 'application/json'},
    validateStatus: (_) => true,
  );

  Future<PairingStart> start(String serverUrl, {String? deviceName}) async {
    final name = deviceName?.trim() ?? '';
    final response = await _dio.post<dynamic>(
      '${_base(serverUrl)}/auth/device/start',
      data: <String, dynamic>{if (name.isNotEmpty) 'device_name': name},
      options: _options(),
    );
    final map = _rootMap(response.data);
    if (response.statusCode != 200 || map == null) {
      final description = _errorDescription(map);
      throw DevicePairingException(
        description.isNotEmpty
            ? description
            : 'Could not start device pairing. Try again.',
        code: _errorCode(map).isEmpty ? null : _errorCode(map),
      );
    }
    try {
      return PairingStart.fromJson(map);
    } on DevicePairingException catch (error) {
      throw DevicePairingException(error.message, code: error.code);
    }
  }

  Future<PairingPollResult> poll(String serverUrl, String deviceCode) async {
    final response = await _dio.post<dynamic>(
      '${_base(serverUrl)}/auth/device/poll',
      data: {'device_code': deviceCode},
      options: _options(),
    );
    final status = response.statusCode ?? 0;
    final map = _rootMap(response.data);
    if (status == 200) {
      final token = _string(map?['token']).trim();
      if (map == null || token.isEmpty) {
        return const PairingFailed(
          code: 'invalid_response',
          message: 'The server returned an invalid pairing response',
        );
      }
      final userRaw = map['user'];
      final expiresIn = _int(map['expires_in']) ?? 0;
      final user = userRaw is Map
          ? PairingUser.fromJson(userRaw.cast<String, dynamic>())
          : null;
      return PairingApproved(
        token: token,
        tokenType: _string(map['token_type']).trim().isEmpty
            ? 'Bearer'
            : _string(map['token_type']).trim(),
        expiresIn: expiresIn,
        user: user,
      );
    }
    final code = _errorCode(map);
    final description = _errorDescription(map);
    if (status == 400) {
      switch (code) {
        case 'authorization_pending':
          return const PairingPending();
        case 'slow_down':
          final retryRaw = response.headers['retry-after']?.first;
          final retry = int.tryParse(retryRaw ?? '') ?? 5;
          return PairingSlowDown(retry > 0 ? retry : 5);
        case 'access_denied':
          return const PairingFailed(
            code: 'access_denied',
            message: 'Sign-in was declined on the approving device.',
          );
        case 'expired_token':
          return const PairingFailed(
            code: 'expired_token',
            message: 'This code has expired. Start again for a new code.',
          );
        case 'invalid_grant':
          return const PairingFailed(
            code: 'invalid_grant',
            message:
                'This code is no longer valid. Start again for a new code.',
          );
        default:
          return PairingFailed(
            code: code.isEmpty ? 'invalid_response' : code,
            message: description.isNotEmpty
                ? description
                : 'Could not complete device pairing.',
          );
      }
    }
    if (status == 429) {
      return PairingFailed(
        code: 'rate_limited',
        message: description.isNotEmpty
            ? description
            : 'Too many attempts. Try again later.',
      );
    }
    return PairingFailed(
      code: code.isEmpty ? 'http_$status' : code,
      message: description.isNotEmpty
          ? description
          : 'Could not complete device pairing.',
    );
  }
}
