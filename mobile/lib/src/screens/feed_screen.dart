import 'dart:async';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../api/api_client.dart';
import '../api/notification_stream.dart';
import '../api/models.dart';
import '../auth/auth_controller.dart';
import '../media/image_saver.dart';
import '../offline/checkin_outbox.dart';
import '../offline/read_cache.dart';
import '../theme/soda_theme.dart';
import '../utils/url.dart';
import '../widgets/save_photo_button.dart';
import '../widgets/soda_format.dart';
import '../widgets/soda_ui.dart';
import 'checkin_detail_screen.dart';
import 'friends_screen.dart';
import 'notifications_screen.dart';
import 'user_profile_screen.dart';

class FeedScreen extends ConsumerStatefulWidget {
  const FeedScreen({super.key});

  @override
  ConsumerState<FeedScreen> createState() => _FeedScreenState();
}

class _FeedScreenState extends ConsumerState<FeedScreen> {
  /// Cache buckets for the two feed tabs. `friends` keeps its old key so
  /// existing offline snapshots keep working; `following` is stored beside it.
  static const _friendsScope = 'friends';
  static const _followingScope = 'following';

  String _tab = 'friends';
  List<FeedItem> _items = const [];
  bool _loading = true;
  bool _offline = false;
  String? _error;
  String? _notice;
  int _requestId = 0;

  String _scopeFor(String tab) =>
      tab == 'following' ? _followingScope : _friendsScope;

  /// Check-ins with a save request in flight, so one row cannot fire twice.
  final Set<String> _saving = <String>{};

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load({bool quiet = false}) async {
    final tab = _tab;
    final scope = _scopeFor(tab);
    final requestId = ++_requestId;
    if (!quiet) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    try {
      final api = ref.read(apiProvider);
      final sent = await CheckinOutbox().flush(api);
      final items = tab == 'following'
          ? await api.feedFollowing()
          : await api.feed();
      if (!mounted || requestId != _requestId) return;
      unawaited(ReadCache().saveFeed(scope, items));
      setState(() {
        _items = items;
        _loading = false;
        _error = null;
        _offline = false;
        if (sent > 0) {
          _notice = '$sent offline check-in${sent == 1 ? '' : 's'} uploaded';
        }
      });
    } catch (error) {
      if (!mounted || requestId != _requestId) return;
      final message = ApiClient.describe(error).message;
      if (isOfflineError(error)) {
        final cached = await ReadCache().loadFeed(scope);
        if (!mounted || requestId != _requestId) return;
        if (cached != null && cached.isNotEmpty) {
          setState(() {
            _items = cached;
            _loading = false;
            _error = null;
            _offline = true;
          });
          return;
        }
      }
      if (quiet && _items.isNotEmpty) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(message)));
        return;
      }
      setState(() {
        _loading = false;
        _error = message;
      });
    }
  }

  /// Switching tabs clears the rows first so the previous feed never flashes
  /// under the new label while its first page loads.
  Future<void> _selectTab(String tab) async {
    if (tab == _tab) return;
    setState(() {
      _tab = tab;
      _items = const [];
      _offline = false;
      _notice = null;
      _error = null;
    });
    await _load();
  }

  Future<void> _openDetail(FeedItem item) async {
    await CheckinDetailScreen.open(context, item.id);
    if (!mounted) return;
    await _load(quiet: true);
  }

  void _openAuthor(FeedItem item) {
    if (item.handle.isEmpty) return;
    UserProfileScreen.open(context, item.handle);
  }

  Future<void> _toast(FeedItem item) async {
    if (item.toasted) return;
    try {
      await ref.read(apiProvider).toast(item.id);
      if (!mounted) return;
      setState(() {
        _items = _items
            .map(
              (row) => row.id == item.id
                  ? row.copyWith(toasts: row.toasts + 1, toasted: true)
                  : row,
            )
            .toList();
      });
    } catch (error) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(ApiClient.describe(error).message)),
      );
    }
  }

  /// Flips the bookmark straight away, then reverts if the write fails.
  Future<void> _toggleSave(FeedItem item) async {
    if (_saving.contains(item.id)) return;
    final next = !item.saved;
    setState(() {
      _saving.add(item.id);
      _applySaved(item.id, next);
    });
    try {
      final api = ref.read(apiProvider);
      if (next) {
        await api.saveCheckin(item.id);
      } else {
        await api.unsaveCheckin(item.id);
      }
      if (!mounted) return;
      setState(() => _saving.remove(item.id));
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _saving.remove(item.id);
        _applySaved(item.id, !next);
      });
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(ApiClient.describe(error).message)),
      );
    }
  }

  /// Replaces one row in place so the list keeps its order.
  void _applySaved(String id, bool saved) {
    _items = _items
        .map((row) => row.id == id ? row.copyWith(saved: saved) : row)
        .toList();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Sodapop'),
        actions: [
          IconButton(
            onPressed: () => FriendsScreen.open(context, startOnAdd: true),
            tooltip: 'Add friend',
            icon: const Icon(Icons.person_add_alt_1_rounded),
          ),
          ListenableBuilder(
            listenable: NotificationCenter.instance,
            builder: (context, _) {
              final unread = NotificationCenter.instance.unread;
              return IconButton(
                onPressed: () => NotificationsScreen.open(context),
                tooltip: unread > 0
                    ? 'Notifications, $unread unread'
                    : 'Notifications',
                icon: Badge.count(
                  count: unread,
                  isLabelVisible: unread > 0,
                  backgroundColor: Theme.of(context).colorScheme.inverseSurface,
                  textColor: Theme.of(context).colorScheme.onInverseSurface,
                  child: const Icon(Icons.notifications_none_rounded),
                ),
              );
            },
          ),
          IconButton(
            onPressed: _load,
            tooltip: 'Refresh',
            icon: const Icon(Icons.refresh_rounded),
          ),
        ],
      ),
      body: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
            child: SodaSegmented<String>(
              key: const Key('feed-tabs'),
              options: const [
                ('friends', 'Friends'),
                ('following', 'Following'),
              ],
              selected: _tab,
              onChanged: _selectTab,
            ),
          ),
          Expanded(
            child: RefreshIndicator(
              color: Soda.lime,
              onRefresh: _load,
              child: _body(context),
            ),
          ),
        ],
      ),
    );
  }

  Widget _body(BuildContext context) {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(color: Soda.lime));
    }
    if (_error != null) {
      return ListView(
        children: [
          const SizedBox(height: 80),
          Center(child: Text(_error!, textAlign: TextAlign.center)),
          Center(
            child: TextButton(onPressed: _load, child: const Text('Try again')),
          ),
        ],
      );
    }
    if (_items.isEmpty) {
      // The feed is your check-ins plus the people you follow, so an empty
      // list means nobody you know has poured yet — not that you have no
      // friends.
      return SodaStatusView(
        icon: Icons.dynamic_feed_outlined,
        title: 'Your feed is quiet.',
        message: 'Scan a can or add a friend to see pours here.',
        actionLabel: 'Find friends',
        onAction: () => FriendsScreen.open(context, startOnAdd: true),
      );
    }
    final notice = _notice;
    final headers = (_offline ? 1 : 0) + (notice == null ? 0 : 1);
    return ListView.separated(
      padding: const EdgeInsets.all(16),
      itemCount: _items.length + headers,
      separatorBuilder: (_, _) => const SizedBox(height: 12),
      itemBuilder: (context, index) {
        var offset = index;
        if (_offline && offset == 0) {
          return const _OfflineBanner(
            message: 'Showing saved feed. Pull to refresh when you are online.',
          );
        }
        if (_offline) offset -= 1;
        if (notice != null && offset == 0) {
          return Container(
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: Theme.of(
                context,
              ).colorScheme.primary.withValues(alpha: 0.2),
              borderRadius: BorderRadius.circular(12),
            ),
            child: Text(notice),
          );
        }
        if (notice != null) offset -= 1;
        final item = _items[offset];
        return _FeedCard(
          item: item,
          saving: _saving.contains(item.id),
          onSave: () => _toggleSave(item),
          onToast: () => _toast(item),
          onOpen: () => _openDetail(item),
          onOpenAuthor: () => _openAuthor(item),
        );
      },
    );
  }
}

/// Shared look for the "showing saved data" banner.
class _OfflineBanner extends StatelessWidget {
  const _OfflineBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: theme.colorScheme.primary.withValues(alpha: 0.18),
        borderRadius: BorderRadius.circular(12),
        border: Border.all(
          color: theme.colorScheme.primary.withValues(alpha: 0.45),
        ),
      ),
      child: Row(
        children: [
          Icon(
            Icons.cloud_off_rounded,
            size: 18,
            color: theme.colorScheme.onSurfaceVariant,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              message,
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurface,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _FeedCard extends ConsumerWidget {
  const _FeedCard({
    required this.item,
    required this.saving,
    required this.onSave,
    required this.onToast,
    required this.onOpen,
    required this.onOpenAuthor,
  });

  final FeedItem item;
  final bool saving;
  final VoidCallback onSave;
  final VoidCallback onToast;
  final VoidCallback onOpen;
  final VoidCallback onOpenAuthor;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final api = ref.watch(apiProvider);
    final tagged = item.taggedFriends
        .map((friend) => friend.name)
        .where((name) => name.isNotEmpty)
        .join(', ');
    return Card(
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onOpen,
        child: Padding(
          padding: const EdgeInsets.all(16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: InkWell(
                      onTap: onOpenAuthor,
                      borderRadius: BorderRadius.circular(10),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(vertical: 2),
                        child: Row(
                          children: [
                            SodaAvatar(
                              initial: item.displayName.isEmpty
                                  ? item.handle
                                  : item.displayName,
                              size: 36,
                            ),
                            const SizedBox(width: 10),
                            Expanded(
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Text(
                                    item.displayName,
                                    style: theme.textTheme.titleSmall?.copyWith(
                                      fontWeight: FontWeight.w700,
                                    ),
                                  ),
                                  Text(
                                    '@${item.handle}',
                                    style: theme.textTheme.bodySmall?.copyWith(
                                      color: theme.colorScheme.onSurfaceVariant,
                                    ),
                                  ),
                                ],
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  Semantics(
                    container: true,
                    toggled: item.saved,
                    child: IconButton(
                      onPressed: saving ? null : onSave,
                      tooltip: item.saved ? 'Saved' : 'Save',
                      visualDensity: VisualDensity.compact,
                      icon: Icon(
                        item.saved
                            ? Icons.bookmark_rounded
                            : Icons.bookmark_border_rounded,
                        size: 20,
                      ),
                    ),
                  ),
                  const SizedBox(width: 2),
                  Text(
                    ratingLabel((item.rating ?? 0).round()),
                    style: theme.textTheme.titleMedium?.copyWith(
                      color: Soda.tangerine,
                      fontWeight: FontWeight.w800,
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 14),
              Text(
                item.drinkName,
                style: theme.textTheme.titleLarge?.copyWith(
                  fontWeight: FontWeight.w700,
                ),
              ),
              if (item.brand.trim().isNotEmpty ||
                  item.createdAt.trim().isNotEmpty) ...[
                const SizedBox(height: 2),
                Text(
                  [
                    if (item.brand.trim().isNotEmpty) item.brand.trim(),
                    if (item.createdAt.trim().isNotEmpty)
                      sodaDate(item.createdAt),
                  ].join(' · '),
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.onSurfaceVariant,
                  ),
                ),
              ],
              if (item.venueName.isNotEmpty || item.atHome)
                Text(
                  sodaPlaceLabel(
                    atHome: item.atHome,
                    venueName: item.venueName,
                  ),
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.onSurfaceVariant,
                  ),
                ),
              if (tagged.isNotEmpty) ...[
                const SizedBox(height: 4),
                Row(
                  key: const Key('feed-tags'),
                  children: [
                    Icon(
                      Icons.group_outlined,
                      size: 15,
                      color: theme.colorScheme.onSurfaceVariant,
                    ),
                    const SizedBox(width: 5),
                    Expanded(
                      child: Text(
                        'with $tagged',
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: theme.colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ],
                ),
              ],
              if (item.note.isNotEmpty) ...[
                const SizedBox(height: 8),
                Text(item.note, style: theme.textTheme.bodyMedium),
              ],
              if (sodaPrepMethod(item.prepMethod).isNotEmpty) ...[
                const SizedBox(height: 6),
                Row(
                  children: [
                    Icon(
                      Icons.local_cafe_outlined,
                      size: 15,
                      color: theme.colorScheme.onSurfaceVariant,
                    ),
                    const SizedBox(width: 5),
                    Expanded(
                      child: Text(
                        item.prepNote.isEmpty
                            ? sodaPrepMethod(item.prepMethod)
                            : '${sodaPrepMethod(item.prepMethod)} · ${item.prepNote}',
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: theme.colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ],
                ),
              ],
              if (item.photoId.isNotEmpty) ...[
                const SizedBox(height: 12),
                _FeedPhoto(item: item, api: api),
              ],
              const SizedBox(height: 10),
              Wrap(
                alignment: WrapAlignment.end,
                spacing: 4,
                children: [
                  TextButton.icon(
                    key: Key('feed-comments-${item.id}'),
                    onPressed: onOpen,
                    icon: const Icon(Icons.mode_comment_outlined, size: 18),
                    label: Text(
                      item.comments == 0
                          ? 'Comment'
                          : '${item.comments} ${item.comments == 1 ? 'comment' : 'comments'}',
                    ),
                  ),
                  TextButton.icon(
                    onPressed: item.toasted ? null : onToast,
                    icon: Icon(
                      item.toasted
                          ? Icons.celebration
                          : Icons.celebration_outlined,
                      size: 18,
                    ),
                    label: Text(
                      '${item.toasts} toast${item.toasts == 1 ? '' : 's'}',
                    ),
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// The check-in photo, matching the rounded 4:3 frame used on the detail
/// screen. A video row shows a quiet placeholder instead of a broken image.
class _FeedPhoto extends StatelessWidget {
  const _FeedPhoto({required this.item, required this.api});

  final FeedItem item;
  final ApiClient api;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    if (!api.configured) return const SizedBox.shrink();

    if (item.photoMime.startsWith('video/')) {
      return Container(
        key: Key('feed-video-${item.id}'),
        height: 150,
        decoration: BoxDecoration(
          color: theme.colorScheme.primary.withValues(alpha: 0.16),
          borderRadius: BorderRadius.circular(12),
          border: Border.all(
            color: theme.colorScheme.onSurface.withValues(alpha: 0.1),
          ),
        ),
        alignment: Alignment.center,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              Icons.play_circle_outline_rounded,
              size: 34,
              color: theme.colorScheme.onSurface,
            ),
            const SizedBox(height: 6),
            Text(
              'Video check-in',
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
          ],
        ),
      );
    }

    final placeholder = Container(
      color: theme.colorScheme.onSurface.withValues(alpha: 0.05),
      alignment: Alignment.center,
      child: Icon(
        Icons.image_not_supported_outlined,
        color: theme.colorScheme.onSurfaceVariant,
      ),
    );

    return Stack(
      children: [
        ClipRRect(
          borderRadius: BorderRadius.circular(12),
          child: AspectRatio(
            aspectRatio: 4 / 3,
            child: Image.network(
              api.mediaUrl(item.photoId),
              key: Key('feed-photo-${item.id}'),
              headers: api.imageHeaders,
              fit: BoxFit.cover,
              semanticLabel: 'Photo of ${item.drinkName}',
              errorBuilder: (_, _, _) => placeholder,
            ),
          ),
        ),
        Positioned(
          top: 8,
          right: 8,
          child: SavePhotoButton(
            key: Key('feed-save-photo-${item.id}'),
            url: api.mediaUrl(item.photoId),
            headers: api.imageHeaders,
            name: photoSaveName(item.photoId),
          ),
        ),
      ],
    );
  }
}
