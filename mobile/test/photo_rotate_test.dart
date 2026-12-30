import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:image/image.dart' as img;
import 'package:sodapop/src/utils/photo_rotate.dart';

Uint8List _twoPixelPng() {
  final image = img.Image(width: 2, height: 1);
  image.setPixelRgb(0, 0, 255, 0, 0); // left: red
  image.setPixelRgb(1, 0, 0, 0, 255); // right: blue
  return img.encodePng(image);
}

Uint8List _twoPixelJpeg() {
  final image = img.Image(width: 2, height: 1);
  image.setPixelRgb(0, 0, 255, 0, 0);
  image.setPixelRgb(1, 0, 0, 0, 255);
  return img.encodeJpg(image, quality: 100);
}

void main() {
  test('rotates a 2x1 image 90 degrees clockwise to 1x2', () {
    final result = rotatePhotoClockwise(
      bytes: _twoPixelPng(),
      mimeType: 'image/png',
      filename: 'can.png',
    );

    expect(result, isNotNull);
    expect(result!.filename, 'can.png');
    expect(result.mimeType, 'image/png');

    final decoded = img.decodeImage(result.bytes)!;
    expect(decoded.width, 1);
    expect(decoded.height, 2);
    final top = decoded.getPixel(0, 0);
    final bottom = decoded.getPixel(0, 1);
    expect(top.r, 255);
    expect(top.g, 0);
    expect(top.b, 0);
    expect(bottom.r, 0);
    expect(bottom.g, 0);
    expect(bottom.b, 255);

    // Still a PNG byte stream.
    expect(result.bytes.sublist(0, 8), [137, 80, 78, 71, 13, 10, 26, 10]);
  });

  test('rotates a jpeg and swaps its dimensions', () {
    final result = rotatePhotoClockwise(
      bytes: _twoPixelJpeg(),
      mimeType: 'image/jpeg',
      filename: 'can.jpg',
    );

    expect(result, isNotNull);
    expect(result!.filename, 'can.jpg');
    expect(result.mimeType, 'image/jpeg');

    final decoded = img.decodeImage(result.bytes)!;
    expect(decoded.width, 1);
    expect(decoded.height, 2);
    expect(result.bytes.sublist(0, 2), [0xFF, 0xD8]);
  });

  test('normalises a mismatched extension to match the mime', () {
    final result = rotatePhotoClockwise(
      bytes: _twoPixelPng(),
      mimeType: 'image/png',
      filename: 'photo.jpeg',
    );

    expect(result, isNotNull);
    expect(result!.filename, 'photo.png');
    expect(result.mimeType, 'image/png');
    expect(result.bytes.sublist(0, 8), [137, 80, 78, 71, 13, 10, 26, 10]);
  });

  test('returns null for bytes that are not an image', () {
    final result = rotatePhotoClockwise(
      bytes: Uint8List.fromList([1, 2, 3, 4, 5]),
      mimeType: 'image/png',
      filename: 'broken.png',
    );

    expect(result, isNull);
  });

  test('four clockwise rotations restore orientation and dimensions', () {
    var bytes = _twoPixelPng();
    var name = 'can.png';
    var mime = 'image/png';
    for (var i = 0; i < 4; i++) {
      final result = rotatePhotoClockwise(
        bytes: bytes,
        mimeType: mime,
        filename: name,
      )!;
      bytes = result.bytes;
      name = result.filename;
      mime = result.mimeType;
    }

    final decoded = img.decodeImage(bytes)!;
    expect(decoded.width, 2);
    expect(decoded.height, 1);
    expect(decoded.getPixel(0, 0).r, 255);
    expect(decoded.getPixel(1, 0).b, 255);
  });
}
