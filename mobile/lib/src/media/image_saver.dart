import 'package:dio/dio.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:gal/gal.dart';

/// Downloads raw bytes for an image URL. [headers] carries the bearer token for
/// private media and is empty for public preview media.
typedef ImageBytesFetcher =
    Future<Uint8List> Function(String url, {Map<String, String> headers});

/// Writes image bytes into the device's shared gallery. [name] is the file name
/// without an extension; Gal derives the extension from the bytes.
typedef GalleryImageWriter =
    Future<void> Function(Uint8List bytes, {required String name});

/// A user-facing failure while downloading a picture for the device.
class ImageSaveException implements Exception {
  const ImageSaveException(this.message);

  final String message;

  @override
  String toString() => message;
}

/// Fetches an image with Dio as raw bytes. Private media must pass
/// `api.imageHeaders` so the bearer token travels with the request; public
/// media passes no headers and never leaks the session token.
Future<Uint8List> fetchImageBytesWithDio(
  String url, {
  Map<String, String> headers = const {},
  Dio? dio,
}) async {
  final client =
      dio ??
      Dio(
        BaseOptions(
          connectTimeout: const Duration(seconds: 10),
          receiveTimeout: const Duration(seconds: 25),
          headers: {'Accept': 'image/*', 'User-Agent': 'sodapop-android'},
        ),
      );
  try {
    final response = await client.get<List<int>>(
      url,
      options: Options(responseType: ResponseType.bytes, headers: headers),
    );
    final data = response.data;
    if (data == null || data.isEmpty) {
      throw const ImageSaveException('The picture came back empty.');
    }
    return Uint8List.fromList(data);
  } on ImageSaveException {
    rethrow;
  } on DioException catch (error) {
    final status = error.response?.statusCode;
    throw ImageSaveException(
      status == null
          ? 'Could not download the picture.'
          : 'Could not download the picture ($status).',
    );
  } catch (_) {
    throw const ImageSaveException('Could not download the picture.');
  }
}

/// Saves image bytes to the device gallery through Gal.
///
/// On Android API 30+ (and iOS) Gal writes through MediaStore and needs no
/// permission. On Android API 29 and older it needs `WRITE_EXTERNAL_STORAGE`,
/// so this checks first and requests once from the user gesture. The platform
/// calls are injectable so the permission path can be tested without channels.
Future<void> writeImageBytesToGallery(
  Uint8List bytes, {
  required String name,
  Future<bool> Function()? hasPermission,
  Future<bool> Function()? requestPermission,
  Future<void> Function(Uint8List bytes, {String? album, String name})?
  putImageBytes,
}) async {
  final checkPermission = hasPermission ?? Gal.hasPermission;
  final askPermission = requestPermission ?? Gal.requestPermission;
  final write =
      putImageBytes ??
      ((bytes, {String? album, String name = 'image'}) =>
          Gal.putImageBytes(bytes, album: album, name: name));

  if (!await checkPermission() && !await askPermission()) {
    throw GalException(
      type: GalExceptionType.permissionDenied,
      platformException: PlatformException(code: 'PERMISSION_DENIED'),
      stackTrace: StackTrace.empty,
    );
  }
  await write(bytes, name: name);
}

/// Testable seam for "save picture to device": downloads the picture, then
/// writes the bytes into the device gallery. Widgets read this through
/// [imageSaverProvider] so tests can override it without platform channels.
class ImageSaver {
  const ImageSaver({required this.fetch, required this.write});

  final ImageBytesFetcher fetch;
  final GalleryImageWriter write;

  Future<void> save({
    required String url,
    Map<String, String> headers = const {},
    required String name,
  }) async {
    final bytes = await fetch(url, headers: headers);
    await write(bytes, name: name);
  }
}

final imageSaverProvider = Provider<ImageSaver>(
  (ref) => ImageSaver(
    fetch: (url, {headers = const {}}) =>
        fetchImageBytesWithDio(url, headers: headers),
    write: writeImageBytesToGallery,
  ),
);

/// Gallery file name (no extension) for a saved picture, tied to the media or
/// check-in id so several saves stay distinguishable.
String photoSaveName(String id, {DateTime? now}) {
  final safe = id
      .replaceAll(RegExp(r'[^A-Za-z0-9_-]+'), '_')
      .replaceAll(RegExp(r'^_+|_+$'), '');
  final stamp = (now ?? DateTime.now()).millisecondsSinceEpoch;
  return 'sodapop_${safe.isEmpty ? 'photo' : safe}_$stamp';
}
