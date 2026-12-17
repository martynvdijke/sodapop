package xyz.vandijke.sodapop

import android.app.NotificationChannel
import android.app.NotificationManager
import android.os.Build
import android.os.Bundle
import io.flutter.embedding.android.FlutterActivity

class MainActivity : FlutterActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        createNotificationChannel()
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
