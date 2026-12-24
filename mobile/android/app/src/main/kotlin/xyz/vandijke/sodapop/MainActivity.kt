package xyz.vandijke.sodapop

import android.app.NotificationChannel
import android.app.NotificationManager
import android.os.Build
import android.os.Bundle
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import xyz.vandijke.sodapop.cast.CastBridge

class MainActivity : FlutterActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        createNotificationChannel()
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        CastBridge.attach(this, flutterEngine.dartExecutor.binaryMessenger)
    }

    // FCM payloads target this channel by id. Creating it up front keeps the
    // look stable instead of letting Android fall back to "Miscellaneous".
    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val channel = NotificationChannel(
            "sodapop_default",
            "Activity",
            NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
            description = "Toasts, comments, friend requests and new check-ins"
        }
        getSystemService(NotificationManager::class.java)
            .createNotificationChannel(channel)
    }
}
