package xyz.vandijke.sodapop.cast

import android.content.Context
import android.os.Handler
import android.os.Looper
import androidx.mediarouter.media.MediaRouteSelector
import androidx.mediarouter.media.MediaRouter
import com.google.android.gms.cast.CastMediaControlIntent
import com.google.android.gms.cast.MediaInfo
import com.google.android.gms.cast.MediaLoadRequestData
import com.google.android.gms.cast.MediaMetadata
import com.google.android.gms.cast.MediaStatus
import com.google.android.gms.cast.framework.CastContext
import com.google.android.gms.cast.framework.CastSession
import com.google.android.gms.cast.framework.SessionManagerListener
import com.google.android.gms.cast.framework.media.RemoteMediaClient
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailability
import io.flutter.plugin.common.BinaryMessenger
import io.flutter.plugin.common.EventChannel
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel

/**
 * Thin platform bridge over the Cast SDK: discovery/connection through the
 * caller-owned device sheet, plus loading media on the Default Media Receiver.
 * All state is pushed as maps on one event channel:
 *   {type: "devices", devices: [{id, name, description}]}
 *   {type: "state", status: idle|connecting|connected|failed, deviceName, error}
 *   {type: "mediaStatus", playerState, isPlaying, isBuffering, title}
 *   {type: "error", message}
 */
class CastBridge private constructor(
    private val context: Context,
    messenger: BinaryMessenger,
) : MethodChannel.MethodCallHandler, EventChannel.StreamHandler {
    private val methodChannel = MethodChannel(messenger, "${context.packageName}.cast")
    private val eventChannel = EventChannel(messenger, "${context.packageName}.cast/events")
    private val mainHandler = Handler(Looper.getMainLooper())

    private var eventSink: EventChannel.EventSink? = null
    private var lastDevices: List<Map<String, Any?>> = emptyList()
    private var lastState: Map<String, Any?> = stateEvent("idle", "", null)
    private var lastMediaStatus: Map<String, Any?>? = null

    private var castContext: CastContext? = null
    private var listenerRegistered = false
    private var mediaClient: RemoteMediaClient? = null
    private var mediaCallback: RemoteMediaClient.Callback? = null

    private var router: MediaRouter? = null
    private var selector: MediaRouteSelector? = null
    private var activeRouterCallback: MediaRouter.Callback? = null
    private var routesById: Map<String, MediaRouter.RouteInfo> = emptyMap()

    private val sessionListener = object : SessionManagerListener<CastSession> {
        override fun onSessionStarting(session: CastSession) {
            emit(stateEvent("connecting", deviceName(session), null))
        }

        override fun onSessionStarted(session: CastSession, sessionId: String) {
            attachMedia(session)
            emit(stateEvent("connected", deviceName(session), null))
        }

        override fun onSessionStartFailed(session: CastSession, exception: Int) {
            detachMedia()
            emit(stateEvent("failed", deviceName(session), "Could not connect to the Cast device"))
        }

        override fun onSessionEnding(session: CastSession) {
            emit(stateEvent("connecting", deviceName(session), null))
        }

        override fun onSessionEnded(session: CastSession, exception: Int) {
            detachMedia()
            emit(stateEvent("idle", "", null))
        }

        override fun onSessionResuming(session: CastSession, sessionId: String) {
            emit(stateEvent("connecting", deviceName(session), null))
        }

        override fun onSessionResumed(session: CastSession, wasSuspended: Boolean) {
            attachMedia(session)
            emit(stateEvent("connected", deviceName(session), null))
        }

        override fun onSessionResumeFailed(session: CastSession, exception: Int) {
            detachMedia()
            emit(stateEvent("failed", deviceName(session), "Could not resume the Cast session"))
        }

        override fun onSessionSuspended(session: CastSession, reason: Int) {
            detachMedia()
            emit(stateEvent("failed", deviceName(session), "Cast session was interrupted"))
        }
    }

    private val discoveryCallback = object : MediaRouter.Callback() {
        override fun onRouteAdded(router: MediaRouter, route: MediaRouter.RouteInfo) {
            publishDevices()
        }

        override fun onRouteRemoved(router: MediaRouter, route: MediaRouter.RouteInfo) {
            publishDevices()
        }

        override fun onRouteChanged(router: MediaRouter, route: MediaRouter.RouteInfo) {
            publishDevices()
        }

        override fun onRouteSelected(
            router: MediaRouter,
            route: MediaRouter.RouteInfo,
            reason: Int,
        ) {
            publishDevices()
        }

        override fun onRouteUnselected(
            router: MediaRouter,
            route: MediaRouter.RouteInfo,
            reason: Int,
        ) {
            publishDevices()
        }
    }

    init {
        methodChannel.setMethodCallHandler(this)
        eventChannel.setStreamHandler(this)
    }

    companion object {
        @Volatile
        private var instance: CastBridge? = null

        fun attach(context: Context, messenger: BinaryMessenger) {
            val appContext = context.applicationContext
            if (instance == null) {
                instance = CastBridge(appContext, messenger)
            }
        }
    }

    private fun playServicesAvailable(): Boolean {
        return try {
            GoogleApiAvailability.getInstance()
                .isGooglePlayServicesAvailable(context) == ConnectionResult.SUCCESS
        } catch (_: Throwable) {
            false
        }
    }

    private fun ensureCastContext(): Boolean {
        if (castContext != null) return true
        if (!playServicesAvailable()) return false
        val ctx = CastContext.getSharedInstance(context)
        castContext = ctx
        if (!listenerRegistered) {
            ctx.sessionManager.addSessionManagerListener(sessionListener, CastSession::class.java)
            listenerRegistered = true
        }
        return true
    }

    private fun currentSession(): CastSession? =
        castContext?.sessionManager?.currentCastSession

    private fun deviceName(session: CastSession?): String {
        val device = session?.castDevice ?: return ""
        return device.friendlyName?.takeIf { it.isNotBlank() } ?: ""
    }

    private fun attachMedia(session: CastSession) {
        detachMedia()
        val client = session.remoteMediaClient ?: return
        val callback = object : RemoteMediaClient.Callback() {
            override fun onStatusUpdated() {
                publishMediaStatus(client)
            }
            override fun onQueueStatusUpdated() = publishMediaStatus(client)
            override fun onMetadataUpdated() = publishMediaStatus(client)
        }
        client.registerCallback(callback)
        mediaClient = client
        mediaCallback = callback
        publishMediaStatus(client)
    }

    private fun detachMedia() {
        val client = mediaClient
        val callback = mediaCallback
        if (client != null && callback != null) {
            try {
                client.unregisterCallback(callback)
            } catch (_: Throwable) {
            }
        }
        mediaClient = null
        mediaCallback = null
        lastMediaStatus = null
    }

    private fun publishMediaStatus(client: RemoteMediaClient) {
        val status = client.mediaStatus ?: return
        val playerState = when (status.playerState) {
            MediaStatus.PLAYER_STATE_PLAYING -> "playing"
            MediaStatus.PLAYER_STATE_PAUSED -> "paused"
            MediaStatus.PLAYER_STATE_BUFFERING -> "buffering"
            MediaStatus.PLAYER_STATE_IDLE -> "idle"
            else -> "unknown"
        }
        val title = status.mediaInfo?.metadata?.getString(MediaMetadata.KEY_TITLE) ?: ""
        emit(
            mapOf(
                "type" to "mediaStatus",
                "playerState" to playerState,
                "isPlaying" to (playerState == "playing"),
                "isBuffering" to (playerState == "buffering"),
                "title" to title,
            ),
        )
    }

    private fun emitState(status: String, deviceName: String, error: String?) {
        emit(stateEvent(status, deviceName, error))
    }

    private fun stateEvent(status: String, deviceName: String, error: String?): Map<String, Any?> =
        mapOf(
            "type" to "state",
            "status" to status,
            "deviceName" to deviceName,
            "error" to error,
        )

    private fun emit(event: Map<String, Any?>) {
        if (Looper.myLooper() != Looper.getMainLooper()) {
            mainHandler.post { emit(event) }
            return
        }
        when (event["type"]) {
            "devices" -> lastDevices = (event["devices"] as? List<*>)?.filterIsInstance<Map<String, Any?>>() ?: emptyList()
            "state" -> lastState = event
            "mediaStatus" -> lastMediaStatus = event
        }
        eventSink?.success(event)
    }

    private fun startDiscovery() {
        if (!ensureCastContext()) return
        if (activeRouterCallback != null) return
        val receiverId = castContext?.castOptions?.receiverApplicationId ?: "CC1AD845"
        val routeSelector = MediaRouteSelector.Builder()
            .addControlCategory(CastMediaControlIntent.categoryForCast(receiverId))
            .build()
        val mediaRouter = MediaRouter.getInstance(context)
        val callback = discoveryCallback
        mediaRouter.addCallback(
            routeSelector,
            callback,
            MediaRouter.CALLBACK_FLAG_REQUEST_DISCOVERY,
        )
        router = mediaRouter
        selector = routeSelector
        activeRouterCallback = callback
        publishDevices()
    }

    private fun stopDiscovery() {
        val mediaRouter = router
        if (mediaRouter != null) {
            try {
                mediaRouter.removeCallback(discoveryCallback)
            } catch (_: Throwable) {
            }
        }
        router = null
        selector = null
        activeRouterCallback = null
        routesById = emptyMap()
    }

    private fun publishDevices() {
        val mediaRouter = router ?: return
        val routeSelector = selector ?: return
        val routes = mediaRouter.routes
            .filter { route ->
                route.matchesSelector(routeSelector) &&
                    route.isEnabled &&
                    !route.isDefault
            }
            .map { route -> route to mapOf<String, Any?>(
                "id" to route.id,
                "name" to (route.name?.takeIf { it.isNotBlank() } ?: "Cast device"),
                "description" to (route.description ?: ""),
            ) }
        routesById = routes.associate { it.first.id to it.first }
        emit(mapOf("type" to "devices", "devices" to routes.map { it.second }))
    }

    override fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "isAvailable" -> {
                result.success(playServicesAvailable())
            }
            "startDiscovery" -> {
                try {
                    if (!ensureCastContext()) {
                        result.success(false)
                        return
                    }
                    startDiscovery()
                    result.success(true)
                } catch (error: Throwable) {
                    result.error("cast_unavailable", error.message, null)
                }
            }
            "stopDiscovery" -> {
                try {
                    stopDiscovery()
                    result.success(null)
                } catch (error: Throwable) {
                    result.error("cast_error", error.message, null)
                }
            }
            "selectDevice" -> {
                val id = call.argument<String>("id") ?: ""
                val route = routesById[id]
                val mediaRouter = router
                if (route == null || mediaRouter == null) {
                    result.error("device_not_found", "That Cast device is no longer available", null)
                    return
                }
                try {
                    emit(stateEvent("connecting", route.name ?: "", null))
                    mediaRouter.selectRoute(route)
                    result.success(null)
                } catch (error: Throwable) {
                    result.error("select_failed", error.message, null)
                }
            }
            "disconnect" -> {
                try {
                    val manager = castContext?.sessionManager
                    val session = manager?.currentCastSession
                    if (session != null) {
                        manager.endCurrentSession(true)
                    } else {
                        emit(stateEvent("idle", "", null))
                    }
                    result.success(null)
                } catch (error: Throwable) {
                    result.error("disconnect_failed", error.message, null)
                }
            }
            "loadMedia" -> {
                val url = call.argument<String>("url") ?: ""
                val contentType = call.argument<String>("contentType") ?: ""
                val title = call.argument<String>("title") ?: ""
                val subtitle = call.argument<String>("subtitle") ?: ""
                val isVideo = call.argument<Boolean>("isVideo") ?: false
                if (url.isBlank() || contentType.isBlank()) {
                    result.error("invalid_media", "url and contentType are required", null)
                    return
                }
                val client = currentSession()?.remoteMediaClient
                if (client == null) {
                    result.error("not_connected", "No Cast session is connected", null)
                    return
                }
                try {
                    val metadata = MediaMetadata(
                        if (isVideo) MediaMetadata.MEDIA_TYPE_MOVIE else MediaMetadata.MEDIA_TYPE_PHOTO,
                    )
                    metadata.putString(MediaMetadata.KEY_TITLE, title)
                    if (subtitle.isNotBlank()) {
                        metadata.putString(MediaMetadata.KEY_SUBTITLE, subtitle)
                    }
                    val info = MediaInfo.Builder(url)
                        .setStreamType(MediaInfo.STREAM_TYPE_BUFFERED)
                        .setContentType(contentType)
                        .setMetadata(metadata)
                        .build()
                    val request = MediaLoadRequestData.Builder()
                        .setMediaInfo(info)
                        .setAutoplay(true)
                        .build()
                    client.load(request).setResultCallback { mediaChannelResult ->
                        if (!mediaChannelResult.status.isSuccess) {
                            val message = mediaChannelResult.status.statusMessage
                                ?: "The Cast device could not load this media"
                            emit(mapOf("type" to "error", "message" to message))
                        }
                    }
                    result.success(null)
                } catch (error: Throwable) {
                    result.error("load_failed", error.message, null)
                }
            }
            else -> result.notImplemented()
        }
    }

    override fun onListen(arguments: Any?, events: EventChannel.EventSink?) {
        eventSink = events
        events?.success(mapOf("type" to "state", "status" to lastState["status"], "deviceName" to lastState["deviceName"], "error" to lastState["error"]))
        events?.success(mapOf("type" to "devices", "devices" to lastDevices))
        lastMediaStatus?.let { events?.success(it) }
    }

    override fun onCancel(arguments: Any?) {
        eventSink = null
    }
}
