import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:gal/gal.dart';
import 'package:geolocator/geolocator.dart';
import 'package:image_picker/image_picker.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/api_client.dart';
import '../api/models.dart';
import '../auth/auth_controller.dart';
import '../offline/checkin_outbox.dart';
import '../theme/soda_theme.dart';
import '../utils/checkin_edit.dart';
import '../utils/photo_rotate.dart';
import '../utils/url.dart';
import '../widgets/soda_format.dart';
import '../widgets/soda_ui.dart';

/// Largest video this sheet will upload. The server accepts more, but reading
/// a huge clip into memory just to lose it on a flaky connection is wasteful.
const maxVideoAttachmentBytes = 20 * 1024 * 1024;

/// Test seam: the sheet never talks to the camera directly when a picker is
/// supplied. Production code leaves these null and uses [ImagePicker].
typedef CheckinImagePicker = Future<XFile?> Function(ImageSource source);
typedef CheckinVideoPicker = Future<XFile?> Function();

/// Test seam: saves a camera capture to the device's own gallery. Production
/// code leaves this null and uses [Gal] through [saveCameraCaptureToGallery].
typedef CheckinMediaSaver =
    Future<void> Function(XFile file, {required bool isVideo});

/// Saves a camera capture into the device's shared gallery so a picture or clip
/// survives even if the check-in upload fails or is queued offline.
///
/// On Android API 29+ no storage permission is needed; on older versions this
/// asks for `WRITE_EXTERNAL_STORAGE` once. The platform calls are injectable so
/// the permission path can be tested without a platform channel. Throws a
/// [GalException] when permission is denied or the file cannot be stored, so
/// the caller can warn without losing the captured bytes.
Future<void> saveCameraCaptureToGallery(
  XFile file, {
  required bool isVideo,
  Future<bool> Function()? hasPermission,
  Future<bool> Function()? requestPermission,
  Future<void> Function(String path)? putImage,
  Future<void> Function(String path)? putVideo,
  Future<void> Function(Uint8List bytes, {String name})? putImageBytes,
}) async {
  final checkPermission = hasPermission ?? Gal.hasPermission;
  final askPermission = requestPermission ?? Gal.requestPermission;
  final saveImage = putImage ?? Gal.putImage;
  final saveVideo = putVideo ?? Gal.putVideo;
  final saveImageBytes =
      putImageBytes ??
      ((bytes, {name = 'image'}) => Gal.putImageBytes(bytes, name: name));

  if (!await checkPermission() && !await askPermission()) {
    throw GalException(
      type: GalExceptionType.permissionDenied,
      platformException: PlatformException(code: 'PERMISSION_DENIED'),
      stackTrace: StackTrace.empty,
    );
  }

  final path = file.path;
  if (path.isNotEmpty) {
    if (isVideo) {
      await saveVideo(path);
    } else {
      await saveImage(path);
    }
    return;
  }

  // Gal only has a byte-based saver for images. A video without a path cannot
  // be persisted here, so surface it as a failure for the warning.
  if (isVideo) {
    throw GalException(
      type: GalExceptionType.notSupportedFormat,
      platformException: PlatformException(code: 'NOT_SUPPORTED_FORMAT'),
      stackTrace: StackTrace.empty,
    );
  }
  final bytes = await file.readAsBytes();
  var name = file.name;
  final dot = name.lastIndexOf('.');
  if (dot > 0) name = name.substring(0, dot);
  await saveImageBytes(bytes, name: name.isEmpty ? 'photo' : name);
}

/// What happened when the sheet closed. A queued check-in has no server id yet.
class CheckinSave {
  const CheckinSave.saved(this.id) : queued = false;
  const CheckinSave.queued() : id = '', queued = true;

  final String id;
  final bool queued;

  bool get saved => queued || id.isNotEmpty;
}

/// Opens the check-in sheet. Passing [existing] switches it to edit mode: the
/// sheet seeds itself from that check-in and saves with `PATCH` instead of
/// creating a new row.
Future<CheckinSave?> showCheckinSheet(
  BuildContext context,
  Drink drink, {
  CheckinDetail? existing,
}) async {
  return showModalBottomSheet<CheckinSave>(
    context: context,
    isScrollControlled: true,
    useSafeArea: true,
    backgroundColor: Theme.of(context).colorScheme.surface,
    shape: const RoundedRectangleBorder(
      borderRadius: BorderRadius.vertical(top: Radius.circular(24)),
    ),
    builder: (_) => CheckinSheet(drink: drink, existing: existing),
  );
}

class CheckinSheet extends ConsumerStatefulWidget {
  const CheckinSheet({
    super.key,
    required this.drink,
    this.existing,
    this.pickImage,
    this.pickVideo,
    this.saveMedia,
    this.locationProvider,
    this.permissionChecker,
    this.permissionRequester,
    this.serviceChecker,
    this.settingsOpener,
    this.serviceSettingsOpener,
  });

  final Drink drink;

  /// The check-in being edited. When present the sheet is in edit mode: fields
  /// are seeded from this row and `_save()` PATCHes it instead of creating one.
  final CheckinDetail? existing;

  /// Optional overrides so widget tests can attach media without a camera.
  final CheckinImagePicker? pickImage;
  final CheckinVideoPicker? pickVideo;

  /// Optional override so widget tests can verify device-gallery saves without
  /// touching platform channels.
  final CheckinMediaSaver? saveMedia;

  /// Location hooks mirror [NearbyScreen], so tests never touch a platform
  /// channel and permission is only requested from a tap.
  final Future<Position> Function()? locationProvider;
  final Future<LocationPermission> Function()? permissionChecker;
  final Future<LocationPermission> Function()? permissionRequester;
  final Future<bool> Function()? serviceChecker;
  final Future<bool> Function()? settingsOpener;
  final Future<bool> Function()? serviceSettingsOpener;

  @override
  ConsumerState<CheckinSheet> createState() => _CheckinSheetState();
}

class _CheckinSheetState extends ConsumerState<CheckinSheet> {
  static const _servings = <(String, String)>[
    ('can', 'Can'),
    ('bottle', 'Bottle'),
    ('glass', 'Glass'),
    ('fountain', 'Fountain'),
  ];

  static const _visibilities = <(String, String)>[
    ('private', 'Private'),
    ('friends', 'Friends'),
    ('public', 'Anyone'),
  ];

  /// Preparation methods, grouped Tea then Coffee. `none` is the default and
  /// the server's own default for an omitted field.
  static const _prepMethods = <(String, String)>[
    ('none', 'None'),
    ('tea_bag', 'Tea · Tea bag'),
    ('loose_leaf', 'Tea · Loose leaf'),
    ('cold_brew', 'Tea · Cold brew'),
    ('matcha', 'Tea · Matcha'),
    ('espresso', 'Coffee · Espresso'),
    ('pour_over', 'Coffee · Pour over'),
    ('french_press', 'Coffee · French press'),
    ('aeropress', 'Coffee · AeroPress'),
    ('moka', 'Coffee · Moka'),
    ('drip', 'Coffee · Drip'),
    ('other', 'Other'),
  ];

  final _note = TextEditingController();
  final _prepNote = TextEditingController();
  final _price = TextEditingController();
  final _currency = TextEditingController();
  int _quarters = 0;
  bool _notRated = true;
  bool _saving = false;
  bool _picking = false;
  bool _rotating = false;
  String _serving = 'can';
  bool _servingTouched = false;
  String _visibility = 'private';
  String _prepMethod = 'none';
  Venue? _venue;
  bool _atHome = false;
  String? _error;
  String? _priceError;
  String? _currencyError;

  /// Non-fatal notice shown under the attachment when a camera capture could
  /// not be copied to the device gallery. Never blocks preview or upload.
  String? _mediaNotice;

  final List<FriendUser> _tagged = [];
  double? _lat;
  double? _lng;
  bool _locating = false;
  bool _nearbyConsent = false;
  String? _locationMessage;
  bool _needsSettings = false;
  bool _needsService = false;

  Uint8List? _photoBytes;
  String? _photoName;
  String? _photoMime;

  Uint8List? _videoBytes;
  String? _videoName;
  String? _videoMime;

  /// One key per sheet, reused if a direct write fails and the row is queued.
  String? _key;

  /// True when the sheet is editing an existing check-in rather than creating
  /// one. Edit mode skips the offline outbox and hides the attachment section.
  bool get _isEdit => widget.existing != null;

  @override
  void initState() {
    super.initState();
    final existing = widget.existing;
    if (existing != null) {
      _seedFromExisting(existing);
    } else {
      _loadLastCurrency();
    }
  }

  /// Seeds the editable fields from an existing check-in. Serving is the one
  /// field the detail payload does not carry, so it keeps the sheet's default;
  /// the user may still change it and the PATCH will carry the new value.
  void _seedFromExisting(CheckinDetail existing) {
    _note.text = existing.note;
    _prepNote.text = existing.prepNote;
    final rating = existing.rating;
    if (rating != null && rating > 0) {
      _quarters = rating.round().clamp(0, 20);
      _notRated = false;
    }
    if (existing.prepMethod.isNotEmpty) _prepMethod = existing.prepMethod;
    if (_visibilities.any((option) => option.$1 == existing.visibility)) {
      _visibility = existing.visibility;
    }
    final venueId = existing.venueId;
    if (venueId != null && existing.venueName.isNotEmpty) {
      _venue = Venue(id: venueId, name: existing.venueName, kind: 'other');
    }
    _atHome = existing.atHome;
    final cents = existing.priceCents;
    if (cents != null) _price.text = formatMajorUnits(cents);
    final currency = existing.priceCurrency;
    if (currency != null && currency.isNotEmpty) {
      _currency.text = currency.toUpperCase();
    }
  }

  /// Remembers the currency so the next check-in starts on the right one. A
  /// miss is harmless: the sheet just opens with an empty currency field.
  Future<void> _loadLastCurrency() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final saved = prefs.getString(_currencyPrefKey) ?? '';
      if (!mounted || saved.isEmpty || _currency.text.isNotEmpty) return;
      setState(() => _currency.text = saved);
    } catch (_) {
      // Preferences are a convenience, never a requirement.
    }
  }

  Future<void> _rememberCurrency(String code) async {
    if (code.isEmpty) return;
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_currencyPrefKey, code);
    } catch (_) {
      // Preference writes are best-effort.
    }
  }

  /// Where the last-used currency is remembered between check-ins.
  static const _currencyPrefKey = 'sodapop.price.currency.v1';

  @override
  void dispose() {
    _note.dispose();
    _prepNote.dispose();
    _price.dispose();
    _currency.dispose();
    super.dispose();
  }

  @override
  void didUpdateWidget(covariant CheckinSheet oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.drink.id != widget.drink.id) {
      _prepNote.clear();
      _prepMethod = 'none';
    }
  }

  String get _ratingText => _notRated ? 'Not rated' : ratingLabel(_quarters);

  /// External suggestions cannot be attached as a venue id.
  int? get _venueId {
    final venue = _venue;
    if (venue == null || venue.isExternal) return null;
    return venue.id;
  }

  /// External picks are preserved as an at-place note because the server has
  /// no venue id to store.
  String get _noteText {
    final base = _note.text;
    final venue = _venue;
    if (venue != null && venue.isExternal && venue.name.isNotEmpty) {
      final marker = 'At ${venue.name}';
      if (base.trim().isEmpty) return marker;
      if (!base.toLowerCase().contains(venue.name.toLowerCase())) {
        return '${base.trimRight()}\n$marker';
      }
    }
    return base;
  }

  String get _visibilityHint {
    switch (_visibility) {
      case 'friends':
        return 'Your friends see this in their feed.';
      case 'public':
        return 'Anyone can see this on the drink page.';
      default:
        return 'Only your friends can see this check-in.';
    }
  }

  bool get _hasVideo => _videoBytes != null;

  void _removePhoto() {
    setState(() {
      _photoBytes = null;
      _photoName = null;
      _photoMime = null;
      _mediaNotice = null;
    });
  }

  Future<void> _rotatePhoto() async {
    if (_rotating || _saving || _picking) return;
    final bytes = _photoBytes;
    final mime = _photoMime;
    final name = _photoName;
    if (bytes == null || mime == null || name == null) return;
    setState(() {
      _rotating = true;
      _error = null;
    });
    try {
      final rotated = rotatePhotoClockwise(
        bytes: bytes,
        mimeType: mime,
        filename: name,
      );
      if (!mounted) return;
      if (rotated == null) {
        setState(() => _error = 'Could not rotate that photo. Try another one.');
        return;
      }
      setState(() {
        _photoBytes = rotated.bytes;
        _photoName = rotated.filename;
        _photoMime = rotated.mimeType;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() => _error = 'Could not rotate that photo. Try another one.');
    } finally {
      if (mounted) setState(() => _rotating = false);
    }
  }

  void _removeVideo() {
    setState(() {
      _videoBytes = null;
      _videoName = null;
      _videoMime = null;
      _mediaNotice = null;
    });
  }

  /// Copies a camera capture to the device gallery. Returns false instead of
  /// throwing when the save or permission fails, so the capture still previews
  /// and uploads. A gallery pick is already on the device and skips this.
  Future<bool> _saveCaptureToDevice(XFile file, {required bool isVideo}) async {
    try {
      final saver = widget.saveMedia;
      if (saver != null) {
        await saver(file, isVideo: isVideo);
      } else {
        await saveCameraCaptureToGallery(file, isVideo: isVideo);
      }
      return true;
    } catch (_) {
      return false;
    }
  }

  Future<void> _pickPhoto() async {
    if (_picking || _saving) return;
    final source = await showModalBottomSheet<ImageSource>(
      context: context,
      useSafeArea: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      shape: _topRounded,
      builder: (_) => const _PhotoSourceSheet(),
    );
    if (source == null || !mounted) return;

    setState(() {
      _picking = true;
      _error = null;
      _mediaNotice = null;
    });
    try {
      final XFile? picked;
      final picker = widget.pickImage;
      if (picker != null) {
        picked = await picker(source);
      } else {
        picked = await ImagePicker().pickImage(
          source: source,
          maxWidth: 1600,
          imageQuality: 85,
        );
      }
      if (picked == null) return;
      final file = picked;
      final bytes = await file.readAsBytes();
      if (!mounted) return;
      if (bytes.isEmpty) {
        setState(() => _error = 'That photo came back empty. Try another one.');
        return;
      }
      var savedToDevice = true;
      if (source == ImageSource.camera) {
        savedToDevice = await _saveCaptureToDevice(file, isVideo: false);
        if (!mounted) return;
      }
      setState(() {
        _videoBytes = null;
        _videoName = null;
        _videoMime = null;
        _photoBytes = bytes;
        _photoName = _nameOr(file.name, 'photo.jpg');
        _photoMime = _mimeFor(file.mimeType, _photoName!, image: true);
        _mediaNotice = savedToDevice
            ? null
            : 'Could not save the photo to your device. It is still attached '
                  'to this check-in.';
      });
    } catch (_) {
      if (!mounted) return;
      setState(() => _error = 'Could not open the photo picker.');
    } finally {
      if (mounted) setState(() => _picking = false);
    }
  }

  Future<void> _pickVideo() async {
    if (_picking || _saving) return;
    setState(() {
      _picking = true;
      _error = null;
      _mediaNotice = null;
    });
    try {
      final XFile? picked;
      final picker = widget.pickVideo;
      if (picker != null) {
        picked = await picker();
      } else {
        picked = await ImagePicker().pickVideo(
          source: ImageSource.camera,
          maxDuration: const Duration(seconds: 30),
        );
      }
      if (picked == null) return;
      final file = picked;
      final bytes = await file.readAsBytes();
      if (!mounted) return;
      final savedToDevice = await _saveCaptureToDevice(file, isVideo: true);
      if (!mounted) return;
      final notice = savedToDevice
          ? null
          : 'Could not save the video to your device. It is still attached '
                'to this check-in.';
      if (bytes.length > maxVideoAttachmentBytes) {
        setState(() {
          _mediaNotice = notice;
          _error = 'That video is over 20 MB. Try a shorter clip.';
        });
        return;
      }
      setState(() {
        _photoBytes = null;
        _photoName = null;
        _photoMime = null;
        _videoBytes = bytes;
        _videoName = _nameOr(file.name, 'video.mp4');
        _videoMime = _mimeFor(file.mimeType, _videoName!, image: false);
        _mediaNotice = notice;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() => _error = 'Could not open the video camera.');
    } finally {
      if (mounted) setState(() => _picking = false);
    }
  }

  /// Picks "at home": clear any place or fix so the request carries neither.
  void _selectAtHome() {
    if (_saving) return;
    setState(() {
      _atHome = true;
      _venue = null;
      _lat = null;
      _lng = null;
      _locationMessage = null;
      _needsSettings = false;
      _needsService = false;
    });
  }

  void _clearVenue() {
    setState(() => _venue = null);
  }

  void _clearAtHome() {
    setState(() => _atHome = false);
  }

  /// "Nearby" asks once per sheet, then uses the fix only to ask the server for
  /// local venues and external OpenStreetMap suggestions.
  Future<void> _useNearby() async {
    if (_saving || _locating) return;
    if (!_nearbyConsent) {
      final accepted = await _askNearbyConsent();
      if (accepted != true || !mounted) return;
      setState(() => _nearbyConsent = true);
    }
    setState(() => _atHome = false);
    final position = await _requestPosition();
    if (position == null || !mounted) return;
    // Rounded to ~100 m: enough for suggestions, no sharper than the consent
    // copy promises.
    setState(() {
      _lat = double.parse(position.latitude.toStringAsFixed(3));
      _lng = double.parse(position.longitude.toStringAsFixed(3));
    });
    await _openVenuePicker(source: 'all', consent: true);
  }

  Future<bool?> _askNearbyConsent() {
    return showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Use your approximate location?'),
        content: const Text(
          "We'll send your approximate location (~100 m) to Photon "
          '(OpenStreetMap) to suggest nearby places. Sodapop does not store it.',
        ),
        actions: [
          TextButton(
            key: const Key('nearby-consent-cancel'),
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Not now'),
          ),
          FilledButton(
            key: const Key('nearby-consent-allow'),
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Allow'),
          ),
        ],
      ),
    );
  }

  Future<void> _openVenuePicker({
    String source = 'local',
    bool consent = false,
  }) async {
    if (_saving) return;
    final choice = await showModalBottomSheet<_VenueChoice>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      shape: _topRounded,
      builder: (_) => _VenuePickerSheet(
        lat: _lat,
        lng: _lng,
        source: source,
        consent: consent,
      ),
    );
    if (choice == null || !mounted) return;
    setState(() {
      _venue = choice.venue;
      if (choice.venue != null) _atHome = false;
    });
  }

  Future<void> _openFriendPicker() async {
    if (_saving) return;
    final chosen = await showModalBottomSheet<List<FriendUser>>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      shape: _topRounded,
      builder: (_) => _FriendPickerSheet(
        selectedIds: _tagged.map((friend) => friend.id).toSet(),
      ),
    );
    if (chosen == null || !mounted) return;
    setState(() {
      _tagged
        ..clear()
        ..addAll(chosen);
    });
  }

  static Future<Position> _defaultFix() => Geolocator.getCurrentPosition(
    locationSettings: const LocationSettings(
      accuracy: LocationAccuracy.medium,
      timeLimit: Duration(seconds: 10),
    ),
  );

  /// One deliberate tap asks for permission, then returns a fix for nearby
  /// venue suggestions. Every failure is reported inline and leaves the sheet
  /// fully usable; nothing retries on its own.
  Future<Position?> _requestPosition() async {
    setState(() {
      _locating = true;
      _locationMessage = null;
      _needsSettings = false;
      _needsService = false;
    });
    try {
      final enabled =
          await (widget.serviceChecker ??
              Geolocator.isLocationServiceEnabled)();
      if (!mounted) return null;
      if (!enabled) {
        setState(() {
          _locating = false;
          _needsService = true;
          _locationMessage =
              'Location services are off. Turn them on for nearby places, or '
              'log this one at home.';
        });
        return null;
      }

      var permission =
          await (widget.permissionChecker ?? Geolocator.checkPermission)();
      if (permission == LocationPermission.denied) {
        permission =
            await (widget.permissionRequester ??
                Geolocator.requestPermission)();
      }
      if (!mounted) return null;
      if (permission == LocationPermission.deniedForever) {
        setState(() {
          _locating = false;
          _needsSettings = true;
          _locationMessage =
              'Location is blocked for Sodapop. Allow it in settings for '
              'nearby places, or log this one at home.';
        });
        return null;
      }
      if (permission == LocationPermission.denied ||
          permission == LocationPermission.unableToDetermine) {
        setState(() {
          _locating = false;
          _locationMessage =
              'Location permission was declined. Nothing is shared. You can '
              'still pick a venue or log this one at home.';
        });
        return null;
      }

      final position = await (widget.locationProvider ?? _defaultFix)();
      if (!mounted) return null;
      setState(() => _locating = false);
      return position;
    } on TimeoutException {
      if (!mounted) return null;
      setState(() {
        _locating = false;
        _locationMessage = 'Finding your location took too long. Try again.';
      });
      return null;
    } on LocationServiceDisabledException {
      if (!mounted) return null;
      setState(() {
        _locating = false;
        _needsService = true;
        _locationMessage =
            'Location services are off. Turn them on for nearby places, or '
            'log this one at home.';
      });
      return null;
    } on PermissionDeniedException {
      if (!mounted) return null;
      setState(() {
        _locating = false;
        _locationMessage =
            'Location permission is needed for nearby places. You can still '
            'pick a venue or log this one at home.';
      });
      return null;
    } catch (_) {
      if (!mounted) return null;
      setState(() {
        _locating = false;
        _locationMessage = 'Could not read your location. Try again.';
      });
      return null;
    }
  }

  void _clearLocation() {
    setState(() {
      _lat = null;
      _lng = null;
      _locationMessage = null;
      _needsSettings = false;
      _needsService = false;
    });
  }

  Future<void> _openSettings() async {
    await (widget.settingsOpener ?? Geolocator.openAppSettings)();
  }

  Future<void> _openLocationSettings() async {
    await (widget.serviceSettingsOpener ?? Geolocator.openLocationSettings)();
  }

  /// Validates the price fields. Returns the parsed price when the row is
  /// usable; otherwise sets the field error and returns null.
  ///
  /// A blank amount means "no price": any currency text is ignored, so
  /// clearing the amount clears the whole row (spec §3).
  ParsedPrice? _validatePrice() {
    final parsed = parsePriceCents(_price.text);
    final currency = _currency.text.trim().toUpperCase();
    String? priceError;
    String? currencyError;
    if (parsed.isInvalid) {
      priceError = 'Enter an amount like 2.50.';
    } else if (!parsed.isBlank &&
        currency.isNotEmpty &&
        !RegExp(r'^[A-Z]{3}$').hasMatch(currency)) {
      currencyError = 'Use a three-letter code like EUR.';
    }
    if (priceError != null || currencyError != null) {
      setState(() {
        _priceError = priceError;
        _currencyError = currencyError;
      });
      return null;
    }
    return parsed;
  }

  Future<void> _save() async {
    if (_saving) return;
    FocusScope.of(context).unfocus();
    setState(() {
      _saving = true;
      _error = null;
      _priceError = null;
      _currencyError = null;
    });

    final price = _validatePrice();
    if (price == null) {
      setState(() => _saving = false);
      return;
    }
    final currency = _currency.text.trim().toUpperCase();

    final api = ref.read(apiProvider);
    final messenger = ScaffoldMessenger.of(context);
    final rating = _notRated ? null : _quarters;
    final key = _key ??= newIdempotencyKey();
    final video = _videoBytes;
    final existing = widget.existing;
    try {
      if (existing != null) {
        // Edit mode: a partial PATCH. A failed write surfaces its server error
        // instead of queueing — edits need connectivity to be meaningful.
        final updated = await api.updateCheckin(
          existing.id,
          rating: rating,
          clearRating: rating == null,
          // Serving is not on the detail payload, so it is only sent when the
          // user actually picked one here; otherwise the stored value stands.
          serving: _servingTouched ? _serving : null,
          prepMethod: _prepMethod,
          prepNote: _prepNote.text,
          note: _noteText,
          venueId: _venueId,
          clearVenue: _venueId == null && existing.venueId != null,
          visibility: _visibility,
          priceCents: price.cents,
          clearPrice: price.isBlank,
          priceCurrency: price.isBlank ? null : currency,
        );
        if (!mounted) return;
        unawaited(_rememberCurrency(currency));
        messenger.showSnackBar(
          const SnackBar(content: Text('Check-in updated')),
        );
        Navigator.of(context).pop(CheckinSave.saved(updated.id));
        return;
      }

      final id = await api.createCheckin(
        drinkId: widget.drink.id,
        rating: rating,
        note: _noteText,
        venueId: _venueId,
        serving: _serving,
        prepMethod: _prepMethod,
        prepNote: _prepNote.text,
        visibility: _visibility,
        idempotencyKey: key,
        lat: _atHome ? null : _lat,
        lng: _atHome ? null : _lng,
        atHome: _atHome,
        friendIds: _tagged.map((friend) => friend.id).toList(),
        photo: video ?? _photoBytes,
        photoFilename: video != null ? _videoName : _photoName,
        photoMime: video != null ? _videoMime : _photoMime,
        priceCents: price.cents,
        priceCurrency: price.cents == null ? null : currency,
      );
      if (!mounted) return;
      unawaited(_rememberCurrency(currency));
      final shelfVenueId = _venueId;
      final shelfSlug = widget.drink.slug;
      messenger.showSnackBar(
        SnackBar(
          content: const Text('Check-in saved'),
          action: shelfVenueId != null && shelfSlug.isNotEmpty
              ? SnackBarAction(
                  label: 'Add to the shelf',
                  onPressed: () =>
                      _addToShelf(api, shelfVenueId, shelfSlug, messenger),
                )
              : null,
        ),
      );
      Navigator.of(context).pop(CheckinSave.saved(id));
    } catch (error) {
      if (!mounted) return;
      if (error is ApiException && error.code == 'edit_window_closed') {
        setState(() {
          _saving = false;
          _error = 'Check-ins can be edited for 24 hours.';
        });
        return;
      }
      final status = _statusOf(error);
      if (status != null && status >= 400 && status < 500) {
        setState(() {
          _saving = false;
          _error = ApiClient.describe(error).message;
        });
        return;
      }
      if (existing != null) {
        // No outbox for edits: the sheet stays open with the failure.
        setState(() {
          _saving = false;
          _error = ApiClient.describe(error).message;
        });
        return;
      }
      if (video != null) {
        setState(() {
          _saving = false;
          _error = 'Video check-ins need a connection. Try again when online.';
        });
        return;
      }
      await _queue(rating, key);
    }
  }

  /// Offered from the success snackbar: the check-in already proves the drink
  /// is here, so this adds it to the venue's shelf without a price.
  Future<void> _addToShelf(
    ApiClient api,
    int venueId,
    String drinkSlug,
    ScaffoldMessengerState messenger,
  ) async {
    try {
      await api.reportVenueShelf(venueId, drinkSlug: drinkSlug);
      messenger
        ..hideCurrentSnackBar()
        ..showSnackBar(const SnackBar(content: Text('Added to the shelf')));
    } catch (error) {
      messenger
        ..hideCurrentSnackBar()
        ..showSnackBar(
          SnackBar(content: Text(ApiClient.describe(error).message)),
        );
    }
  }

  Future<void> _queue(int? rating, String key) async {
    final bool photoKept;
    try {
      photoKept = await CheckinOutbox().enqueue(
        {
          'drink_id': widget.drink.id,
          'rating': rating,
          'note': _noteText,
          'venue_id': _venueId,
          'at_home': _atHome,
          'serving': _serving,
          'prep_method': _prepMethod,
          'prep_note': _prepNote.text,
          'visibility': _visibility,
          'idempotency_key': key,
          if (!_atHome && _lat != null && _lng != null) 'lat': _lat,
          if (!_atHome && _lat != null && _lng != null) 'lng': _lng,
          if (_tagged.isNotEmpty)
            'friend_ids': _tagged.map((friend) => friend.id).toList(),
        },
        photo: _photoBytes,
        photoFilename: _photoName,
        photoMime: _photoMime,
      );
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _saving = false;
        _error = 'Could not save offline. Try again.';
      });
      return;
    }

    if (!mounted) return;
    final droppedPhoto = _photoBytes != null && !photoKept;
    final messenger = ScaffoldMessenger.of(context);
    Navigator.of(context).pop(const CheckinSave.queued());
    messenger.showSnackBar(
      SnackBar(
        content: Text(
          droppedPhoto
              ? 'Saved offline without the photo. It was too large to keep.'
              : 'Saved offline',
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return SafeArea(
      top: false,
      child: Padding(
        padding: EdgeInsets.only(
          bottom: MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: SingleChildScrollView(
          keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
          padding: const EdgeInsets.fromLTRB(20, 16, 20, 24),
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 520),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Center(
                    child: Container(
                      width: 42,
                      height: 4,
                      decoration: BoxDecoration(
                        color: theme.dividerColor,
                        borderRadius: BorderRadius.circular(2),
                      ),
                    ),
                  ),
                  const SizedBox(height: 18),
                  Text(
                    _isEdit ? 'Edit check-in' : 'Log a soda',
                    style: theme.textTheme.labelSmall?.copyWith(
                      letterSpacing: 1.4,
                      fontWeight: FontWeight.w700,
                      color: theme.colorScheme.onSurfaceVariant,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    widget.drink.name,
                    style: theme.textTheme.headlineSmall?.copyWith(
                      fontWeight: FontWeight.w800,
                      letterSpacing: -0.4,
                    ),
                  ),
                  if (widget.drink.subtitle.isNotEmpty)
                    Text(
                      widget.drink.subtitle,
                      style: theme.textTheme.bodyMedium?.copyWith(
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                  const SizedBox(height: 24),
                  _ratingSection(theme),
                  const SizedBox(height: 22),
                  _servingSection(theme),
                  const SizedBox(height: 22),
                  _preparationSection(theme),
                  const SizedBox(height: 22),
                  _friendsSection(theme),
                  const SizedBox(height: 22),
                  _venueSection(theme),
                  const SizedBox(height: 22),
                  _visibilitySection(theme),
                  const SizedBox(height: 22),
                  _noteSection(theme),
                  const SizedBox(height: 22),
                  _priceSection(theme),
                  // PATCH carries no photo field, so edit mode hides the
                  // attachment section and leaves the existing photo alone.
                  if (!_isEdit) ...[
                    const SizedBox(height: 22),
                    _attachmentSection(theme),
                  ],
                  if (_error != null) ...[
                    const SizedBox(height: 16),
                    _errorBanner(theme),
                  ],
                  const SizedBox(height: 20),
                  FilledButton(
                    key: const Key('checkin-save'),
                    onPressed: _saving || _picking || _locating ? null : _save,
                    child: Text(
                      _saving
                          ? 'Saving…'
                          : (_isEdit ? 'Save changes' : 'Save check-in'),
                    ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }

  Widget _ratingSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            Text(
              'Your rating',
              style: theme.textTheme.titleMedium?.copyWith(
                fontWeight: FontWeight.w700,
              ),
            ),
            const Spacer(),
            Text(
              _ratingText,
              style: theme.textTheme.titleLarge?.copyWith(
                color: Soda.tangerine,
                fontWeight: FontWeight.w800,
                fontFeatures: const [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
        Semantics(
          label: 'Rating',
          child: Slider(
            value: _quarters.toDouble(),
            min: 0,
            max: 20,
            divisions: 20,
            activeColor: Soda.tangerine,
            label: _ratingText,
            onChanged: (value) {
              final quarters = value.round();
              setState(() {
                _quarters = quarters;
                _notRated = quarters == 0;
              });
            },
          ),
        ),
        Align(
          alignment: Alignment.centerLeft,
          child: ChoiceChip(
            label: const Text('Not rated'),
            selected: _notRated,
            showCheckmark: false,
            selectedColor: theme.colorScheme.primary,
            side: BorderSide(
              color: theme.colorScheme.onSurface.withValues(alpha: 0.16),
            ),
            labelStyle: theme.textTheme.labelLarge?.copyWith(
              fontWeight: FontWeight.w600,
              color: _notRated
                  ? theme.colorScheme.onPrimary
                  : theme.colorScheme.onSurfaceVariant,
            ),
            onSelected: (selected) {
              if (!selected) return;
              setState(() {
                _notRated = true;
                _quarters = 0;
              });
            },
          ),
        ),
      ],
    );
  }

  Widget _servingSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Serving'),
        const SizedBox(height: 8),
        SodaSegmented<String>(
          options: _servings,
          selected: _serving,
          onChanged: (value) {
            if (_saving) return;
            setState(() {
              _serving = value;
              _servingTouched = true;
            });
          },
        ),
      ],
    );
  }

  Widget _preparationSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Preparation', trailing: 'Optional'),
        const SizedBox(height: 8),
        DropdownButtonFormField<String>(
          key: const Key('checkin-prep-method'),
          initialValue: _prepMethod,
          isExpanded: true,
          decoration: const InputDecoration(labelText: 'Method'),
          items: [
            for (final (value, label) in _prepMethods)
              DropdownMenuItem(value: value, child: Text(label)),
          ],
          onChanged: (value) {
            if (value == null || _saving) return;
            setState(() => _prepMethod = value);
          },
        ),
        if (_prepMethod != 'none') ...[
          const SizedBox(height: 10),
          TextField(
            key: const Key('checkin-prep-note'),
            controller: _prepNote,
            maxLength: 280,
            minLines: 1,
            maxLines: 3,
            textCapitalization: TextCapitalization.sentences,
            decoration: const InputDecoration(
              labelText: 'Preparation note',
              hintText: 'Steeped four minutes, no milk.',
            ),
          ),
        ],
      ],
    );
  }

  Widget _friendsSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'With friends', trailing: 'Optional'),
        const SizedBox(height: 8),
        if (_tagged.isEmpty)
          OutlinedButton.icon(
            key: const Key('checkin-friends'),
            onPressed: _saving ? null : _openFriendPicker,
            icon: const Icon(Icons.group_add_outlined, size: 18),
            label: const Text('Tag friends'),
            style: _outlinedStyle(theme),
          )
        else
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              for (final friend in _tagged)
                InputChip(
                  key: Key('checkin-friend-${friend.id}'),
                  avatar: const Icon(Icons.person_outline_rounded, size: 16),
                  label: Text(
                    friend.displayName.isEmpty
                        ? '@${friend.handle}'
                        : friend.displayName,
                  ),
                  deleteButtonTooltipMessage: 'Remove tagged friend',
                  onDeleted: _saving
                      ? null
                      : () => setState(
                          () =>
                              _tagged.removeWhere((row) => row.id == friend.id),
                        ),
                ),
              ActionChip(
                key: const Key('checkin-friends-edit'),
                avatar: const Icon(Icons.edit_outlined, size: 16),
                label: const Text('Edit'),
                onPressed: _saving ? null : _openFriendPicker,
              ),
            ],
          ),
        const SizedBox(height: 8),
        Text(
          'They appear on the check-in with you.',
          style: theme.textTheme.bodySmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
      ],
    );
  }

  Widget _venueSection(ThemeData theme) {
    final venue = _venue;
    final hasFix = _lat != null && _lng != null;
    final hint = _atHome
        ? 'Logged as @home. No location leaves this device.'
        : hasFix
        ? 'Nearby places are sorted by distance. Your location is only used '
              'to ask for suggestions.'
        : 'Log it at home, see nearby places, or search for a venue.';
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Where', trailing: 'Optional'),
        const SizedBox(height: 8),
        Text(
          hint,
          style: theme.textTheme.bodySmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
        const SizedBox(height: 10),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            OutlinedButton.icon(
              key: const Key('checkin-at-home'),
              onPressed: _saving ? null : _selectAtHome,
              icon: const Icon(Icons.home_outlined, size: 18),
              label: const Text('At home'),
              style: _outlinedStyle(theme),
            ),
            OutlinedButton.icon(
              key: const Key('checkin-nearby'),
              onPressed: _locating || _saving ? null : _useNearby,
              icon: _locating
                  ? const SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.near_me_outlined, size: 18),
              label: Text(_locating ? 'Finding you…' : 'Nearby'),
              style: _outlinedStyle(theme),
            ),
            OutlinedButton.icon(
              key: const Key('checkin-choose-venue'),
              onPressed: _saving ? null : () => _openVenuePicker(),
              icon: const Icon(Icons.place_outlined, size: 18),
              label: const Text('Choose a venue'),
              style: _outlinedStyle(theme),
            ),
          ],
        ),
        if (_atHome || venue != null || hasFix) ...[
          const SizedBox(height: 10),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              if (_atHome)
                InputChip(
                  key: const Key('checkin-at-home-chip'),
                  avatar: const Icon(Icons.home_outlined, size: 16),
                  label: const Text('@home'),
                  deleteButtonTooltipMessage: 'Remove @home',
                  onDeleted: _saving ? null : _clearAtHome,
                ),
              if (venue != null)
                InputChip(
                  key: const Key('venue-chip'),
                  avatar: const Icon(Icons.place_outlined, size: 16),
                  label: Text(
                    venue.isExternal ? '${venue.name} · OSM' : venue.name,
                  ),
                  deleteButtonTooltipMessage: 'Remove venue',
                  onDeleted: _saving ? null : _clearVenue,
                ),
              if (hasFix && !_atHome)
                InputChip(
                  key: const Key('checkin-location-chip'),
                  avatar: const Icon(Icons.near_me_outlined, size: 16),
                  label: const Text('Nearby location'),
                  deleteButtonTooltipMessage: 'Clear nearby location',
                  onDeleted: _saving ? null : _clearLocation,
                ),
            ],
          ),
        ],
        if (_locationMessage != null) ...[
          const SizedBox(height: 10),
          _locationNotice(theme),
        ],
      ],
    );
  }

  Widget _locationNotice(ThemeData theme) {
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 6),
      decoration: BoxDecoration(
        color: theme.colorScheme.secondaryContainer.withValues(alpha: 0.55),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Icon(
                Icons.info_outline_rounded,
                size: 18,
                color: theme.colorScheme.onSecondaryContainer,
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  _locationMessage ?? '',
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.onSecondaryContainer,
                  ),
                ),
              ),
            ],
          ),
          if (_needsSettings)
            Align(
              alignment: Alignment.centerRight,
              child: TextButton(
                key: const Key('checkin-open-settings'),
                onPressed: _openSettings,
                child: const Text('Open settings'),
              ),
            ),
          if (_needsService)
            Align(
              alignment: Alignment.centerRight,
              child: TextButton(
                key: const Key('checkin-enable-services'),
                onPressed: _openLocationSettings,
                child: const Text('Enable location services'),
              ),
            ),
        ],
      ),
    );
  }

  Widget _visibilitySection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Who can see it'),
        const SizedBox(height: 8),
        SodaSegmented<String>(
          options: _visibilities,
          selected: _visibility,
          onChanged: (value) {
            if (_saving) return;
            setState(() => _visibility = value);
          },
        ),
        const SizedBox(height: 8),
        Text(
          _visibilityHint,
          style: theme.textTheme.bodySmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
      ],
    );
  }

  Widget _noteSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Note', trailing: 'Optional'),
        const SizedBox(height: 8),
        TextField(
          key: const Key('checkin-note'),
          controller: _note,
          maxLength: 1000,
          minLines: 2,
          maxLines: 6,
          textCapitalization: TextCapitalization.sentences,
          keyboardType: TextInputType.multiline,
          decoration: const InputDecoration(
            hintText: 'Sharp ginger, low sweetness, would buy again.',
            alignLabelWithHint: true,
          ),
        ),
      ],
    );
  }

  Widget _priceSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Price', trailing: 'Optional'),
        const SizedBox(height: 8),
        Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Expanded(
              flex: 3,
              child: TextField(
                key: const Key('checkin-price'),
                controller: _price,
                keyboardType: const TextInputType.numberWithOptions(
                  decimal: true,
                ),
                inputFormatters: [
                  FilteringTextInputFormatter.allow(RegExp(r'[0-9.]')),
                ],
                decoration: InputDecoration(
                  labelText: 'Amount paid',
                  hintText: '2.50',
                  errorText: _priceError,
                ),
                onChanged: (_) {
                  if (_priceError != null || _currencyError != null) {
                    setState(() {
                      _priceError = null;
                      _currencyError = null;
                    });
                  }
                },
              ),
            ),
            const SizedBox(width: 10),
            Expanded(
              flex: 2,
              child: TextField(
                key: const Key('checkin-price-currency'),
                controller: _currency,
                textCapitalization: TextCapitalization.characters,
                inputFormatters: [
                  FilteringTextInputFormatter.allow(RegExp(r'[A-Za-z]')),
                  LengthLimitingTextInputFormatter(3),
                  const _UpperCaseTextFormatter(),
                ],
                decoration: InputDecoration(
                  labelText: 'Currency',
                  hintText: 'EUR',
                  errorText: _currencyError,
                  suffixIcon: _currencyPicker(theme),
                ),
                onChanged: (_) {
                  if (_priceError != null || _currencyError != null) {
                    setState(() {
                      _priceError = null;
                      _currencyError = null;
                    });
                  }
                },
              ),
            ),
          ],
        ),
        const SizedBox(height: 8),
        Text(
          'A three-letter currency code. Used only for your own spend totals.',
          style: theme.textTheme.bodySmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
      ],
    );
  }

  /// Curated picker beside the currency field. Typing stays possible for codes
  /// outside this short list; the menu is a shortcut, not the limit.
  Widget _currencyPicker(ThemeData theme) {
    return PopupMenuButton<String>(
      key: const Key('checkin-price-currency-menu'),
      tooltip: 'Pick a currency',
      icon: const Icon(Icons.arrow_drop_down_rounded),
      onSelected: (code) {
        setState(() {
          _currency.text = code;
          _currencyError = null;
        });
      },
      itemBuilder: (_) => [
        for (final (code, label) in _currencies)
          PopupMenuItem(value: code, child: Text('$code · $label')),
      ],
    );
  }

  /// A short ISO-4217 set: enough for most pours without a 180-item menu.
  static const _currencies = <(String, String)>[
    ('EUR', 'Euro'),
    ('USD', 'US dollar'),
    ('GBP', 'Pound sterling'),
    ('CAD', 'Canadian dollar'),
    ('AUD', 'Australian dollar'),
    ('NZD', 'New Zealand dollar'),
    ('CHF', 'Swiss franc'),
    ('SEK', 'Swedish krona'),
    ('NOK', 'Norwegian krone'),
    ('DKK', 'Danish krone'),
    ('PLN', 'Polish złoty'),
    ('CZK', 'Czech koruna'),
    ('JPY', 'Japanese yen'),
    ('BRL', 'Brazilian real'),
    ('MXN', 'Mexican peso'),
    ('INR', 'Indian rupee'),
    ('ZAR', 'South African rand'),
  ];

  Widget _attachmentSection(ThemeData theme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionTitle(theme, 'Photo or video', trailing: 'Optional'),
        const SizedBox(height: 4),
        Text(
          'One attachment. Photos can wait offline; video needs a connection.',
          style: theme.textTheme.bodySmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
        const SizedBox(height: 10),
        if (_photoBytes != null)
          _mediaRow(
            theme,
            preview: ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: Image.memory(
                _photoBytes!,
                width: 64,
                height: 64,
                fit: BoxFit.cover,
                gaplessPlayback: true,
                errorBuilder: (_, _, _) => Container(
                  width: 64,
                  height: 64,
                  color: theme.colorScheme.surfaceContainerHighest,
                  child: const Icon(Icons.broken_image_outlined),
                ),
              ),
            ),
            label: 'Photo attached',
            onRemove: _saving ? null : _removePhoto,
            showRotate: true,
            onRotate:
                _saving || _picking || _rotating ? null : _rotatePhoto,
          )
        else if (_hasVideo)
          _mediaRow(
            theme,
            preview: Container(
              width: 64,
              height: 64,
              decoration: BoxDecoration(
                color: theme.colorScheme.primary.withValues(alpha: 0.22),
                borderRadius: BorderRadius.circular(10),
              ),
              child: Icon(
                Icons.videocam_outlined,
                color: theme.colorScheme.onSurface,
              ),
            ),
            label: 'Video attached',
            onRemove: _saving ? null : _removeVideo,
          )
        else
          Row(
            children: [
              Expanded(
                child: OutlinedButton.icon(
                  onPressed: _saving || _picking ? null : _pickPhoto,
                  icon: const Icon(Icons.photo_camera_outlined, size: 18),
                  label: Text(_picking ? 'Opening…' : 'Add a photo'),
                  style: _outlinedStyle(theme),
                ),
              ),
              const SizedBox(width: 8),
              Expanded(
                child: OutlinedButton.icon(
                  onPressed: _saving || _picking ? null : _pickVideo,
                  icon: const Icon(Icons.videocam_outlined, size: 18),
                  label: const Text('Add a video'),
                  style: _outlinedStyle(theme),
                ),
              ),
            ],
          ),
        if (_mediaNotice != null) ...[
          const SizedBox(height: 8),
          _mediaNoticeBanner(theme),
        ],
      ],
    );
  }

  Widget _mediaNoticeBanner(ThemeData theme) {
    return Semantics(
      liveRegion: true,
      child: Container(
        key: const Key('checkin-media-notice'),
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: theme.colorScheme.secondaryContainer.withValues(alpha: 0.55),
          borderRadius: BorderRadius.circular(12),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(
              Icons.info_outline_rounded,
              size: 18,
              color: theme.colorScheme.onSecondaryContainer,
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                _mediaNotice!,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSecondaryContainer,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _mediaRow(
    ThemeData theme, {
    required Widget preview,
    required String label,
    required VoidCallback? onRemove,
    bool showRotate = false,
    VoidCallback? onRotate,
  }) {
    return Container(
      padding: const EdgeInsets.all(8),
      decoration: BoxDecoration(
        color: theme.colorScheme.onSurface.withValues(alpha: 0.04),
        borderRadius: BorderRadius.circular(14),
        border: Border.all(
          color: theme.colorScheme.onSurface.withValues(alpha: 0.1),
        ),
      ),
      child: Row(
        children: [
          preview,
          const SizedBox(width: 12),
          Expanded(
            child: Text(
              label,
              style: theme.textTheme.bodyMedium?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
          ),
          if (showRotate)
            TextButton(
              key: const Key('checkin-photo-rotate'),
              onPressed: onRotate,
              child: const Text('Rotate'),
            ),
          TextButton(onPressed: onRemove, child: const Text('Remove')),
        ],
      ),
    );
  }

  Widget _errorBanner(ThemeData theme) {
    return Semantics(
      liveRegion: true,
      child: Container(
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: theme.colorScheme.error.withValues(alpha: 0.08),
          borderRadius: BorderRadius.circular(12),
          border: Border.all(
            color: theme.colorScheme.error.withValues(alpha: 0.3),
          ),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(
              Icons.error_outline_rounded,
              size: 18,
              color: theme.colorScheme.error,
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                _error!,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.error,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _sectionTitle(ThemeData theme, String title, {String? trailing}) {
    return Row(
      crossAxisAlignment: CrossAxisAlignment.baseline,
      textBaseline: TextBaseline.alphabetic,
      children: [
        Expanded(
          child: Text(
            title,
            style: theme.textTheme.titleMedium?.copyWith(
              fontWeight: FontWeight.w700,
            ),
          ),
        ),
        if (trailing != null)
          Text(
            trailing,
            style: theme.textTheme.bodySmall?.copyWith(
              color: theme.colorScheme.onSurfaceVariant,
            ),
          ),
      ],
    );
  }

  ButtonStyle _outlinedStyle(ThemeData theme) => OutlinedButton.styleFrom(
    minimumSize: const Size(0, 48),
    foregroundColor: theme.colorScheme.onSurface,
    side: BorderSide(
      color: theme.colorScheme.onSurface.withValues(alpha: 0.18),
    ),
    shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
  );

  static const _topRounded = RoundedRectangleBorder(
    borderRadius: BorderRadius.vertical(top: Radius.circular(24)),
  );

  static int? _statusOf(Object error) {
    if (error is ApiException) return error.statusCode;
    if (error is DioException) return error.response?.statusCode;
    return null;
  }

  static String _nameOr(String raw, String fallback) {
    final name = raw.trim();
    return name.isEmpty ? fallback : name;
  }

  static String _mimeFor(String? declared, String name, {required bool image}) {
    final mime = declared?.trim() ?? '';
    if (mime.contains('/') &&
        (image ? mime.startsWith('image/') : mime.startsWith('video/'))) {
      return mime;
    }
    final dot = name.lastIndexOf('.');
    final ext = dot == -1 ? '' : name.substring(dot + 1).toLowerCase();
    if (image) {
      switch (ext) {
        case 'png':
          return 'image/png';
        case 'webp':
          return 'image/webp';
        case 'gif':
          return 'image/gif';
        default:
          return 'image/jpeg';
      }
    }
    switch (ext) {
      case 'mov':
        return 'video/quicktime';
      case 'webm':
        return 'video/webm';
      default:
        return 'video/mp4';
    }
  }
}

/// Upper-cases currency input as it is typed or pasted. Kept ASCII-only so the
/// value is exactly what the server's ISO-4217 check expects.
class _UpperCaseTextFormatter extends TextInputFormatter {
  const _UpperCaseTextFormatter();

  @override
  TextEditingValue formatEditUpdate(
    TextEditingValue oldValue,
    TextEditingValue newValue,
  ) {
    final text = newValue.text
        .replaceAll(RegExp('[^A-Za-z]'), '')
        .toUpperCase();
    if (text == newValue.text) return newValue;
    return newValue.copyWith(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
      composing: TextRange.empty,
    );
  }
}

/// Camera or gallery, picked in a small sheet. The chosen source is the
/// sheet's result; dismissing it returns null.
class _PhotoSourceSheet extends StatelessWidget {
  const _PhotoSourceSheet();

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return SafeArea(
      top: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 12, 12, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Center(
              child: Container(
                width: 42,
                height: 4,
                decoration: BoxDecoration(
                  color: theme.dividerColor,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
            ),
            const SizedBox(height: 10),
            ListTile(
              leading: const Icon(Icons.photo_camera_outlined),
              title: const Text('Take a photo'),
              onTap: () => Navigator.of(context).pop(ImageSource.camera),
            ),
            ListTile(
              leading: const Icon(Icons.photo_library_outlined),
              title: const Text('Choose from gallery'),
              onTap: () => Navigator.of(context).pop(ImageSource.gallery),
            ),
          ],
        ),
      ),
    );
  }
}

/// A venue result plus the explicit "no venue" choice, which is distinct from
/// dismissing the picker.
class _VenueChoice {
  const _VenueChoice(this.venue);

  final Venue? venue;
}

class _VenuePickerSheet extends ConsumerStatefulWidget {
  const _VenuePickerSheet({
    this.lat,
    this.lng,
    this.source = 'local',
    this.consent = false,
  });

  /// A fix lets the picker open on nearby venues and order search results.
  final double? lat;
  final double? lng;

  /// `local` for a plain search, `all` after the Nearby consent flow.
  final String source;
  final bool consent;

  @override
  ConsumerState<_VenuePickerSheet> createState() => _VenuePickerSheetState();
}

class _VenuePickerSheetState extends ConsumerState<_VenuePickerSheet> {
  static const _searchRadiusM = 25000;

  final _query = TextEditingController();
  Timer? _debounce;
  List<Venue> _results = const [];
  bool _loading = false;
  bool _browsingNearby = false;
  bool _externalUnavailable = false;
  String? _error;
  String? _hint;
  int _requestId = 0;

  bool get _hasFix => widget.lat != null && widget.lng != null;
  bool get _includesExternal => widget.source != 'local';
  String get _queryText => _query.text.trim();
  String get _radiusLabel => '${_searchRadiusM ~/ 1000} km';

  List<Venue> get _localResults =>
      _results.where((venue) => !venue.isExternal).toList();
  List<Venue> get _externalResults =>
      _results.where((venue) => venue.isExternal).toList();

  String get _modeTitle {
    if (_browsingNearby) return 'Venues near you';
    if (_queryText.isNotEmpty) return 'Search results';
    return 'Search venues';
  }

  String get _modeSubtitle {
    if (_browsingNearby) return 'Nearest first · within $_radiusLabel';
    if (_queryText.isNotEmpty) {
      return _hasFix
          ? 'Nearest matches first, with distance'
          : 'Results are capped at ten';
    }
    return _hasFix
        ? 'Nearest first · within $_radiusLabel'
        : 'Turn on location in the check-in to see nearby venues.';
  }

  @override
  void initState() {
    super.initState();
    if (_hasFix) _loadNearby();
  }

  @override
  void dispose() {
    _debounce?.cancel();
    _query.dispose();
    super.dispose();
  }

  /// The browse state: every venue within range, nearest first. Only runs when
  /// the sheet was opened with a fix.
  Future<void> _loadNearby() async {
    if (!_hasFix) return;
    _debounce?.cancel();
    final request = ++_requestId;
    setState(() {
      _loading = true;
      _browsingNearby = true;
      _error = null;
      _hint = null;
    });
    try {
      final result = await ref
          .read(apiProvider)
          .venueSearch(
            '',
            lat: widget.lat,
            lng: widget.lng,
            radiusM: _searchRadiusM,
            source: widget.source,
            consent: widget.consent,
          );
      if (!mounted || request != _requestId) return;
      setState(() {
        _results = result.venues;
        _externalUnavailable = result.externalUnavailable;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || request != _requestId) return;
      setState(() {
        _loading = false;
        _results = const [];
        _error = ApiClient.describe(error).message;
      });
    }
  }

  void _onQueryChanged(String _) {
    _debounce?.cancel();
    final query = _query.text.trim();
    setState(() => _hint = null);
    if (query.isEmpty) {
      if (_hasFix) {
        _loadNearby();
      } else {
        setState(() {
          _results = const [];
          _error = null;
          _loading = false;
          _browsingNearby = false;
        });
      }
      return;
    }
    if (query.length < 2) {
      setState(() => _hint = 'Type at least two characters.');
      return;
    }
    // Short debounce keeps each keystroke from hitting the server.
    _debounce = Timer(const Duration(milliseconds: 300), _search);
  }

  Future<void> _search() async {
    _debounce?.cancel();
    final query = _query.text.trim();
    if (query.isEmpty) {
      if (_hasFix) {
        await _loadNearby();
      } else {
        setState(() {
          _results = const [];
          _error = null;
          _hint = null;
          _loading = false;
          _browsingNearby = false;
        });
      }
      return;
    }
    if (query.length < 2) {
      setState(() => _hint = 'Type at least two characters.');
      return;
    }
    final request = ++_requestId;
    setState(() {
      _loading = true;
      _browsingNearby = false;
      _error = null;
      _hint = null;
    });
    try {
      final result = await ref
          .read(apiProvider)
          .venueSearch(
            query,
            lat: widget.lat,
            lng: widget.lng,
            radiusM: _hasFix ? _searchRadiusM : null,
            source: widget.source,
            consent: widget.consent,
          );
      if (!mounted || request != _requestId) return;
      setState(() {
        _results = result.venues;
        _externalUnavailable = result.externalUnavailable;
        _loading = false;
      });
    } catch (error) {
      if (!mounted || request != _requestId) return;
      setState(() {
        _loading = false;
        _error = ApiClient.describe(error).message;
      });
    }
  }

  void _choose(Venue? venue) {
    Navigator.of(context).pop(_VenueChoice(venue));
  }

  Future<void> _openCreate() async {
    final venue = await showModalBottomSheet<Venue>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      backgroundColor: Theme.of(context).colorScheme.surface,
      shape: _CheckinSheetState._topRounded,
      builder: (_) => _CreateVenueSheet(
        initialName: _query.text.trim(),
        lat: widget.lat,
        lng: widget.lng,
      ),
    );
    if (venue != null && mounted) _choose(venue);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final media = MediaQuery.of(context);
    final available = media.size.height - media.viewInsets.bottom;
    final height = (available * 0.72).clamp(240.0, 560.0).toDouble();
    return Padding(
      padding: EdgeInsets.only(bottom: media.viewInsets.bottom),
      child: SizedBox(
        height: height,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const SizedBox(height: 10),
            Center(
              child: Container(
                width: 42,
                height: 4,
                decoration: BoxDecoration(
                  color: theme.dividerColor,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 8, 8, 0),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      'Choose a venue',
                      style: theme.textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w800,
                      ),
                    ),
                  ),
                  TextButton(
                    onPressed: () => _choose(null),
                    child: const Text('No venue'),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 8, 20, 4),
              child: TextField(
                key: const Key('venue-query'),
                controller: _query,
                textInputAction: TextInputAction.search,
                decoration: InputDecoration(
                  hintText: 'Search by name or city',
                  suffixIcon: IconButton(
                    onPressed: _search,
                    tooltip: 'Search venues',
                    icon: const Icon(Icons.search_rounded),
                  ),
                ),
                onSubmitted: (_) => _search(),
                onChanged: _onQueryChanged,
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 8, 4),
              child: Row(
                children: [
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          _modeTitle,
                          style: theme.textTheme.labelLarge?.copyWith(
                            fontWeight: FontWeight.w700,
                          ),
                        ),
                        Text(
                          _modeSubtitle,
                          style: theme.textTheme.bodySmall?.copyWith(
                            color: theme.colorScheme.onSurfaceVariant,
                          ),
                        ),
                      ],
                    ),
                  ),
                  TextButton.icon(
                    key: const Key('venue-create'),
                    onPressed: _openCreate,
                    icon: const Icon(Icons.add_location_alt_outlined, size: 18),
                    label: const Text('Create venue'),
                  ),
                ],
              ),
            ),
            Expanded(child: _body(theme)),
          ],
        ),
      ),
    );
  }

  Widget _body(ThemeData theme) {
    if (_loading) {
      return SodaLoadingView(
        dense: true,
        label: _browsingNearby
            ? 'Finding venues near you…'
            : 'Searching venues…',
      );
    }
    if (_error != null) {
      return SingleChildScrollView(
        child: SodaStatusView(
          dense: true,
          icon: Icons.cloud_off_rounded,
          title: _browsingNearby
              ? 'Could not load nearby venues'
              : 'Could not search venues',
          message: _error,
          actionLabel: 'Try again',
          onAction: () {
            if (_browsingNearby) {
              _loadNearby();
            } else {
              _search();
            }
          },
        ),
      );
    }
    final query = _queryText;
    if (!_hasFix && query.isEmpty) {
      return SingleChildScrollView(
        child: SodaStatusView(
          dense: true,
          icon: Icons.place_outlined,
          title: 'Find the place',
          message:
              _hint ?? 'Search by name or city. Results are capped at ten.',
          actionLabel: 'Create a venue',
          onAction: _openCreate,
        ),
      );
    }
    if (_results.isEmpty) {
      if (_hint != null) {
        return SingleChildScrollView(
          child: SodaStatusView(
            dense: true,
            icon: Icons.keyboard_outlined,
            title: 'Keep typing',
            message: _hint,
            actionLabel: 'Create a venue',
            onAction: _openCreate,
          ),
        );
      }
      final nearbyEmpty = _browsingNearby && query.isEmpty;
      final emptyStatus = SodaStatusView(
        dense: true,
        icon: nearbyEmpty
            ? Icons.location_searching_rounded
            : Icons.search_off_rounded,
        title: nearbyEmpty
            ? 'No venues within $_radiusLabel'
            : 'No venues matched',
        message: nearbyEmpty
            ? 'Nothing is close enough yet. Create the place you are at, or '
                  'search by name.'
            : 'Try a shorter name, or add the place yourself.',
        actionLabel: 'Create a venue',
        onAction: _openCreate,
      );
      if (_includesExternal && _externalUnavailable) {
        return SingleChildScrollView(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [_externalNotice(theme), emptyStatus],
          ),
        );
      }
      return SingleChildScrollView(child: emptyStatus);
    }
    final localResults = _localResults;
    final externalResults = _externalResults;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (_hint != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 6),
            child: Text(
              _hint!,
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
          ),
        if (_includesExternal && _externalUnavailable) _externalNotice(theme),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(4, 0, 4, 20),
            keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
            children: [
              for (final venue in localResults) _venueTile(theme, venue),
              if (externalResults.isNotEmpty) ...[
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 14, 16, 6),
                  child: Row(
                    children: [
                      Icon(
                        Icons.public_rounded,
                        size: 16,
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                      const SizedBox(width: 6),
                      Text(
                        'From OpenStreetMap',
                        key: const Key('external-venue-group'),
                        style: theme.textTheme.labelLarge?.copyWith(
                          fontWeight: FontWeight.w700,
                          color: theme.colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ],
                  ),
                ),
                for (final venue in externalResults)
                  _venueTile(theme, venue, external: true),
              ],
            ],
          ),
        ),
      ],
    );
  }

  Widget _externalNotice(ThemeData theme) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 6),
      child: Container(
        key: const Key('external-unavailable'),
        padding: const EdgeInsets.all(10),
        decoration: BoxDecoration(
          color: theme.colorScheme.secondaryContainer.withValues(alpha: 0.55),
          borderRadius: BorderRadius.circular(12),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(
              Icons.info_outline_rounded,
              size: 18,
              color: theme.colorScheme.onSecondaryContainer,
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                'OpenStreetMap suggestions are unavailable right now. Sodapop '
                'venues still work.',
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSecondaryContainer,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _venueTile(ThemeData theme, Venue venue, {bool external = false}) {
    final meta = [
      if (venue.distanceM > 0) _distanceLabel(venue.distanceM),
      sodaVenueKind(venue.kind),
      venue.city,
      if (external && venue.provider.isNotEmpty) venue.provider,
    ].where((value) => value.isNotEmpty).join(' · ');
    return ListTile(
      leading: Icon(
        external ? Icons.public_rounded : Icons.place_outlined,
        color: theme.colorScheme.onSurfaceVariant,
      ),
      title: Text(
        venue.name,
        style: const TextStyle(fontWeight: FontWeight.w600),
      ),
      subtitle: meta.isEmpty ? null : Text(meta),
      trailing: external
          ? Text(
              'Suggestion',
              style: theme.textTheme.labelSmall?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            )
          : null,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      onTap: () => _choose(venue),
    );
  }

  static String _distanceLabel(int metres) {
    if (metres < 1000) return '$metres m';
    final km = metres / 1000;
    return '${km.toStringAsFixed(km < 10 ? 1 : 0)} km';
  }
}

/// Multi-select of accepted friends. The list is loaded lazily so opening the
/// check-in sheet never waits on the friends endpoint.
class _FriendPickerSheet extends ConsumerStatefulWidget {
  const _FriendPickerSheet({required this.selectedIds});

  final Set<String> selectedIds;

  @override
  ConsumerState<_FriendPickerSheet> createState() => _FriendPickerSheetState();
}

class _FriendPickerSheetState extends ConsumerState<_FriendPickerSheet> {
  static const _searchThreshold = 6;

  final _query = TextEditingController();
  final Set<String> _selected = {};
  List<FriendUser> _friends = const [];
  bool _loading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    _selected.addAll(widget.selectedIds);
    _load();
  }

  @override
  void dispose() {
    _query.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final directory = await ref.read(apiProvider).friends();
      if (!mounted) return;
      setState(() {
        _friends = directory.friends;
        _loading = false;
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = ApiClient.describe(error).message;
      });
    }
  }

  List<FriendUser> get _visible {
    final query = _query.text.trim().toLowerCase();
    if (query.isEmpty) return _friends;
    return _friends
        .where(
          (friend) =>
              friend.displayName.toLowerCase().contains(query) ||
              friend.handle.toLowerCase().contains(query),
        )
        .toList();
  }

  void _done() {
    Navigator.of(
      context,
    ).pop(_friends.where((friend) => _selected.contains(friend.id)).toList());
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final media = MediaQuery.of(context);
    final available = media.size.height - media.viewInsets.bottom;
    final height = (available * 0.72).clamp(240.0, 560.0).toDouble();
    return Padding(
      padding: EdgeInsets.only(bottom: media.viewInsets.bottom),
      child: SizedBox(
        height: height,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const SizedBox(height: 10),
            Center(
              child: Container(
                width: 42,
                height: 4,
                decoration: BoxDecoration(
                  color: theme.dividerColor,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 8, 8, 0),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      'Tag friends',
                      style: theme.textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w800,
                      ),
                    ),
                  ),
                  TextButton(
                    key: const Key('friend-picker-done'),
                    onPressed: _done,
                    child: const Text('Done'),
                  ),
                ],
              ),
            ),
            if (_friends.length > _searchThreshold)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 8, 20, 8),
                child: TextField(
                  key: const Key('friend-search'),
                  controller: _query,
                  decoration: const InputDecoration(
                    hintText: 'Search friends',
                    prefixIcon: Icon(Icons.search_rounded, size: 20),
                  ),
                  onChanged: (_) => setState(() {}),
                ),
              ),
            Expanded(child: _body(theme)),
          ],
        ),
      ),
    );
  }

  Widget _body(ThemeData theme) {
    if (_loading) {
      return const SodaLoadingView(dense: true, label: 'Loading friends…');
    }
    if (_error != null) {
      return SingleChildScrollView(
        child: SodaStatusView(
          dense: true,
          icon: Icons.cloud_off_rounded,
          title: 'Could not load friends',
          message: _error,
          actionLabel: 'Try again',
          onAction: _load,
        ),
      );
    }
    if (_friends.isEmpty) {
      return SingleChildScrollView(
        child: SodaStatusView(
          dense: true,
          icon: Icons.group_outlined,
          title: 'No friends yet',
          message: 'Add someone from the Friends tab, then tag them next time.',
          actionLabel: 'Close',
          onAction: () => Navigator.of(context).pop(const <FriendUser>[]),
        ),
      );
    }
    final visible = _visible;
    if (visible.isEmpty) {
      return const SingleChildScrollView(
        child: SodaStatusView(
          dense: true,
          icon: Icons.search_off_rounded,
          title: 'No friends matched',
          message: 'Try part of a name or handle.',
        ),
      );
    }
    return ListView.builder(
      padding: const EdgeInsets.fromLTRB(12, 0, 12, 20),
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      itemCount: visible.length,
      itemBuilder: (context, index) {
        final friend = visible[index];
        final name = friend.displayName.isEmpty
            ? '@${friend.handle}'
            : friend.displayName;
        return CheckboxListTile(
          key: Key('friend-pick-${friend.id}'),
          value: _selected.contains(friend.id),
          onChanged: (checked) {
            setState(() {
              if (checked ?? false) {
                _selected.add(friend.id);
              } else {
                _selected.remove(friend.id);
              }
            });
          },
          controlAffinity: ListTileControlAffinity.trailing,
          secondary: SodaAvatar(
            initial: friend.displayName.isEmpty
                ? friend.handle
                : friend.displayName,
            size: 32,
          ),
          title: Text(
            name,
            style: const TextStyle(fontWeight: FontWeight.w600),
          ),
          subtitle: friend.handle.isEmpty ? null : Text('@${friend.handle}'),
        );
      },
    );
  }
}

/// Creates a venue without leaving the check-in flow. The current fix, when
/// there is one, is attached so the new place can be found again.
class _CreateVenueSheet extends ConsumerStatefulWidget {
  const _CreateVenueSheet({this.initialName = '', this.lat, this.lng});

  final String initialName;
  final double? lat;
  final double? lng;

  @override
  ConsumerState<_CreateVenueSheet> createState() => _CreateVenueSheetState();
}

class _CreateVenueSheetState extends ConsumerState<_CreateVenueSheet> {
  final _formKey = GlobalKey<FormState>();
  late final _name = TextEditingController(text: widget.initialName);
  final _address = TextEditingController();
  final _city = TextEditingController();
  final _country = TextEditingController();
  bool _saving = false;
  String? _error;

  bool get _hasFix => widget.lat != null && widget.lng != null;

  @override
  void dispose() {
    _name.dispose();
    _address.dispose();
    _city.dispose();
    _country.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    if (_saving) return;
    if (!(_formKey.currentState?.validate() ?? false)) return;
    FocusScope.of(context).unfocus();
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final venue = await ref
          .read(apiProvider)
          .createVenue(
            name: _name.text.trim(),
            address: _address.text.trim(),
            city: _city.text.trim(),
            country: _country.text.trim(),
            lat: widget.lat,
            lng: widget.lng,
          );
      if (!mounted) return;
      Navigator.of(context).pop(venue);
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _saving = false;
        _error = ApiClient.describe(error).message;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        top: false,
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 16, 20, 24),
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 520),
              child: Form(
                key: _formKey,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Center(
                      child: Container(
                        width: 42,
                        height: 4,
                        decoration: BoxDecoration(
                          color: theme.dividerColor,
                          borderRadius: BorderRadius.circular(2),
                        ),
                      ),
                    ),
                    const SizedBox(height: 18),
                    Text(
                      'Create a venue',
                      style: theme.textTheme.titleLarge?.copyWith(
                        fontWeight: FontWeight.w800,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      _hasFix
                          ? 'It joins the shared venue list with your current location.'
                          : 'It joins the shared venue list. Add a name and the place you know.',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                    const SizedBox(height: 16),
                    TextFormField(
                      key: const Key('venue-create-name'),
                      controller: _name,
                      textCapitalization: TextCapitalization.words,
                      decoration: const InputDecoration(
                        labelText: 'Name',
                        hintText: 'Corner Shop',
                      ),
                      validator: (value) {
                        if ((value ?? '').trim().isEmpty) {
                          return 'Add a name for the venue.';
                        }
                        return null;
                      },
                    ),
                    const SizedBox(height: 12),
                    TextFormField(
                      key: const Key('venue-create-address'),
                      controller: _address,
                      textCapitalization: TextCapitalization.words,
                      decoration: const InputDecoration(
                        labelText: 'Address',
                        hintText: '12 High Street',
                      ),
                    ),
                    const SizedBox(height: 12),
                    Row(
                      children: [
                        Expanded(
                          child: TextFormField(
                            key: const Key('venue-create-city'),
                            controller: _city,
                            textCapitalization: TextCapitalization.words,
                            decoration: const InputDecoration(
                              labelText: 'City',
                              hintText: 'Leeds',
                            ),
                          ),
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: TextFormField(
                            key: const Key('venue-create-country'),
                            controller: _country,
                            textCapitalization: TextCapitalization.words,
                            decoration: const InputDecoration(
                              labelText: 'Country',
                              hintText: 'United Kingdom',
                            ),
                          ),
                        ),
                      ],
                    ),
                    if (_error != null) ...[
                      const SizedBox(height: 12),
                      Container(
                        padding: const EdgeInsets.all(12),
                        decoration: BoxDecoration(
                          color: theme.colorScheme.error.withValues(
                            alpha: 0.08,
                          ),
                          borderRadius: BorderRadius.circular(12),
                        ),
                        child: Text(
                          _error!,
                          style: theme.textTheme.bodySmall?.copyWith(
                            color: theme.colorScheme.error,
                          ),
                        ),
                      ),
                    ],
                    const SizedBox(height: 18),
                    FilledButton(
                      key: const Key('venue-create-submit'),
                      onPressed: _saving ? null : _save,
                      child: Text(_saving ? 'Creating…' : 'Create venue'),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
