import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'cast_models.dart';
import 'cast_service.dart';

/// App-level Cast control. On an unavailable device (or without Play services)
/// it renders nothing. Otherwise it opens the device sheet: discovered devices
/// while disconnected, or the active session with Stop casting when connected.
class CastButton extends ConsumerStatefulWidget {
  const CastButton({
    super.key,
    this.resolveMedia,
    this.icon = Icons.cast_rounded,
    this.connectedIcon = Icons.cast_connected_rounded,
    this.tooltip = 'Cast',
  });

  /// Optional hook called on an explicit tap before the sheet opens. It returns
  /// the item to cast (for example a freshly issued check-in cast link). The
  /// check-in screen uses this so media is only reloaded on explicit selection.
  final Future<CastMediaRequest?> Function(BuildContext context)? resolveMedia;

  final IconData icon;
  final IconData connectedIcon;
  final String tooltip;

  @override
  ConsumerState<CastButton> createState() => _CastButtonState();
}

class _CastButtonState extends ConsumerState<CastButton> {
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      unawaited(ref.read(castControllerProvider.notifier).init());
    });
  }

  Future<void> _openSheet() async {
    if (_busy) return;
    final controller = ref.read(castControllerProvider.notifier);
    if (widget.resolveMedia != null) {
      setState(() => _busy = true);
      try {
        final request = await widget.resolveMedia!(context);
        if (request == null) return;
        await controller.setMedia(request);
      } catch (error) {
        if (mounted) {
          ScaffoldMessenger.maybeOf(
            context,
          )?.showSnackBar(SnackBar(content: Text('$error')));
        }
        return;
      } finally {
        if (mounted) setState(() => _busy = false);
      }
    }
    if (!mounted) return;
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (_) => const CastDeviceSheet(),
    );
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<CastState>(castControllerProvider, (previous, next) {
      if (previous?.errorSeq == next.errorSeq || next.error == null) return;
      if (!mounted) return;
      ScaffoldMessenger.maybeOf(
        context,
      )?.showSnackBar(SnackBar(content: Text(next.error!)));
    });
    final state = ref.watch(castControllerProvider);
    if (!state.available) return const SizedBox.shrink();
    final connected = state.session.isConnected;
    return IconButton(
      tooltip: widget.tooltip,
      onPressed: _busy ? null : _openSheet,
      icon: Icon(connected ? widget.connectedIcon : widget.icon),
    );
  }
}

/// Bottom sheet listing discovered Cast devices, or the active session once
/// connected with a Stop casting action.
class CastDeviceSheet extends ConsumerStatefulWidget {
  const CastDeviceSheet({super.key});

  @override
  ConsumerState<CastDeviceSheet> createState() => _CastDeviceSheetState();
}

class _CastDeviceSheetState extends ConsumerState<CastDeviceSheet> {
  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      final state = ref.read(castControllerProvider);
      if (!state.session.isConnected) {
        unawaited(ref.read(castControllerProvider.notifier).startDiscovery());
      }
    });
  }

  @override
  void dispose() {
    try {
      unawaited(ref.read(castControllerProvider.notifier).stopDiscovery());
    } catch (_) {
      // Ignore teardown after the provider container is gone.
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final state = ref.watch(castControllerProvider);
    final session = state.session;
    final devices = state.devices;

    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.6,
        ),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 20),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text(
                session.isConnected ? 'Casting' : 'Cast to a device',
                style: theme.textTheme.titleMedium?.copyWith(
                  fontWeight: FontWeight.w700,
                ),
              ),
              const SizedBox(height: 12),
              if (session.isConnected)
                _connected(theme, state)
              else if (session.isConnecting)
                _connecting(theme, session)
              else
                _discovery(theme, state, devices),
            ],
          ),
        ),
      ),
    );
  }

  Widget _connected(ThemeData theme, CastState state) {
    final device = state.session.deviceName.isEmpty
        ? 'Cast device'
        : state.session.deviceName;
    final title = state.mediaStatus?.title.isNotEmpty == true
        ? state.mediaStatus!.title
        : (state.media?.title ?? '');
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        ListTile(
          contentPadding: EdgeInsets.zero,
          leading: const Icon(Icons.cast_connected_rounded),
          title: Text(device),
          subtitle: title.isEmpty
              ? const Text('Connected', key: Key('cast-connected-status'))
              : Text(title, key: const Key('cast-connected-status')),
        ),
        const SizedBox(height: 8),
        FilledButton.icon(
          key: const Key('cast-stop-button'),
          onPressed: () async {
            await ref.read(castControllerProvider.notifier).disconnect();
            if (mounted) Navigator.of(context).pop();
          },
          icon: const Icon(Icons.stop_circle_outlined),
          label: const Text('Stop casting'),
        ),
      ],
    );
  }

  Widget _connecting(ThemeData theme, CastSessionState session) {
    final name = session.deviceName.isEmpty
        ? 'the Cast device'
        : session.deviceName;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 12),
      child: Row(
        children: [
          const SizedBox(
            width: 20,
            height: 20,
            child: CircularProgressIndicator(strokeWidth: 2),
          ),
          const SizedBox(width: 12),
          Expanded(child: Text('Connecting to $name…')),
        ],
      ),
    );
  }

  Widget _discovery(
    ThemeData theme,
    CastState state,
    List<CastDevice> devices,
  ) {
    if (devices.isEmpty) {
      return Padding(
        padding: const EdgeInsets.symmetric(vertical: 18),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const SizedBox(
              width: 22,
              height: 22,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
            const SizedBox(height: 12),
            Text(
              'Looking for Cast devices…',
              style: theme.textTheme.bodyMedium,
            ),
            if (state.session.status == CastSessionStatus.failed &&
                state.session.error != null) ...[
              const SizedBox(height: 8),
              Text(
                state.session.error!,
                textAlign: TextAlign.center,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.error,
                ),
              ),
            ],
          ],
        ),
      );
    }
    return Flexible(
      child: ListView(
        shrinkWrap: true,
        children: [
          if (state.session.status == CastSessionStatus.failed &&
              state.session.error != null)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Text(
                state.session.error!,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.error,
                ),
              ),
            ),
          for (final device in devices)
            ListTile(
              key: Key('cast-device-${device.id}'),
              contentPadding: EdgeInsets.zero,
              leading: const Icon(Icons.cast_rounded),
              title: Text(device.name.isEmpty ? 'Cast device' : device.name),
              subtitle: device.description.isEmpty
                  ? null
                  : Text(device.description),
              onTap: () {
                unawaited(
                  ref
                      .read(castControllerProvider.notifier)
                      .selectDevice(device),
                );
              },
            ),
        ],
      ),
    );
  }
}
