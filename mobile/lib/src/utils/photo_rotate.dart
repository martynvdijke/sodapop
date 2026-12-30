/// Rotating an attached check-in photo client-side before upload.
///
/// Pure helper so it can be unit tested without a widget or a network; the
/// sheet calls it when the user taps Rotate in the attachment preview.
library;

import 'dart:typed_data';

import 'package:image/image.dart' as img;

/// The rotated bytes plus the filename and MIME type that match the output.
class PhotoRotateResult {
  const PhotoRotateResult({
    required this.bytes,
    required this.filename,
    required this.mimeType,
  });

  final Uint8List bytes;
  final String filename;
  final String mimeType;
}

/// Rotates [bytes] 90 degrees clockwise, preserving PNG and JPEG formats.
///
/// Returns `null` when [bytes] cannot be decoded as an image. The output
/// filename and MIME follow the encoded format: a matching extension is kept,
/// otherwise the extension is normalised (`.png` / `.jpg`) so the upload never
/// claims a MIME that contradicts the bytes.
PhotoRotateResult? rotatePhotoClockwise({
  required Uint8List bytes,
  required String mimeType,
  required String filename,
}) {
  final decoded = img.decodeImage(bytes);
  if (decoded == null) return null;

  final rotated = img.copyRotate(decoded, angle: 90);

  final mime = mimeType.trim().toLowerCase();
  final name = filename.trim().isEmpty ? 'photo' : filename.trim();
  final lowerName = name.toLowerCase();

  final bool isPng = mime == 'image/png' || lowerName.endsWith('.png');
  final bool isJpeg =
      !isPng &&
      (mime == 'image/jpeg' ||
          mime == 'image/jpg' ||
          lowerName.endsWith('.jpg') ||
          lowerName.endsWith('.jpeg'));

  if (isPng) {
    return PhotoRotateResult(
      bytes: img.encodePng(rotated),
      filename: lowerName.endsWith('.png') ? name : _withExtension(name, 'png'),
      mimeType: 'image/png',
    );
  }

  if (isJpeg) {
    final hasJpegExt =
        lowerName.endsWith('.jpg') || lowerName.endsWith('.jpeg');
    return PhotoRotateResult(
      bytes: img.encodeJpg(rotated, quality: 90),
      filename: hasJpegExt ? name : _withExtension(name, 'jpg'),
      mimeType: 'image/jpeg',
    );
  }

  // Unknown format: encode something the server accepts and rename to match.
  return PhotoRotateResult(
    bytes: img.encodePng(rotated),
    filename: _withExtension(name, 'png'),
    mimeType: 'image/png',
  );
}

String _withExtension(String name, String extension) {
  final dot = name.lastIndexOf('.');
  final base = dot > 0 ? name.substring(0, dot) : name;
  return '$base.$extension';
}
