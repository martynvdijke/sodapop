package xyz.vandijke.sodapop.cast

import android.content.Context
import com.google.android.gms.cast.framework.CastOptions
import com.google.android.gms.cast.framework.OptionsProvider
import com.google.android.gms.cast.framework.SessionProvider

/**
 * Default Media Receiver configuration. The receiver application id comes from
 * the generated `cast_receiver_app_id` string resource, so it can be overridden
 * at build time with CAST_RECEIVER_APP_ID without touching Dart code.
 */
class CastOptionsProvider : OptionsProvider {
    override fun getCastOptions(context: Context): CastOptions {
        val id = context.resources.getIdentifier(
            "cast_receiver_app_id",
            "string",
            context.packageName,
        )
        val receiverId = if (id != 0) {
            context.getString(id).trim()
        } else {
            ""
        }.ifEmpty { DEFAULT_RECEIVER_APP_ID }
        return CastOptions.Builder()
            .setReceiverApplicationId(receiverId)
            .setStopReceiverApplicationWhenEndingSession(true)
            .build()
    }

    override fun getAdditionalSessionProviders(context: Context): List<SessionProvider>? = null

    private companion object {
        const val DEFAULT_RECEIVER_APP_ID = "CC1AD845"
    }
}
