import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:gal/gal.dart';

import '../media/image_saver.dart';

/// Explicit "save this picture to my device" action overlaid on a photo.
///
/// Uses its own tap target so it never triggers the card's detail navigation.
/// The save itself is delegated to [imageSaverProvider], which tests override.
class SavePhotoButton extends ConsumerStatefulWidget {
  const SavePhotoButton({
    super.key,
    required this.url,
    required this.name,
    this.headers = const {},
    this.tooltip = 'Save photo to device',
    this.iconSize = 20,
  });

  final String url;

  /// Gallery file name without an extension.
  final String name;

  /// Bearer headers for private media; empty for public preview media.
  final Map<String, String> headers;

  final String tooltip;
  final double iconSize;

  @override
  ConsumerState<SavePhotoButton> createState() => _SavePhotoButtonState();
}

class _SavePhotoButtonState extends ConsumerState<SavePhotoButton> {
  bool _saving = false;

  Future<void> _save() async {
    if (_saving) return;
    final messenger = ScaffoldMessenger.maybeOf(context);
    setState(() => _saving = true);
    String message;
    try {
      await ref
          .read(imageSaverProvider)
          .save(url: widget.url, headers: widget.headers, name: widget.name);
      message = 'Photo saved to your device';
    } catch (error) {
      if (error is GalException &&
          error.type == GalExceptionType.permissionDenied) {
        message = 'Allow photo access to save pictures to your device';
      } else {
        message = 'Could not save the photo to your device';
      }
    }
    if (!mounted) return;
    setState(() => _saving = false);
    messenger?.showSnackBar(
      SnackBar(content: Text(message), duration: const Duration(seconds: 3)),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Semantics(
      button: true,
      enabled: !_saving,
      label: widget.tooltip,
      child: IconButton(
        onPressed: _saving ? null : _save,
        tooltip: widget.tooltip,
        iconSize: widget.iconSize,
        style: IconButton.styleFrom(
          backgroundColor: theme.colorScheme.surface.withValues(alpha: 0.92),
          foregroundColor: theme.colorScheme.onSurface,
          disabledBackgroundColor: theme.colorScheme.surface.withValues(
            alpha: 0.92,
          ),
          minimumSize: const Size(40, 40),
          padding: const EdgeInsets.all(8),
        ),
        icon: _saving
            ? SizedBox(
                width: widget.iconSize,
                height: widget.iconSize,
                child: CircularProgressIndicator(
                  strokeWidth: 2,
                  color: theme.colorScheme.primary,
                ),
              )
            : const Icon(Icons.download_rounded),
      ),
    );
  }
}
