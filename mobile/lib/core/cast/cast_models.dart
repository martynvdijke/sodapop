/// Status of the Chromecast session owned by the app-level cast service.
enum CastSessionStatus { idle, connecting, connected, failed }

extension CastSessionStatusName on CastSessionStatus {
  String get wireName => name;

  static CastSessionStatus parse(String? value) {
    switch (value) {
      case 'connecting':
        return CastSessionStatus.connecting;
      case 'connected':
        return CastSessionStatus.connected;
      case 'failed':
        return CastSessionStatus.failed;
      default:
        return CastSessionStatus.idle;
    }
  }
}

/// One device offered by Cast discovery.
class CastDevice {
  const CastDevice({required this.id, this.name = '', this.description = ''});

  final String id;
  final String name;
  final String description;

  factory CastDevice.fromMap(Map<dynamic, dynamic> map) => CastDevice(
    id: '${map['id'] ?? ''}',
    name: '${map['name'] ?? ''}',
    description: '${map['description'] ?? ''}',
  );

  @override
  bool operator ==(Object other) =>
      other is CastDevice &&
      other.id == id &&
      other.name == name &&
      other.description == description;

  @override
  int get hashCode => Object.hash(id, name, description);
}

/// Current connection state pushed by the platform Cast session listener.
class CastSessionState {
  const CastSessionState({
    this.status = CastSessionStatus.idle,
    this.deviceName = '',
    this.error,
  });

  final CastSessionStatus status;
  final String deviceName;
  final String? error;

  bool get isConnected => status == CastSessionStatus.connected;
  bool get isConnecting => status == CastSessionStatus.connecting;

  factory CastSessionState.fromMap(Map<dynamic, dynamic> map) {
    final rawError = map['error'];
    return CastSessionState(
      status: CastSessionStatusName.parse('${map['status'] ?? ''}'),
      deviceName: '${map['deviceName'] ?? ''}',
      error: rawError is String && rawError.isNotEmpty ? rawError : null,
    );
  }

  @override
  bool operator ==(Object other) =>
      other is CastSessionState &&
      other.status == status &&
      other.deviceName == deviceName &&
      other.error == error;

  @override
  int get hashCode => Object.hash(status, deviceName, error);
}

/// Playback status reported by the receiver.
class CastMediaStatus {
  const CastMediaStatus({
    this.playerState = '',
    this.isPlaying = false,
    this.isBuffering = false,
    this.title = '',
  });

  final String playerState;
  final bool isPlaying;
  final bool isBuffering;
  final String title;

  factory CastMediaStatus.fromMap(Map<dynamic, dynamic> map) => CastMediaStatus(
    playerState: '${map['playerState'] ?? ''}',
    isPlaying: map['isPlaying'] == true,
    isBuffering: map['isBuffering'] == true,
    title: '${map['title'] ?? ''}',
  );
}

/// The media item the Cast session should be showing.
class CastMediaRequest {
  const CastMediaRequest({
    required this.url,
    required this.contentType,
    this.title = '',
    this.subtitle = '',
    this.isVideo = false,
  });

  final String url;
  final String contentType;
  final String title;
  final String subtitle;
  final bool isVideo;

  Map<String, Object?> toMap() => {
    'url': url,
    'contentType': contentType,
    'title': title,
    'subtitle': subtitle,
    'isVideo': isVideo,
  };

  @override
  bool operator ==(Object other) =>
      other is CastMediaRequest &&
      other.url == url &&
      other.contentType == contentType &&
      other.title == title &&
      other.subtitle == subtitle &&
      other.isVideo == isVideo;

  @override
  int get hashCode => Object.hash(url, contentType, title, subtitle, isVideo);
}

/// App-level state shared by every Cast control.
class CastState {
  const CastState({
    this.available = false,
    this.initialized = false,
    this.devices = const [],
    this.session = const CastSessionState(),
    this.mediaStatus,
    this.media,
    this.error,
    this.errorSeq = 0,
  });

  final bool available;
  final bool initialized;
  final List<CastDevice> devices;
  final CastSessionState session;
  final CastMediaStatus? mediaStatus;

  /// The item most recently selected for casting, kept so a later connection
  /// can load it once the session is established.
  final CastMediaRequest? media;
  final String? error;

  /// Bumped whenever a new error is surfaced, so the UI can show each failure
  /// once even if the message text repeats.
  final int errorSeq;

  CastState copyWith({
    bool? available,
    bool? initialized,
    List<CastDevice>? devices,
    CastSessionState? session,
    CastMediaStatus? mediaStatus,
    CastMediaRequest? media,
    bool clearMedia = false,
    String? error,
    int? errorSeq,
  }) => CastState(
    available: available ?? this.available,
    initialized: initialized ?? this.initialized,
    devices: devices ?? this.devices,
    session: session ?? this.session,
    mediaStatus: mediaStatus ?? this.mediaStatus,
    media: clearMedia ? null : (media ?? this.media),
    error: error ?? this.error,
    errorSeq: errorSeq ?? this.errorSeq,
  );
}
