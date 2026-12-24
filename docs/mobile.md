# Sodapop — Flutter Android App (`mobile/`)

The `mobile/` directory contains the native Flutter Android companion app for Sodapop. It talks exclusively to a self-hosted Sodapop server over `/api/v1` and `/auth/oidc/*`, and covers the same member surface as the web app apart from admin moderation. It also ships a read-only public preview for signed-out users. Native push is not in the app. A read-only admin overview is available too: admins and moderators reach it from Settings, while moderation actions stay web-only.

## 1. Architecture & Stack

- **SDK:** Dart `^3.9.0`, Flutter Material 3
- **State management:** `flutter_riverpod: ^3.4.3` for the API client, auth state, and theme mode; screens keep local state.
- **Routing:** imperative `Navigator` pushes with a static `open(...)` helper per screen. There is no router package.
- **HTTP:** `dio: ^5.11.1` with Bearer token, idempotency key injection, and W3C `traceparent` propagation.
- **Storage:** `flutter_secure_storage: ^11.2.0` (server URL + `sd_` Bearer token) and `shared_preferences: ^2.5.4` (offline check-in queue and offline read cache).
- **Media:** `image_picker: ^1.2.4` for camera/gallery photos and short videos; `video_player: ^2.14.1` for native playback of check-in clips. The scanner tab is built lazily, so the camera permission prompt only appears when someone opens Scan rather than at launch.
- **Location:** `geolocator` for a one-shot Nearby query using coarse or fine permission only. There is no background location and no stored position.
- **Connectivity:** `connectivity_plus: ^7.3.2` triggers offline outbox flush and app-resume refresh.
- **Push (optional):** `firebase_core` + `firebase_messaging`, initialised from `--dart-define` values with no `google-services.json`; omitted defines leave push disabled.
- **OIDC Custom Tab:** `flutter_web_auth_2: ^6.0.0` opens the system browser at `{serverUrl}/auth/oidc/login?mobile=1` and returns to `sodapop://auth` via `com.linusu.flutter_web_auth_2.CallbackActivity`. `webview_flutter: ^4.14.1` remains only for the server's legal pages.
- **Barcode scanner:** `mobile_scanner: ^7.0.0` (Android CameraX + Google ML Kit with torch and zoom).
- **Typography & Theme:** Material 3 type scale with Sodapop's fresh lime palette (`#B4E32C` primary fill, `#16241A` forest ink, `#F2F4E6` light cream canvas, `#0C130E` dark canvas, `#E85D26` tangerine rating accent). The saved theme preference (`system`, `light`, `dark`) is applied app-wide.

## 2. Directory Layout

```
mobile/
├── pubspec.yaml
├── analysis_options.yaml
├── android/
│   └── app/src/main/
│       ├── AndroidManifest.xml          # INTERNET, CAMERA, POST_NOTIFICATIONS, sodapop://auth callback; label "Sodapop"
│       ├── kotlin/.../MainActivity.kt   # notification channel setup
│       └── res/                         # adaptive + monochrome launcher, splash
├── lib/
│   ├── main.dart
│   └── src/
│       ├── api/
│       │   ├── api_client.dart          # Dio client, base URL guard, Bearer + traceparent
│       │   └── models.dart              # drinks, check-ins, comments, lists, settings, passport
│       ├── auth/
│       │   ├── auth_controller.dart     # Riverpod state, OIDC status probe, logout
│       │   └── oidc_flow.dart           # Custom Tab launcher + sodapop://auth callback parsing
│       ├── offline/
│       │   ├── checkin_outbox.dart      # shared_preferences queue with idempotency keys
│       │   └── read_cache.dart          # last feed and last 30 viewed drinks
│       ├── push/
│       │   ├── firebase_push.dart       # FirebaseOptions from dart-defines, background handler
│       │   └── push_service.dart        # config check, token registration lifecycle
│       ├── screens/
│       │   ├── onboarding_screen.dart   # server URL → OIDC / password / token, register, reset
│       │   ├── register_screen.dart     # native registration + verification states
│       │   ├── password_reset_screen.dart
│       │   ├── feed_screen.dart         # Friends/Following tabs, toast, save, comments link
│       │   ├── scanner_screen.dart      # camera + manual GTIN, AI drafting for unknown codes
│       │   ├── checkin_sheet.dart       # rating, serving, venue, visibility, note, photo/video
│       │   ├── checkin_detail_screen.dart # photo/video, toast, save, paginated comments
│       │   ├── drink_detail_screen.dart # facts, flavours, gallery, compare, log
│       │   ├── compare_screen.dart      # 2–6 drinks side by side
│       │   ├── discover_screen.dart     # capped search, compare, AI draft, Nearby entry
│       │   ├── nearby_screen.dart       # one-shot location, radius chips, distance buckets
│       │   ├── ai_draft_screen.dart     # conversational/vision drink drafting
│       │   ├── friends_screen.dart      # friends, requests, send request
│       │   ├── user_profile_screen.dart # other-user profile, follow and block
│       │   ├── profile_screen.dart      # own stats, recent pours, activity grid, settings
│       │   ├── settings_screen.dart     # profile, appearance, notifications, privacy, security, data
│       │   ├── saved_posts_screen.dart  # bookmarked check-ins
│       │   ├── notifications_screen.dart
│       │   ├── insights_screen.dart     # 7/30/90-day sugar and caffeine totals
│       │   ├── taste_screen.dart        # taste twins and recommendations
│       │   ├── passport_screen.dart     # stamps: styles, venues, countries, recent pours
│       │   ├── badges_screen.dart
│       │   ├── lists_screen.dart        # list CRUD + wishlist
│       │   ├── list_detail_screen.dart  # add/remove sodas
│       │   ├── mix_screen.dart
│       │   ├── mix_create_screen.dart
│       │   ├── mix_detail_screen.dart
│       │   ├── venues_screen.dart
│       │   ├── venue_detail_screen.dart # venue, media upload, recent drinks
│       │   └── saved_venues_screen.dart
│       ├── theme/
│       │   ├── soda_theme.dart          # light/dark ColorScheme and type scale
│       │   └── theme_mode.dart          # saved theme preference provider
│       ├── utils/                       # URL validation, GTIN normalization
│       └── widgets/                     # list cards, formatting, shared states
└── test/                                # data-layer, screen, offline and cache tests
```

## 3. Onboarding & Authentication

1. **Default server:** the server URL defaults to `https://sodapop.vandijke.xyz` on a fresh install. A saved server always wins. Submission validates a non-empty `http://` or `https://` origin, strips trailing slashes, and blocks API calls while unconfigured.
2. **Public preview:** **Browse without signing in** opens a read-only Public/People shell backed by `/api/v1/public/*`. It lists only public pours from authors who opted into a public profile, and offers no toast, save, comment, or scan controls. **Sign in** returns to onboarding.
3. **OIDC discovery (`GET /api/v1/auth/config`):** once the origin is valid the app probes the endpoint. The same response reports whether the hosted demo account is available. When OIDC is enabled, **Sign in with Authelia** is the primary lime CTA. Tapping it opens `{serverUrl}/auth/oidc/login?mobile=1` in the system browser Custom Tab (`flutter_web_auth_2`, callback `sodapop://auth`), receives `?code=…` or `?error=…`, calls `POST /api/v1/auth/mobile/exchange` with the code, then uses the returned session cookie and CSRF token to call `POST /api/v1/auth/mobile-token` and stores the device-scoped `sd_` token in secure storage.
4. **Demo account:** when `demo.enabled` is true, **Try the demo account** signs in with the shared handle and password returned by the server (on the hosted instance, `demo` / `demo`). The credentials are public by design; posting with them is still a normal authenticated write.
5. **Password and token fallback:** when `password_fallback` is true, email/handle + password is available. A personal `sd_…` token from `/settings/tokens` can always be pasted and is verified with `GET /api/v1/me`.
6. **Sign in with code (device pairing):** **Sign in with code** on onboarding calls `POST /auth/device/start`, shows the 6-character code (alphabet excludes I, O, 0, 1), and exposes Open browser (`verification_uri_complete`), Copy code, and Cancel. A signed-in browser approves or denies it at `/auth/device` with the existing session and CSRF protection. The app polls `POST /auth/device/poll` every 2 seconds (slowing down when told), retries transient network errors with backoff, and on approval hands the returned `sd_` bearer token (read/write/feed scopes) to the existing `signInWithToken` path for storage and state refresh.
7. **Registration and reset:** **New here? Create an account** opens the native registration screen (`POST /api/v1/auth/register`). It supports display name, handle, email, and a 10+ character password, then shows either an inbox/verification state with a 60-second resend cooldown or a created state. **Forgot password?** requests a reset link with an enumeration-safe confirmation. Verification and reset links land on the server's web pages.
8. **Sign out and server switch:** clearing credentials deletes the token and prefills the saved server URL on onboarding.

## 4. Member surface

- **Feed and posts:** Friends / Following segmented tabs (the Following tab calls `GET /api/v1/feed?tab=following`), with toast/untoast, save/unsave, share, a comment shortcut, and brand plus readable-date metadata on each row. The notifications bell in the feed app bar shows the live unread count. Check-in detail plays photos and MP4/WebM/QuickTime clips natively with authenticated headers, toggles toasts and saves, and shows a paginated flat comment thread with oldest-first pages, "Show earlier comments", `@mention` links, and a Reply action that prefills the composer. Own comments can be deleted.
- **Check-ins:** quarter-star rating (0–20) with a Not rated option, serving (`can`, `bottle`, `glass`, `fountain`), optional venue search, visibility (`private`, `friends`, `public`, default private; accepted friends can read `private` and `friends` rows, everyone else sees `public`), a 1,000-character note, one photo from camera/gallery, or a short video from the camera. Video check-ins are online-only. Photos that fail on the network are queued offline with the same idempotency key.
- **Drink detail and catalog:** per-100 ml nutrition, sweetener/carbonation/acid, flavour intensity chips, aliases, lifecycle status, rater count with the three-rater threshold, a community gallery with attribution and moderator controls, compare, and log.
- **Nearby:** opened from Discover. The screen requests a one-shot coarse or fine location from a tap, offers 0.5, 1, 2, 5, 10 and 25 km radius chips, and lists visible pours nearest first with bucketed distance labels and "More nearby pours" pagination. Copy explains that the location is used for the search only; there is no background tracking. Empty, permission-denied and services-off states offer the relevant next step.
- **Compare:** pick 2–6 sodas from search and compare brand, style, container, volume, nutrition, descriptors, rating, and flavours side by side.
- **Friends and profiles:** friends directory with incoming/outgoing requests, accept/decline/cancel, and handle-based requests using neutral anti-enumeration copy. Other-user profiles show stats, badges, styles, and visible lists with follow/block. The own profile shows stats, recent check-ins, and a ten-item activity grid including Settings and Saved posts.
- **Lists, passport, badges, mixes:** create/edit/delete lists and add or remove sodas; the system Wishlist is read-only for its title. Passport shows style, venue-kind, and country stamps plus recent pours. Badges show earned and locked progress. Mix Lab creates 2–6 component recipes.
- **Venues:** capped search, detail with saved state, recent drinks, and photo/menu upload with optional labels and delete for the uploader or a moderator.
- **AI drafting:** start from notes or a scanned barcode, continue a multi-turn conversation, revise, and commit a provisional soda. A 503 renders a clear "not available on this server" state. Check-in notes can also be polished by AI.
- **Notifications:** friend requests, accepts, toasts, comments, mentions, badges, and system messages, with accept/decline and mark-all-read. When FCM defines are supplied, the device token is registered on sign-in and the list refreshes on foreground push; otherwise the app shows notifications when it loads rather than waking the device. The OS permission is requested only when the push switch in Settings is turned on, and a build without FCM defines labels the switch "not configured" instead of pretending it works.
- **Insights and taste:** 7/30/90-day sugar and caffeine totals, caffeine clearance, taste twins, and recommendations.
- **Discover:** capped search with one-tap starter suggestions (Cola, Ginger beer, Root beer, Lemonade), Compare, Nearby, Venues, AI drafting, and quick-save to a drop alert while typing.
- **You and Settings:** the You tab has a Settings shortcut in its app bar alongside the activity grid, and Settings covers profile and bio, theme (applied immediately and persisted), units, email and push preferences, public profile, analytics opt-out, caffeine bedtime, password change, session list/revoke/sign out other sessions, blocked people with unblock, and account counts. Admins and moderators also get a read-only activity overview of check-ins, sodas and reports as they happen; moderation actions stay web-only. An About section links the server's `/privacy` and `/terms` in a WebView, since a store listing alone is not a privacy policy a signed-in user can read. The Data section exports the account as JSON and deletes it after an exact-handle confirmation, listing what is erased (email, handle, name, bio, avatar, password) and that posted check-ins stay as a deleted user; the last-admin refusal is shown as a message. Notification preferences are editable, and native Android push registers automatically when the server build supplies FCM defines.

## 5. Offline behaviour

- **Check-in outbox:** network failures store the check-in in `shared_preferences` with an idempotency key. The queue supports drink, rating, note, venue, serving, visibility, and a photo up to 2 MiB. Replay happens on feed load, when connectivity returns, and when the app resumes. A photo over the limit is dropped with a message while the check-in still queues.
- **Read cache:** the last successful friends feed and following feed (separately, up to 40 rows each) and the last 30 viewed drinks with galleries are stored locally. When a request fails with a likely network error, the screen shows the cached copy with a "Showing saved… Pull to refresh when you are online" banner. Logging, uploads, and moderation require a connection.
- **Video:** check-in clips are not queued; the sheet keeps the user informed and asks them to retry online.

## 7. Android push (optional)

Push uses Firebase Cloud Messaging and is disabled unless every required value is supplied at build time. No `google-services.json` or Google Services Gradle plugin is used; `Firebase.initializeApp` receives explicit `FirebaseOptions`.

```sh
flutter build apk --release \
  --dart-define=FCM_API_KEY=... \
  --dart-define=FCM_APP_ID=... \
  --dart-define=FCM_MESSAGING_SENDER_ID=... \
  --dart-define=FCM_PROJECT_ID=... \
  --dart-define=FCM_STORAGE_BUCKET=...   # optional
```

- Omitting any of `FCM_API_KEY`, `FCM_APP_ID`, `FCM_MESSAGING_SENDER_ID` or `FCM_PROJECT_ID` (or leaving it empty) skips Firebase entirely; the app starts and behaves as before.
- Sign-in and session restore never prompt: the registrar registers a token only if `hasPermission()` is already true. Turning the push switch on in Settings calls `requestPermission()` first, and a refusal leaves the preference off with an explanation. Once granted, `POST /api/v1/me/push/devices` stores `{"token": "...", "platform": "android"}` and token refreshes re-register.
- Sign-out calls `DELETE /api/v1/me/push/devices` with the last token in the body, best effort, while the Bearer token is still valid, then invalidates the registration at Firebase (`unregister()`) even if the request failed, so a lost request cannot leave the device receiving another account's notifications.
- The server sends `notification.title/body`, `data.url`, high Android priority, `collapse_key=sodapop-notification`, and channel `sodapop_default`. `MainActivity` creates that channel at startup (`IMPORTANCE_DEFAULT`, no heads-up), and the manifest sets `ic_stat_sodapop` as the status-bar icon and the lime brand colour. Foreground messages refresh the notifications screen; the background handler is registered so data messages are delivered.
- Tapping a notification routes the payload's relative href: `/checkins/{id}` opens the check-in, anything else opens the inbox. A tap that cold-starts the app is read through `getInitialMessage()` after the first frame, so it lands on the same screen.
- Deliverability limit: define-based initialisation covers the app while its process is alive. A push that cold-starts a force-stopped app reaches the native FCM service before Dart creates the default app, so guaranteed cold-start delivery needs a build-time `google-services.json` (gitignored, generated from CI secrets) and the Google Services plugin applied when that file exists.
- Full setup, verification with `go run ./cmd/fcmtest`, and troubleshooting: [`docs/fcm.md`](fcm.md).

## 8. CI & Release Pipeline

- `.github/workflows/flutter-android.yaml` runs `flutter analyze`, `flutter test`, and `flutter build apk --release` in `mobile/` with SHA-pinned actions.
- `.releaserc.yaml` + `.github/workflows/release.yaml` bump `mobile/pubspec.yaml` to `${nextRelease.version}+${runNumber}`, sign the release builds when `ANDROID_KEYSTORE_BASE64` is configured, and attach `sodapop-<version>-android.apk` to the GitHub Release. The App Bundle is uploaded as the `app-release-aab` workflow artifact (not a release asset: it is a submission format, not something users install) with the same version code as the APK (`git rev-list --count HEAD`, guarded so it must exceed the highest code already on Play), so Play never sees a decreasing code. Both builds refuse to run without a signing config rather than shipping a debug-signed artifact.
- `.github/workflows/play-store.yaml` reuses that artifact (no rebuild) and publishes it to the track in `GOOGLE_PLAY_TRACK` when `GOOGLE_PLAY_SERVICE_ACCOUNT_JSON` is set; without the secret the publish job is skipped. The service account needs the Google Play Android Developer API enabled and Play Console access to the package, and the app must already exist in Play Console because the API cannot create it.
