import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:dio/dio.dart';

import '../utils/url.dart';
import 'models.dart';

class ApiException implements Exception {
  ApiException(this.message, {this.statusCode, this.code});

  final String message;
  final int? statusCode;

  /// The server's machine-readable error code (for example
  /// `edit_window_closed`), when the response body carried one.
  final String? code;

  @override
  String toString() => message;
}

/// Session material returned by the OIDC mobile code exchange.
class MobileOidcSession {
  const MobileOidcSession({
    required this.session,
    required this.csrf,
    required this.cookie,
  });

  final String session;
  final String csrf;
  final String cookie;
}

class ApiClient {
  /// [dio] exists so tests can supply an adapter; production callers use the
  /// default client configured by [configure].
  ApiClient({Dio? dio})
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
          ) {
    // One place detects a rejected credential. 401 and 403 mean the bearer
    // token no longer identifies a session, so it is dropped here and the
    // listener (the auth controller) tears the session down in the app.
    _dio.interceptors.add(
      InterceptorsWrapper(
        onError: (error, handler) {
          final status = error.response?.statusCode;
          if (status == 401 || status == 403) {
            _token = null;
            onUnauthorized?.call();
          }
          handler.next(error);
        },
      ),
    );
  }

  final Dio _dio;
  String? _server;
  String? _token;

  /// Called once per rejected (401/403) response, after the bearer token has
  /// been cleared. The auth controller uses it to sign the session out.
  void Function()? onUnauthorized;

  /// The follow-list endpoint's default and maximum page sizes.
  static const int _followPageSize = 20;
  static const int _followMaxPageSize = 50;

  bool get configured => _server != null;
  String? get server => _server;

  /// Absolute URL for a stored media row.
  String mediaUrl(String id) => '${_server ?? ''}/api/v1/media/$id';

  /// Absolute URL for a public preview image. Public media never needs a
  /// bearer token, so [Image.network] can fetch it directly.
  String publicMediaUrl(String id) =>
      '${_server ?? ''}/api/v1/public/media/$id';

  /// Bearer headers for an authenticated image fetch; empty when signed out.
  Map<String, String> get imageHeaders {
    final token = _token;
    return token == null ? const {} : {'Authorization': 'Bearer $token'};
  }

  void configure(String serverUrl, {String? token}) {
    _server = serverUrl;
    _token = token;
    _dio.options.baseUrl = '$serverUrl/';
  }

  void setToken(String? token) => _token = token;

  Options _options({
    bool auth = true,
    String? idempotencyKey,
    ResponseType? responseType,
  }) {
    final headers = <String, String>{'traceparent': _traceparent()};
    if (auth && _token != null) headers['Authorization'] = 'Bearer $_token';
    if (idempotencyKey != null) headers['Idempotency-Key'] = idempotencyKey;
    return Options(headers: headers, responseType: responseType);
  }

  String _traceparent() {
    final random = Random.secure();
    String hex(int bytes) => List.generate(
      bytes,
      (_) => random.nextInt(256).toRadixString(16).padLeft(2, '0'),
    ).join();
    return '00-${hex(16)}-${hex(8)}-01';
  }

  dynamic _data(Response<dynamic> response) {
    final body = response.data;
    if (body is Map<String, dynamic>) return body['data'];
    throw ApiException(
      'Unexpected response from the server',
      statusCode: response.statusCode,
    );
  }

  /// Normalises a collection response. Most endpoints return a bare list under
  /// `data`; a few wrap it in `items` or `results`.
  List<dynamic> _rows(dynamic data) {
    if (data is List) return data;
    if (data is Map) {
      final items = data['items'] ?? data['results'];
      if (items is List) return items;
    }
    return const [];
  }

  Future<T> _guard<T>(Future<T> Function() request) async {
    try {
      return await request();
    } catch (error) {
      throw ApiClient.describe(error);
    }
  }

  Future<AuthStatus> oidcStatus() async {
    final response = await _dio.get<dynamic>(
      'api/v1/auth/oidc/status',
      options: _options(auth: false),
    );
    return AuthStatus.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  }

  /// Issues a short-lived Cast stream link for [mediaId]. Requires read scope;
  /// the server checks the same visibility rules as media downloads.
  Future<CastLink> createCastLink(String mediaId) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/cast/links',
      data: {'media_id': mediaId},
      options: _options(),
    );
    return CastLink.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  /// Public registration and sign-in capabilities.
  Future<AuthConfig> authConfig() async {
    final response = await _dio.get<dynamic>(
      'api/v1/auth/config',
      options: _options(auth: false),
    );
    return AuthConfig.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  }

  /// Creates a local account. The server answers `created` or
  /// `verification_sent` depending on its email policy.
  Future<RegistrationResult> register({
    required String email,
    required String handle,
    required String displayName,
    required String password,
  }) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/auth/register',
      data: {
        'email': email,
        'handle': handle,
        'display_name': displayName,
        'password': password,
      },
      options: _options(auth: false),
    );
    return RegistrationResult.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> verifyEmail(String token) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/auth/verify',
      data: {'token': token},
      options: _options(auth: false),
    );
  });

  /// Always answers 202, even for an unknown address.
  Future<void> resendVerification(String email) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/auth/verify/resend',
      data: {'email': email},
      options: _options(auth: false),
    );
  });

  /// Always answers 202, even for an unknown address.
  Future<void> requestPasswordReset(String email) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/auth/password/reset',
      data: {'email': email},
      options: _options(auth: false),
    );
  });

  Future<void> confirmPasswordReset(String token, String newPassword) =>
      _guard(() async {
        await _dio.post<dynamic>(
          'api/v1/auth/password/reset/confirm',
          data: {'token': token, 'new_password': newPassword},
          options: _options(auth: false),
        );
      });

  Future<Me> me({String? tokenOverride}) async {
    final old = _token;
    if (tokenOverride != null) _token = tokenOverride;
    try {
      final response = await _dio.get<dynamic>(
        'api/v1/me',
        options: _options(),
      );
      return Me.fromJson((_data(response) as Map).cast<String, dynamic>());
    } finally {
      // Never put a rejected token back after the interceptor cleared it.
      if (tokenOverride != null) _token = old;
    }
  }

  /// Uploads a profile picture. The server caps the file size and accepts
  /// JPEG, PNG, WebP or GIF bytes. Returns the new absolute avatar URL.
  Future<String?> uploadAvatar({
    required List<int> bytes,
    required String filename,
    String mimeType = 'image/jpeg',
  }) => _guard(() async {
    final form = FormData();
    form.files.add(
      MapEntry(
        'avatar',
        MultipartFile.fromBytes(
          Uint8List.fromList(bytes),
          filename: filename,
          contentType: _mediaType(mimeType),
        ),
      ),
    );
    final response = await _dio.post<dynamic>(
      'api/v1/me/avatar',
      data: form,
      options: _options(),
    );
    final data = (_data(response) as Map).cast<String, dynamic>();
    final url = '${data['avatar_url'] ?? ''}';
    return url.isEmpty ? null : url;
  });

  Future<void> deleteAvatar() => _guard(() async {
    await _dio.delete<dynamic>('api/v1/me/avatar', options: _options());
  });

  /// Pins a drink as the viewer's favourite. Returns the pinned drink, or null
  /// when the server answered without one.
  Future<FavouriteDrink?> setFavouriteDrink(int drinkId) => _guard(() async {
    final response = await _dio.put<dynamic>(
      'api/v1/me/favourite-drink',
      data: {'drink_id': drinkId},
      options: _options(),
    );
    final data = (_data(response) as Map).cast<String, dynamic>();
    final drink = data['favourite_drink'];
    if (drink is! Map) return null;
    return FavouriteDrink.fromJson(drink.cast<String, dynamic>());
  });

  Future<void> clearFavouriteDrink() => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/me/favourite-drink',
      options: _options(),
    );
  });

  Future<String> passwordToken(String login, String password) async {
    final response = await _dio.post<dynamic>(
      'api/v1/auth/token',
      data: {'login': login, 'password': password, 'name': 'Android app'},
      options: _options(auth: false),
    );
    final data = (_data(response) as Map).cast<String, dynamic>();
    return '${data['token']}';
  }

  /// Redeems the one-time OIDC callback code for a browser session + CSRF.
  Future<MobileOidcSession> exchangeMobileCode({
    required String code,
    required String serverUrl,
  }) => _guard(() async {
    final base = serverUrl.endsWith('/')
        ? serverUrl.substring(0, serverUrl.length - 1)
        : serverUrl;
    final response = await _dio.post<dynamic>(
      '$base/api/v1/auth/mobile/exchange',
      data: {'code': code},
      options: _options(auth: false),
    );
    final data = _data(response);
    if (data is! Map) {
      throw ApiException('Could not complete sign-in');
    }
    final map = data.cast<String, dynamic>();
    final session = map['session'];
    final csrf = map['csrf'];
    final cookie = map['cookie'];
    if (session is! String ||
        session.isEmpty ||
        csrf is! String ||
        csrf.isEmpty ||
        cookie is! String ||
        !cookie.startsWith('sd_session=')) {
      throw ApiException('Could not complete sign-in');
    }
    return MobileOidcSession(session: session, csrf: csrf, cookie: cookie);
  });

  /// Exchanges the OIDC browser session cookie for a personal API token.
  Future<String> exchangeBrowserSession({
    required String cookie,
    required String csrf,
    required String serverUrl,
  }) async {
    final response = await Dio().post<dynamic>(
      '$serverUrl/api/v1/auth/mobile-token',
      options: Options(
        headers: {
          'Cookie': cookie,
          'X-CSRF-Token': csrf,
          'Accept': 'application/json',
        },
      ),
    );
    final body = response.data;
    final data = body is Map<String, dynamic> ? body['data'] : null;
    if (data is! Map || data['token'] == null) {
      throw ApiException('Could not create a device token');
    }
    return '${data['token']}';
  }

  Future<List<FeedItem>> feed({int limit = 30}) => _fetchFeed(limit: limit);

  /// Your own pours plus people you follow, without accepted friends who are
  /// not followed. Mirrors the web home "Following" tab through `tab=following`.
  Future<List<FeedItem>> feedFollowing({int limit = 30}) =>
      _fetchFeed(limit: limit, tab: 'following');

  Future<List<FeedItem>> _fetchFeed({required int limit, String? tab}) =>
      _guard(() async {
        final response = await _dio.get<dynamic>(
          'api/v1/feed',
          queryParameters: {'limit': limit, 'tab': ?tab},
          options: _options(),
        );
        final rows = _data(response);
        return (rows as List)
            .map((e) => FeedItem.fromJson((e as Map).cast<String, dynamic>()))
            .toList();
      });

  /// Newest public pours from people who opted into a public profile. This is
  /// the logged-out preview and never sends a bearer token.
  Future<List<FeedItem>> publicFeed({int limit = 20, String? before}) =>
      _guard(() async {
        final response = await _dio.get<dynamic>(
          'api/v1/public/feed',
          queryParameters: {
            'limit': limit,
            if (before != null && before.isNotEmpty) 'before': before,
          },
          options: _options(auth: false),
        );
        final rows = _data(response);
        return (rows as List)
            .map((e) => FeedItem.fromJson((e as Map).cast<String, dynamic>()))
            .toList();
      });

  /// The logged-out directory of opted-in public profiles.
  Future<List<PublicPerson>> publicPeople({int limit = 24}) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/public/people',
      queryParameters: {'limit': limit},
      options: _options(auth: false),
    );
    final rows = _data(response);
    return (rows as List)
        .map((e) => PublicPerson.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  });

  /// One opted-in public profile header.
  Future<PublicProfile> publicUser(String handle) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/public/users/${Uri.encodeComponent(handle)}',
      options: _options(auth: false),
    );
    return PublicProfile.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// One page of public check-ins for an opted-in profile.
  Future<List<FeedItem>> publicUserCheckins(
    String handle, {
    int limit = 20,
    String? before,
    String? from,
    String? to,
    int? ratingMin,
    int? ratingMax,
    int? minLikes,
    bool? hasPhoto,
    String? visibility,
    String? sort,
    int? page,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/public/users/${Uri.encodeComponent(handle)}/checkins',
      queryParameters: _checkinQuery(
        limit: limit,
        before: before,
        from: from,
        to: to,
        ratingMin: ratingMin,
        ratingMax: ratingMax,
        minLikes: minLikes,
        hasPhoto: hasPhoto,
        visibility: visibility,
        sort: sort,
        page: page,
      ),
      options: _options(auth: false),
    );
    final rows = _data(response);
    return (rows as List)
        .map((e) => FeedItem.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  });

  /// A single public check-in without viewer capabilities.
  Future<FeedItem> publicCheckin(String id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/public/checkins/${Uri.encodeComponent(id)}',
      options: _options(auth: false),
    );
    return FeedItem.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  /// One page of pours around a point. The coordinates are used for this
  /// request only; the server neither stores nor echoes them. `radius` is in
  /// kilometres (0.1–25) and `limit` is capped at 50 by the server.
  Future<NearbyPage> nearby({
    required double lat,
    required double lng,
    double radiusKm = 2,
    int limit = 20,
    String? before,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/feed/nearby',
      queryParameters: {
        'lat': lat,
        'lng': lng,
        'radius': radiusKm,
        'limit': limit,
        if (_trimmed(before) != null) 'before': _trimmed(before),
      },
      options: _options(),
    );
    final body = response.data;
    if (body is! Map) {
      throw ApiException(
        'Unexpected response from the server',
        statusCode: response.statusCode,
      );
    }
    return NearbyPage.fromJson(body.cast<String, dynamic>());
  });

  Future<List<Drink>> search(String query, {String? style}) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/search',
      queryParameters: {'q': query, 'style': ?style},
      options: _options(),
    );
    final rows = _data(response);
    return (rows as List)
        .map((e) => Drink.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  });

  Future<BarcodeResult> barcode(String gtin) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/barcodes/$gtin',
      options: _options(),
    );
    return BarcodeResult.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Attaches [gtin] to [drinkSlug]. [symbology] is one of `ean8`, `upca`,
  /// `ean13`, `gtin14`, or empty when unknown.
  ///
  /// Answers true for a newly attached code (201) and false when it was
  /// already on the drink (200). A code held by another drink throws an
  /// [ApiException] with code `barcode_taken` whose message names that drink;
  /// an invalid code is `invalid_barcode` and the rate limit is `rate_limited`.
  Future<bool> contributeBarcode(
    String drinkSlug, {
    required String gtin,
    String symbology = '',
  }) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/drinks/${Uri.encodeComponent(drinkSlug)}/barcodes',
      data: {'gtin': gtin.trim(), 'symbology': symbology.trim()},
      options: _options(),
    );
    // The response is flat: {"gtin": ..., "created": true|false}.
    final body = response.data;
    if (body is Map && body['created'] is bool) {
      return body['created'] as bool;
    }
    return response.statusCode == 201;
  });

  /// One drink's full detail: nutrition, flavour notes, aliases and rating.
  Future<Drink> drink(String slug) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/drinks/${Uri.encodeComponent(slug)}',
      options: _options(),
    );
    return Drink.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  /// Adds a soda to the shared catalog.
  ///
  /// The server deduplicates by barcode first, then by name, volume, container
  /// and brand. It answers 201 for a new provisional drink and 200 for an
  /// existing equivalent, which [DrinkCreation.created] preserves.
  Future<DrinkCreation> createDrink({
    required String name,
    String brand = '',
    String styleSlug = '',
    String container = 'can',
    int volumeMl = 355,
    String beverageType = 'soda',
    double abvPercent = 0,
    String sweetener = '',
    String carbonation = '',
    String acid = '',
    String barcode = '',
    String description = '',
  }) => _guard(() async {
    final code = _trimmed(barcode);
    final response = await _dio.post<dynamic>(
      'api/v1/drinks',
      data: {
        'name': name.trim(),
        'brand': brand.trim(),
        'style_slug': styleSlug.trim(),
        'container': container,
        'volume_ml': volumeMl,
        'beverage_type': beverageType,
        'abv_percent': abvPercent,
        'sweetener': sweetener,
        'carbonation': carbonation,
        'acid': acid,
        'barcode': ?code,
        'description': description.trim(),
      },
      options: _options(),
    );
    return DrinkCreation.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
      created: response.statusCode == 201,
    );
  });

  Future<List<DrinkImage>> drinkImages(String slug) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/drinks/${Uri.encodeComponent(slug)}/images',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => DrinkImage.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  /// Uploads one gallery image. The server caps the file at 25 MiB and accepts
  /// JPEG, PNG, WebP or GIF bytes.
  Future<DrinkImage> uploadDrinkImage(
    String slug, {
    required File file,
    String attribution = '',
  }) => _guard(() async {
    final form = FormData();
    final credit = attribution.trim();
    if (credit.isNotEmpty) form.fields.add(MapEntry('attribution', credit));
    form.files.add(MapEntry('image', await MultipartFile.fromFile(file.path)));
    final response = await _dio.post<dynamic>(
      'api/v1/drinks/${Uri.encodeComponent(slug)}/images',
      data: form,
      options: _options(),
    );
    return DrinkImage.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> setDrinkImagePrimary(int id) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/drinks/images/$id/primary',
      options: _options(),
    );
  });

  Future<void> deleteDrinkImage(int id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/drinks/images/$id', options: _options());
  });

  /// The signed-in user's own check-ins, newest first by default.
  ///
  /// Filter values that are null or blank are omitted. [hasPhoto] sends
  /// `has_photo=1` only when true. [sort] is one of `newest`, `oldest`,
  /// `rating_high`, `rating_low` or `likes`; the server rejects others.
  Future<CheckinPage> myCheckins({
    int limit = 20,
    String? before,
    String? from,
    String? to,
    int? ratingMin,
    int? ratingMax,
    int? minLikes,
    bool? hasPhoto,
    String? visibility,
    String? sort,
    int? page,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/checkins',
      queryParameters: _checkinQuery(
        limit: limit,
        before: before,
        from: from,
        to: to,
        ratingMin: ratingMin,
        ratingMax: ratingMax,
        minLikes: minLikes,
        hasPhoto: hasPhoto,
        visibility: visibility,
        sort: sort,
        page: page,
      ),
      options: _options(),
    );
    return _checkinPage(response);
  });

  /// A friend's check-ins. Non-friends return 404 by design.
  Future<CheckinPage> userCheckins(
    String handle, {
    int limit = 20,
    String? before,
    String? from,
    String? to,
    int? ratingMin,
    int? ratingMax,
    int? minLikes,
    bool? hasPhoto,
    String? visibility,
    String? sort,
    int? page,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/users/${Uri.encodeComponent(handle)}/checkins',
      queryParameters: _checkinQuery(
        limit: limit,
        before: before,
        from: from,
        to: to,
        ratingMin: ratingMin,
        ratingMax: ratingMax,
        minLikes: minLikes,
        hasPhoto: hasPhoto,
        visibility: visibility,
        sort: sort,
        page: page,
      ),
      options: _options(),
    );
    return _checkinPage(response);
  });

  CheckinPage _checkinPage(Response<dynamic> response) {
    final body = response.data;
    if (body is! Map) {
      throw ApiException(
        'Unexpected response from the server',
        statusCode: response.statusCode,
      );
    }
    return CheckinPage.fromJson(body.cast<String, dynamic>());
  }

  static Map<String, dynamic> _checkinQuery({
    int limit = 20,
    String? before,
    String? from,
    String? to,
    int? ratingMin,
    int? ratingMax,
    int? minLikes,
    bool? hasPhoto,
    String? visibility,
    String? sort,
    int? page,
  }) => {
    'limit': limit,
    'before': ?_trimmed(before),
    'from': ?_trimmed(from),
    'to': ?_trimmed(to),
    'rating_min': ?ratingMin,
    'rating_max': ?ratingMax,
    'min_likes': ?minLikes,
    if (hasPhoto == true) 'has_photo': 1,
    'visibility': ?_trimmed(visibility),
    'sort': ?_trimmed(sort),
    'page': ?page,
  };

  static Map<String, dynamic> _page(int limit, String? before) => {
    'limit': limit,
    if (_trimmed(before) != null) 'before': _trimmed(before),
  };

  Future<FriendsDirectory> friends() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/friends',
      options: _options(),
    );
    return FriendsDirectory.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> sendFriendRequest(String handle) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/friends/requests',
      data: {'handle': handle},
      options: _options(),
    );
  });

  Future<List<FeedItem>> savedCheckins({int limit = 20, String? before}) =>
      _guard(() async {
        final response = await _dio.get<dynamic>(
          'api/v1/me/saved',
          queryParameters: _page(limit, before),
          options: _options(),
        );
        return _rows(_data(response))
            .whereType<Map>()
            .map((row) => FeedItem.fromJson(row.cast<String, dynamic>()))
            .toList();
      });

  Future<void> saveCheckin(String id) => _guard(() async {
    await _dio.post<dynamic>('api/v1/checkins/$id/save', options: _options());
  });

  Future<void> unsaveCheckin(String id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/checkins/$id/save', options: _options());
  });

  /// Base-relative URL for a video's poster frame.
  String posterUrl(String mediaId) => '${_server ?? ''}/media/$mediaId/poster';

  /// Uploads a venue photo or menu. `kind` is `photo` or `menu`.
  Future<VenueMedia> uploadVenueMedia(
    int venueId, {
    required File file,
    String kind = 'photo',
    String label = '',
  }) => _guard(() async {
    final form = FormData();
    form.fields.add(MapEntry('kind', kind));
    final caption = label.trim();
    if (caption.isNotEmpty) form.fields.add(MapEntry('label', caption));
    form.files.add(MapEntry('image', await MultipartFile.fromFile(file.path)));
    final response = await _dio.post<dynamic>(
      'api/v1/venues/$venueId/media',
      data: form,
      options: _options(),
    );
    return VenueMedia.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> deleteVenueMedia(String id) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/venues/media/${Uri.encodeComponent(id)}',
      options: _options(),
    );
  });

  /// Creates a check-in. A [photo] switches the request to `multipart/form-data`
  /// with the bytes in the `image` field; without one the JSON body is unchanged.
  /// Returns the check-in id; an idempotent replay returns the original row's id.
  Future<String> createCheckin({
    required int drinkId,
    int? rating,
    String note = '',
    int? venueId,
    String? serving,
    String prepMethod = 'none',
    String prepNote = '',
    String? visibility,
    String? idempotencyKey,
    Uint8List? photo,
    String? photoFilename,
    String? photoMime,
    double? lat,
    double? lng,
    bool atHome = false,
    List<String> friendIds = const [],
    int? priceCents,
    String? priceCurrency,
  }) => _guard(() async {
    final key = idempotencyKey ?? newIdempotencyKey();
    final ratingValue = rating == null ? null : rating / 4;
    final noteText = note.trim();
    final servingText = _trimmed(serving);
    final prepMethodText = _trimmed(prepMethod);
    final prepNoteText = _trimmed(prepNote);
    final hasPrep =
        prepMethodText != null && prepMethodText.toLowerCase() != 'none';
    final visibilityText = _trimmed(visibility);
    final priceCurrencyText = _trimmed(priceCurrency);
    // At home is a place of its own: no coordinates and no venue id may ride
    // along with it. Otherwise the server rejects one coordinate without the
    // other, so send neither.
    final sendsPlace = !atHome;
    final placeVenueId = atHome ? null : venueId;
    final hasLocation = sendsPlace && lat != null && lng != null;
    final tagged = friendIds
        .map((id) => id.trim())
        .where((id) => id.isNotEmpty)
        .toList();

    if (photo == null) {
      final payload = <String, dynamic>{
        'drink_id': drinkId,
        'venue_id': ?placeVenueId,
        'serving': ?servingText,
        'visibility': ?visibilityText,
        if (atHome) 'at_home': true,
      };
      if (hasLocation) {
        payload['lat'] = lat;
        payload['lng'] = lng;
      }
      if (ratingValue != null) payload['rating'] = ratingValue;
      if (noteText.isNotEmpty) payload['note'] = noteText;
      if (hasPrep) payload['prep_method'] = prepMethodText;
      if (prepNoteText != null) payload['prep_note'] = prepNoteText;
      if (priceCents != null) payload['price_cents'] = priceCents;
      if (priceCurrencyText != null) {
        payload['price_currency'] = priceCurrencyText;
      }
      if (tagged.isNotEmpty) payload['friend_ids'] = tagged;
      final response = await _dio.post<dynamic>(
        'api/v1/checkins',
        data: payload,
        options: _options(idempotencyKey: key),
      );
      return _createdId(response);
    }

    // Dio owns the multipart boundary and Content-Type; setting it here would
    // strip the boundary.
    final form = FormData();
    form.fields.add(MapEntry('drink_id', '$drinkId'));
    if (atHome) form.fields.add(const MapEntry('at_home', 'true'));
    if (placeVenueId != null) {
      form.fields.add(MapEntry('venue_id', '$placeVenueId'));
    }
    if (ratingValue != null) {
      form.fields.add(MapEntry('rating', '$ratingValue'));
    }
    if (noteText.isNotEmpty) form.fields.add(MapEntry('note', noteText));
    if (prepMethodText != null && prepMethodText.toLowerCase() != 'none') {
      form.fields.add(MapEntry('prep_method', prepMethodText));
    }
    if (prepNoteText != null) {
      form.fields.add(MapEntry('prep_note', prepNoteText));
    }
    if (servingText != null) form.fields.add(MapEntry('serving', servingText));
    if (visibilityText != null) {
      form.fields.add(MapEntry('visibility', visibilityText));
    }
    if (priceCents != null) {
      form.fields.add(MapEntry('price_cents', '$priceCents'));
    }
    if (priceCurrencyText != null) {
      form.fields.add(MapEntry('price_currency', priceCurrencyText));
    }
    if (hasLocation) {
      form.fields.add(MapEntry('lat', '$lat'));
      form.fields.add(MapEntry('lng', '$lng'));
    }
    for (final id in tagged) {
      form.fields.add(MapEntry('friend_ids', id));
    }
    form.fields.add(MapEntry('idempotency_key', key));
    form.files.add(
      MapEntry(
        'image',
        MultipartFile.fromBytes(
          photo,
          filename: _trimmed(photoFilename) ?? 'photo.jpg',
          contentType: _mediaType(photoMime),
        ),
      ),
    );
    final response = await _dio.post<dynamic>(
      'api/v1/checkins',
      data: form,
      options: _options(idempotencyKey: key),
    );
    return _createdId(response);
  });

  String _createdId(Response<dynamic> response) {
    final data = (_data(response) as Map).cast<String, dynamic>();
    return '${data['id'] ?? ''}';
  }

  static String? _trimmed(String? value) {
    final text = value?.trim();
    return text == null || text.isEmpty ? null : text;
  }

  /// Avoids importing `http_parser` directly; Dio exports this alias.
  static DioMediaType? _mediaType(String? value) {
    final text = _trimmed(value)?.split(';').first.trim();
    if (text == null) return null;
    final slash = text.indexOf('/');
    if (slash <= 0 || slash == text.length - 1) return null;
    return DioMediaType(text.substring(0, slash), text.substring(slash + 1));
  }

  Future<void> toast(String checkinId) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/checkins/$checkinId/toast',
      options: _options(),
    );
  });

  Future<void> untoast(String checkinId) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/checkins/$checkinId/toast',
      options: _options(),
    );
  });

  Future<CheckinDetail> getCheckin(String id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/checkins/$id',
      options: _options(),
    );
    return CheckinDetail.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Edits an owned check-in inside the server's 24-hour window.
  ///
  /// The body is a partial patch: a field left out is not sent, so the stored
  /// value is untouched. The three nillable columns need an explicit clear
  /// flag because a Dart argument cannot distinguish "absent" from "null":
  /// [clearRating], [clearVenue] and [clearPrice] each send an explicit JSON
  /// null so the server empties that column.
  ///
  /// [rating] is the quarter-star integer 0–20 (unlike [createCheckin], which
  /// takes the same scale and divides by four on the wire).
  ///
  /// A `400` body keeps its error code on the thrown [ApiException], so an
  /// expired window (`edit_window_closed`) stays distinguishable from a field
  /// validation failure.
  Future<CheckinDetail> updateCheckin(
    String id, {
    int? rating,
    bool clearRating = false,
    String? serving,
    String? prepMethod,
    String? prepNote,
    String? note,
    int? venueId,
    bool clearVenue = false,
    String? visibility,
    int? priceCents,
    bool clearPrice = false,
    String? priceCurrency,
  }) => _guard(() async {
    final payload = <String, dynamic>{};
    if (clearRating) {
      payload['rating'] = null;
    } else if (rating != null) {
      payload['rating'] = rating;
    }
    final servingText = _trimmed(serving);
    if (servingText != null) payload['serving'] = servingText;
    final prepMethodText = _trimmed(prepMethod);
    if (prepMethodText != null) payload['prep_method'] = prepMethodText;
    if (prepNote != null) payload['prep_note'] = prepNote.trim();
    if (note != null) payload['note'] = note.trim();
    if (clearVenue) {
      payload['venue_id'] = null;
    } else if (venueId != null) {
      payload['venue_id'] = venueId;
    }
    final visibilityText = _trimmed(visibility);
    if (visibilityText != null) payload['visibility'] = visibilityText;
    if (clearPrice) {
      payload['price_cents'] = null;
    } else if (priceCents != null) {
      payload['price_cents'] = priceCents;
    }
    final currencyText = _trimmed(priceCurrency);
    if (currencyText != null) payload['price_currency'] = currencyText;

    final response = await _dio.patch<dynamic>(
      'api/v1/checkins/$id',
      data: payload,
      options: _options(),
    );
    return CheckinDetail.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// One page of comments, oldest first. `meta.next_before` is the id of the
  /// oldest comment on the page, so the caller can page backwards.
  Future<CommentPage> commentPage(
    String checkinId, {
    String? before,
    int limit = 50,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/checkins/$checkinId/comments',
      queryParameters: _page(limit, before),
      options: _options(),
    );
    final body = response.data;
    if (body is! Map) {
      throw ApiException(
        'Unexpected response from the server',
        statusCode: response.statusCode,
      );
    }
    return CommentPage.fromJson(body.cast<String, dynamic>());
  });

  /// The newest page of comments, without paging metadata.
  Future<List<Comment>> listComments(String checkinId) async =>
      (await commentPage(checkinId, limit: 100)).items;

  Future<Comment> createComment(String checkinId, String body) => _guard(
    () async {
      final response = await _dio.post<dynamic>(
        'api/v1/checkins/$checkinId/comments',
        data: {'body': body},
        options: _options(),
      );
      return Comment.fromJson((_data(response) as Map).cast<String, dynamic>());
    },
  );

  Future<void> deleteComment(String commentId) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/comments/$commentId',
      options: _options(),
    );
  });

  /// Rewrites a comment the token holder authored. The server answers with the
  /// updated row, including `edited_at`, so the caller can swap it in place.
  Future<Comment> updateComment(String commentId, String body) => _guard(
    () async {
      final response = await _dio.patch<dynamic>(
        'api/v1/comments/$commentId',
        data: {'body': body},
        options: _options(),
      );
      return Comment.fromJson((_data(response) as Map).cast<String, dynamic>());
    },
  );

  Future<void> deleteCheckin(String id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/checkins/$id', options: _options());
  });

  Future<UserProfile> userProfile(String handle) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/users/$handle',
      options: _options(),
    );
    return UserProfile.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> follow(String handle) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/users/$handle/follow',
      options: _options(),
    );
  });

  Future<void> unfollow(String handle) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/users/$handle/follow',
      options: _options(),
    );
  });

  /// One page of the members following [handle]. Defaults to 20 per page, the
  /// server's default; anything above its cap of 50 is clamped. [before] is the
  /// previous page's `next_cursor`.
  Future<FollowPage> listFollowers(
    String handle, {
    int? limit,
    String? before,
  }) => _followPage('followers', handle, limit: limit, before: before);

  /// One page of the members [handle] follows.
  Future<FollowPage> listFollowing(
    String handle, {
    int? limit,
    String? before,
  }) => _followPage('following', handle, limit: limit, before: before);

  Future<FollowPage> _followPage(
    String kind,
    String handle, {
    int? limit,
    String? before,
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/users/${Uri.encodeComponent(handle)}/$kind',
      queryParameters: {
        'limit': (limit ?? _followPageSize).clamp(1, _followMaxPageSize),
        'before': ?_trimmed(before),
      },
      options: _options(),
    );
    final body = response.data;
    if (body is! Map) {
      throw ApiException(
        'Unexpected response from the server',
        statusCode: response.statusCode,
      );
    }
    return FollowPage.fromJson(body.cast<String, dynamic>());
  });

  Future<void> acceptFriendRequest(String id) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/friends/requests/$id/accept',
      options: _options(),
    );
  });

  Future<void> removeFriend(String id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/friends/$id', options: _options());
  });

  /// Files a moderation report for a check-in, comment or user. The server
  /// rejects targets this account cannot see, so a hidden row fails the same
  /// way a deleted one does.
  Future<void> report({
    required String entity,
    String? id,
    String? handle,
    String reason = 'other',
    String? details,
  }) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/reports',
      options: _options(),
      data: {
        'entity': entity,
        'id': ?id,
        'handle': ?handle,
        'reason': reason,
        if (details != null && details.trim().isNotEmpty)
          'details': details.trim(),
      },
    );
  });

  Future<void> blockUser(String handle) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/users/${Uri.encodeComponent(handle)}/block',
      options: _options(),
    );
  });

  Future<void> unblockUser(String handle) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/users/${Uri.encodeComponent(handle)}/block',
      options: _options(),
    );
  });

  /// The full settings payload: private profile, preferences, sessions and
  /// counters.
  Future<AccountSettings> settings() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/settings',
      options: _options(),
    );
    return AccountSettings.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Partial update: only the keys that are non-null are sent.
  Future<AccountSettings> updateSettings({
    String? displayName,
    String? bio,
    String? theme,
    String? units,
    bool? emailWeekly,
    bool? emailFriendReq,
    bool? pushEnabled,
    bool? friendCheckinAlerts,
    bool? publicProfile,
    bool? analyticsOptOut,
    String? caffeineBedtime,
    String? defaultVisibility,
  }) => _guard(() async {
    final payload = <String, dynamic>{
      'display_name': ?displayName,
      'bio': ?bio,
      'theme': ?theme,
      'units': ?units,
      'email_weekly': ?emailWeekly,
      'email_friend_req': ?emailFriendReq,
      'push_enabled': ?pushEnabled,
      'friend_checkin_alerts': ?friendCheckinAlerts,
      'public_profile': ?publicProfile,
      'analytics_opt_out': ?analyticsOptOut,
      'caffeine_bedtime': ?caffeineBedtime,
      'default_visibility': ?defaultVisibility,
    };
    final response = await _dio.patch<dynamic>(
      'api/v1/me/settings',
      data: payload,
      options: _options(),
    );
    return AccountSettings.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<List<SettingsSession>> listSessions() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/sessions',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => SettingsSession.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<void> revokeSession(int id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/me/sessions/$id', options: _options());
  });

  Future<void> revokeAllSessions() => _guard(() async {
    await _dio.delete<dynamic>('api/v1/me/sessions', options: _options());
  });

  /// The raw account export document. The endpoint answers an unwrapped JSON
  /// body (no `data` envelope), so it is read as plain text and returned as-is.
  Future<String> exportAccount() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/export',
      options: _options(responseType: ResponseType.plain),
    );
    final body = response.data;
    if (body is String) return body;
    if (body is Map || body is List) return jsonEncode(body);
    throw ApiException(
      'Unexpected response from the server',
      statusCode: response.statusCode,
    );
  });

  /// Closes the signed-in account. [confirm] must be the account handle; the
  /// server answers 409 `last_admin` when it is the only live admin.
  Future<void> deleteAccount(String confirm) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/me',
      data: {'confirm': confirm},
      options: _options(),
    );
  });

  Future<void> changePassword(String currentPassword, String newPassword) =>
      _guard(() async {
        await _dio.post<dynamic>(
          'api/v1/me/password',
          data: {
            'current_password': currentPassword,
            'new_password': newPassword,
          },
          options: _options(),
        );
      });

  Future<List<BlockedUser>> blockedUsers() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/blocks',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => BlockedUser.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<List<NotificationItem>> notifications({int limit = 30}) => _guard(
    () async {
      final response = await _dio.get<dynamic>(
        'api/v1/notifications',
        queryParameters: {'limit': limit},
        options: _options(),
      );
      return _rows(_data(response))
          .whereType<Map>()
          .map((row) => NotificationItem.fromJson(row.cast<String, dynamic>()))
          .toList();
    },
  );

  Future<void> markNotificationsRead() => _guard(() async {
    await _dio.post<dynamic>('api/v1/notifications/read', options: _options());
  });

  /// The admin activity feed, newest first. [kinds] narrows it to one or more
  /// event kinds; an empty list asks for everything. Accounts without a staff
  /// role answer 404, which the screen shows as "Admin access required".
  Future<AdminOverviewPage> adminOverview({
    String? before,
    int limit = 50,
    List<String> kinds = const [],
  }) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/admin/overview',
      queryParameters: {
        'limit': limit,
        if (_trimmed(before) != null) 'before': _trimmed(before),
        if (kinds.isNotEmpty) 'kind': kinds.join(','),
      },
      options: _options(),
    );
    final body = response.data;
    if (body is! Map) {
      throw ApiException(
        'Unexpected response from the server',
        statusCode: response.statusCode,
      );
    }
    // The page body carries `meta`, so it cannot go through [_data].
    return AdminOverviewPage.fromJson(body.cast<String, dynamic>());
  });

  /// The counters that sit above the admin activity feed.
  Future<AdminOverviewCounts> adminOverviewCounts() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/admin/overview/counts',
      options: _options(),
    );
    return AdminOverviewCounts.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Registers this device's FCM token so the server can wake it with push.
  Future<void> registerPushDevice(
    String token, {
    String platform = 'android',
  }) => _guard(() async {
    await _dio.post<dynamic>(
      'api/v1/me/push/devices',
      data: {'token': token, 'platform': platform},
      options: _options(),
    );
  });

  /// Forgets a token on sign-out. Unknown tokens answer 404 and are ignored by
  /// the caller.
  Future<void> unregisterPushDevice(String token) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/me/push/devices',
      data: {'token': token},
      options: _options(),
    );
  });

  /// The caller's saved searches (drop alerts), newest first. There is no way
  /// to read another member's list and no update endpoint.
  Future<List<SavedSearch>> savedSearches() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/searches',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => SavedSearch.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  /// Creates one standing drop alert. [name] blank asks the server to
  /// auto-name it; at least one filter is required or the server answers 400.
  ///
  /// `notify_drops` is omitted when [notifyDrops] is true, per the API
  /// contract, and sent as `false` only when the member opted out. The 25th
  /// saved search is the per-user cap: beyond it the server answers 400 with
  /// code `limit_reached`.
  Future<SavedSearch> createSavedSearch({
    String name = '',
    String query = '',
    String beverageType = '',
    String? styleSlug,
    String? brandSlug,
    String? flavourSlug,
    bool caffeineFree = false,
    bool sugarFree = false,
    bool notifyDrops = true,
  }) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/me/searches',
      data: {
        'name': name.trim(),
        'query': query.trim(),
        'beverage_type': beverageType.trim(),
        'style_slug': ?_trimmed(styleSlug),
        'brand_slug': ?_trimmed(brandSlug),
        'flavour_slug': ?_trimmed(flavourSlug),
        'caffeine_free': caffeineFree,
        'sugar_free': sugarFree,
        if (!notifyDrops) 'notify_drops': false,
      },
      options: _options(),
    );
    return SavedSearch.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Removes one of the caller's saved searches. Another member's row answers
  /// 404 exactly like a missing one.
  Future<void> deleteSavedSearch(int id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/me/searches/$id', options: _options());
  });

  Future<List<SavedVenue>> savedVenues() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/venues/saved',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => SavedVenue.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<List<ListSummary>> myLists() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/lists',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => ListSummary.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<ListDetail> getList(String id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/lists/$id',
      options: _options(),
    );
    return ListDetail.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<ListSummary> createList({
    required String name,
    String description = '',
    String visibility = 'private',
  }) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/lists',
      data: {
        'name': name,
        'description': description,
        'visibility': visibility,
      },
      options: _options(),
    );
    return ListSummary.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  /// Partial update: only the keys that are non-null are sent.
  Future<ListSummary> updateList(
    String id, {
    String? name,
    String? description,
    String? visibility,
  }) => _guard(() async {
    final payload = <String, dynamic>{
      'name': ?name,
      'description': ?description,
      'visibility': ?visibility,
    };
    final response = await _dio.patch<dynamic>(
      'api/v1/lists/$id',
      data: payload,
      options: _options(),
    );
    return ListSummary.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> deleteList(String id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/lists/$id', options: _options());
  });

  Future<ListItem> addListItem(
    String listId, {
    int drinkId = 0,
    String slug = '',
    String note = '',
  }) => _guard(() async {
    final noteText = note.trim();
    final payload = <String, dynamic>{
      if (drinkId > 0) 'drink_id': drinkId,
      if (slug.trim().isNotEmpty) 'slug': slug.trim(),
      if (noteText.isNotEmpty) 'note': noteText,
    };
    final response = await _dio.post<dynamic>(
      'api/v1/lists/$listId/items',
      data: payload,
      options: _options(),
    );
    return ListItem.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<void> removeListItem(String listId, int drinkId) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/lists/$listId/items/$drinkId',
      options: _options(),
    );
  });

  /// Compares 2–6 drinks by slug; the backend accepts repeated `drinks` params.
  Future<List<Drink>> compare(List<String> slugs) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/compare',
      queryParameters: {'drinks': slugs},
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => Drink.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<MyStats> myStats() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/stats/me',
      options: _options(),
    );
    return MyStats.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<Insights> insights({int days = 30}) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/stats/me/insights',
      queryParameters: {'range': days},
      options: _options(),
    );
    return Insights.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<List<Twin>> tasteTwins({int limit = 10}) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/taste/twins',
      queryParameters: {'limit': limit},
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => Twin.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<List<Recommendation>> tasteRecommendations({int limit = 10}) =>
      _guard(() async {
        final response = await _dio.get<dynamic>(
          'api/v1/taste/recommendations',
          queryParameters: {'limit': limit},
          options: _options(),
        );
        return _rows(_data(response))
            .whereType<Map>()
            .map((row) => Recommendation.fromJson(row.cast<String, dynamic>()))
            .toList();
      });

  Future<List<BadgeStatus>> badges() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/badges',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => BadgeStatus.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  Future<Passport> passport() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/passport',
      options: _options(),
    );
    return Passport.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<List<MixRecipe>> myMixes() => _guard(() async {
    final response = await _dio.get<dynamic>('api/v1/mix', options: _options());
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => MixRecipe.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  /// One year of the caller's own history. The route is rooted at `/me`, so
  /// there is no handle and no way to read another member's recap. A year with
  /// no check-ins is a normal 200 with `has_data` false.
  Future<YearRecap> recap(int year) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/recap/$year',
      options: _options(),
    );
    return YearRecap.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<MixRecipe> getMix(String idOrSlug) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/mix/${Uri.encodeComponent(idOrSlug)}',
      options: _options(),
    );
    return MixRecipe.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<MixRecipe> createMix({
    required String name,
    String notes = '',
    String visibility = 'public',
    required List<MixComponent> components,
  }) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/mix',
      data: {
        'name': name,
        'notes': notes,
        'visibility': visibility,
        'components': components
            .map((component) => component.toJson())
            .toList(),
      },
      options: _options(),
    );
    return MixRecipe.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  Future<VenueDetail> venue(int id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/venues/$id',
      options: _options(),
    );
    return VenueDetail.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<List<VenueMedia>> venueMedia(int id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/venues/$id/media',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => VenueMedia.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  /// The drinks reported in stock at a venue, newest and freshest first.
  Future<List<ShelfEntry>> venueShelf(int id) => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/venues/$id/shelf',
      options: _options(),
    );
    return _rows(_data(response))
        .whereType<Map>()
        .map((row) => ShelfEntry.fromJson(row.cast<String, dynamic>()))
        .toList();
  });

  /// Reports seeing [drinkSlug] in stock at a venue. Passing no [priceCents]
  /// leaves the price unreported, and no [seenAt] means "seen just now".
  Future<ShelfEntry> reportVenueShelf(
    int id, {
    required String drinkSlug,
    int? priceCents,
    String? note,
  }) => _guard(() async {
    final trimmedNote = note?.trim() ?? '';
    final response = await _dio.post<dynamic>(
      'api/v1/venues/$id/shelf',
      data: {
        'drink_slug': drinkSlug,
        'price_cents': ?priceCents,
        if (trimmedNote.isNotEmpty) 'note': trimmedNote,
      },
      options: _options(),
    );
    return ShelfEntry.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> retractShelf(int venueId, String reportId) => _guard(() async {
    await _dio.delete<dynamic>(
      'api/v1/venues/$venueId/shelf/${Uri.encodeComponent(reportId)}',
      options: _options(),
    );
  });

  Future<WishlistAlerts> wishlistAlerts() => _guard(() async {
    final response = await _dio.get<dynamic>(
      'api/v1/me/wishlist/alerts',
      options: _options(),
    );
    return WishlistAlerts.fromJson(
      (_data(response) as Map).cast<String, dynamic>(),
    );
  });

  Future<void> setWishlistAlerts(WishlistAlerts alerts) => _guard(() async {
    await _dio.put<dynamic>(
      'api/v1/me/wishlist/alerts',
      data: alerts.toJson(),
      options: _options(),
    );
  });

  Future<void> saveVenue(int id) => _guard(() async {
    await _dio.post<dynamic>('api/v1/venues/$id/save', options: _options());
  });

  Future<void> unsaveVenue(int id) => _guard(() async {
    await _dio.delete<dynamic>('api/v1/venues/$id/save', options: _options());
  });

  /// Searches venues. Passing both [lat] and [lng] makes the server order the
  /// results by distance and fill in [Venue.distanceM]. [radiusM] is in metres
  /// and defaults to the server's 2 km when omitted.
  ///
  /// [source] is `local`, `external` or `all`; external suggestions have no
  /// Sodapop id and must not be sent back as a `venue_id`. Asking for external
  /// rows requires [consent] because the server forwards the coordinates to
  /// the external provider.
  Future<List<Venue>> venues(
    String query, {
    double? lat,
    double? lng,
    int? radiusM,
    String source = 'local',
    bool consent = false,
  }) async {
    final result = await venueSearch(
      query,
      lat: lat,
      lng: lng,
      radiusM: radiusM,
      source: source,
      consent: consent,
    );
    return result.venues;
  }

  /// The full venue search envelope, including `external_status`.
  Future<VenueSearch> venueSearch(
    String query, {
    double? lat,
    double? lng,
    int? radiusM,
    String source = 'local',
    bool consent = false,
  }) => _guard(() async {
    final hasLocation = lat != null && lng != null;
    final response = await _dio.get<dynamic>(
      'api/v1/venues/search',
      queryParameters: {
        'q': query,
        if (hasLocation) 'lat': lat,
        if (hasLocation) 'lng': lng,
        if (hasLocation && radiusM != null) 'radius': radiusM,
        if (source != 'local') 'source': source,
        if (consent) 'consent': 'true',
      },
      options: _options(),
    );
    final body = response.data;
    final rows = _rows(_data(response));
    var status = '';
    if (body is Map) {
      status = '${body['external_status'] ?? ''}'.trim();
      final meta = body['meta'];
      if (status.isEmpty && meta is Map) {
        status = '${meta['external_status'] ?? ''}'.trim();
      }
    }
    return VenueSearch(
      venues: rows
          .whereType<Map>()
          .map((row) => Venue.fromJson(row.cast<String, dynamic>()))
          .toList(),
      externalStatus: status,
    );
  });

  /// Adds a community venue. The server answers 200 with an existing row when
  /// the same name and place already exist, and 201 for a fresh one.
  Future<Venue> createVenue({
    required String name,
    String address = '',
    String city = '',
    String country = '',
    double? lat,
    double? lng,
  }) => _guard(() async {
    final hasLocation = lat != null && lng != null;
    final response = await _dio.post<dynamic>(
      'api/v1/venues',
      data: {
        'name': name.trim(),
        'address': address.trim(),
        'city': city.trim(),
        'country': country.trim(),
        if (hasLocation) 'lat': lat,
        if (hasLocation) 'lng': lng,
      },
      options: _options(),
    );
    return Venue.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  /// Starts a conversational drink draft. The server needs notes, a barcode or
  /// both, and answers 503 when AI drafting is not configured.
  Future<AiDraftTurn> aiDraft({String notes = '', String barcode = ''}) =>
      _guard(() async {
        final code = _trimmed(barcode);
        final response = await _dio.post<dynamic>(
          'api/v1/ai/drafts',
          data: {'notes': notes.trim(), 'barcode': ?code},
          options: _options(),
        );
        return _turn(response);
      });

  /// Appends one user message and returns the assistant's next turn.
  Future<AiDraftTurn> aiDraftMessage(String sessionId, String content) =>
      _guard(() async {
        final response = await _dio.post<dynamic>(
          'api/v1/ai/drafts/${Uri.encodeComponent(sessionId)}/messages',
          data: {'content': content.trim()},
          options: _options(),
        );
        return _turn(response);
      });

  /// Asks the assistant to change the current draft fields.
  Future<AiDraftTurn> aiDraftRevise(String sessionId, String instruction) =>
      _guard(() async {
        final response = await _dio.post<dynamic>(
          'api/v1/ai/drafts/${Uri.encodeComponent(sessionId)}/revise',
          data: {'instruction': instruction.trim()},
          options: _options(),
        );
        return _turn(response);
      });

  /// Creates the provisional catalog drink. Idempotent for one session.
  Future<AiCommit> aiDraftCommit(String sessionId) => _guard(() async {
    final response = await _dio.post<dynamic>(
      'api/v1/ai/drafts/${Uri.encodeComponent(sessionId)}/commit',
      options: _options(),
    );
    return AiCommit.fromJson((_data(response) as Map).cast<String, dynamic>());
  });

  AiDraftTurn _turn(Response<dynamic> response) =>
      AiDraftTurn.fromJson((_data(response) as Map).cast<String, dynamic>());

  static ApiException describe(Object error) {
    if (error is ApiException) return error;
    if (error is DioException) {
      final body = error.response?.data;
      if (body is Map && body['error'] is Map) {
        final detail = body['error'] as Map;
        return ApiException(
          '${detail['message']}',
          statusCode: error.response?.statusCode,
          code: detail['code'] == null ? null : '${detail['code']}',
        );
      }
      if (error.type == DioExceptionType.connectionError ||
          error.type == DioExceptionType.connectionTimeout) {
        return ApiException(
          'Cannot reach the server. Check the address and try again.',
        );
      }
      return ApiException(
        'The server did not answer (${error.response?.statusCode ?? 'network'})',
      );
    }
    return ApiException('Something went wrong');
  }
}

/// Browser sessions for the settings screen.
///
/// This is an extension rather than an instance method because `ApiClient`
/// subclasses in tests already declare a `sessions` field, which a method of
/// the same name would conflict with. `listSessions` is the instance member.
extension ApiClientSessions on ApiClient {
  Future<List<SettingsSession>> sessions() => listSessions();
}
