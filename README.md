# Sodapop

Untappd, but for soda. Scan a can or bottle, log where you found it, rate it in quarter-stars, see what your friends are drinking, and build a shared catalog of soft drinks — craft sodas, colas, ginger beers, root beers, sparkling waters, energy drinks, iced teas, and kombuchas.

Self-hosted, single Go binary + SQLite (Ent ORM + versioned migrations), server-rendered HTML with a TypeScript PWA and a native Flutter Android companion app.

**Public preview:** signed-out visitors can browse `/` and `/people` for public pours and the opted-in public profile directory, and the Android app starts on `https://sodapop.vandijke.xyz` with the same read-only preview. On that hosted instance a shared `demo` / `demo` account is seeded so anyone can post. Posting, toasting, saving, commenting, search, and catalog browse still require a real login, and friends-only or private pours are never exposed anonymously.

## v1.12 highlights

Shipped on top of v1.11. The OpenAPI surface is `1.12.0`.

- **Author editing:** a check-in can be corrected for 24 hours after it is logged — rating, serving, preparation, note, venue, visibility, price and currency — from `/checkins/{id}/edit` or `PATCH /api/v1/checkins/{id}`. Comments can be rewritten by their author. Both stamp `edited_at`, and the detail page shows a subtle "edited" marker. Another member's row and a soft-deleted row are `404`; an edit past the window is `400 edit_window_closed`.
- **Price, currency and spend:** check-ins accept an optional `price_cents` with an ISO-4217 `price_currency` in the composer, the edit form and `POST /api/v1/checkins`. `/insights` and `GET /api/v1/stats/me/insights` add per-currency spend totals, and venue shelf reports carry a currency beside their price.
- **Saved searches with drop alerts:** `/settings/searches` stores up to 25 standing catalog queries (words, beverage type, style, brand, flavour, caffeine-free, sugar-free) with an optional alert toggle. When a published drink becomes active, limited or seasonal, `catalog.Service.Drops` evaluates the saved searches and writes one `drop_alert` notification per member, debounced for 24 hours. `GET|POST /api/v1/me/searches` and `DELETE /api/v1/me/searches/{id}`.
- **Barcode contribution:** verified members attach a barcode to an existing drink from its page or `POST /api/v1/drinks/{slug}/barcodes`. Codes are normalized to GTIN-14 with the GS1 check digit verified, a repeat submission is a no-op, a code owned by another drink is a `409` that names it, newly added rows record the contributor in the catalog revision trail, and contributions are capped at 20 per member per hour.
- **Follower and following lists:** `/u/{handle}/followers` and `/u/{handle}/following` (the profile counts now link there) show a keyset-paged member list with follow/unfollow and mutual-friend badges, and `GET /api/v1/users/{handle}/followers|following` serve the same with `followed_by_viewer`/`is_friend` flags. Non-public profiles stay `404` for non-friends, and blocks hide rows per viewer.
- **Android recap:** the app's Year in Soda screen now takes its year chips from `years_with_data`, reads the year's badges from the recap payload instead of a second request, and states the flavour fingerprint's scope from `fingerprint.whole_history`.

## v1.11 highlights

Shipped on top of v1.10. The OpenAPI surface is `1.11.0`.

- **Share cards:** `/passport` and `/you` can mint a revocable capability link that renders a public page with Open Graph metadata and a generated 1200×630 PNG summary. Cards are server-rendered from the same passport and streak data, links never appear for anyone else, revocation is immediate for the HTML page, and the PNG is cached publicly for five minutes.
- **Taste-twin guided queue:** `/taste` gains "Drink this next", up to five friend-derived pours with reasons such as "3 taste twins rated it 16+", "New style for you" or "Above your average rating". Candidates respect check-in visibility and friendship, and the queue is derived per request rather than stored.
- **Live notifications:** the signed-in web client keeps its unread count and inbox current through `GET /notifications/stream`, a Server-Sent Events stream. A committed row is published on an in-process bus immediately, so the update lands in well under a second; the stream also reconciles against the database every 60 seconds, sends a comment heartbeat every 20 seconds, and closes after 30 minutes so the browser reconnects. The Flutter app uses the token-scoped twin, `GET /api/v1/notifications/stream`, with the same frames: it runs while the app is in the foreground, pauses when it is backgrounded, and reconnects with exponential backoff, while FCM still covers notifications when the app is closed. The bus is per process, so this assumes one server instance.
- **Delivery history:** `/admin/deliveries` lists outbox rows with status filters, attempt counts, last error and timestamps, and lets an admin retry an abandoned delivery without resetting rows that are still in flight.
- **Native Android push (FCM):** optional and configuration-driven. `POST`/`DELETE /api/v1/me/push/devices` register a device token; once a Firebase service account is saved at `/admin/settings` (or supplied through `FCM_SERVICE_ACCOUNT_JSON`), notification fan-out queues one `fcm` delivery per device and the worker exchanges the service-account key for an OAuth2 token before calling FCM HTTP v1. With no credentials the path is a silent no-op, and tokens rejected as unregistered are pruned. The Android app registers when Firebase values are supplied at build time and skips Firebase entirely otherwise. Setup, verification and troubleshooting: [`docs/fcm.md`](docs/fcm.md).
- **Upgrade notes:** migrations `0012_share_links.sql` and `0013_delivery_history.sql` are additive; `push_devices` is Ent-managed. FCM credentials are optional and should be supplied through the environment or admin settings, never committed.

## v1.10 highlights

Shipped on top of v1.9. The OpenAPI surface is `1.10.0`.

- **Badge levels and new families:** badge rules accept one to three ascending thresholds per counter, and awarding keeps the highest level. New seeded badges cover brands, countries, venue kinds, friends and streaks, and the admin editor round-trips multi-threshold rules.
- **Streaks:** personal stats gain current and longest streak, counted from distinct UTC check-in days, and `GET /api/v1/stats/me` exposes both.
- **Venue offers:** an admin can mark a drink as on offer at a venue from `/admin/venues/{id}`, and the venue page surfaces the flag.
- **Personal activity timeline:** `/you` shows the viewer's own recent activity, backed by `GET /api/v1/me/activity`. Member feeds stay friends-scoped; the only anonymous feed is the read-only public preview.
- **Analytics allowlist:** browser events are restricted to a fixed, sanitized set of names and properties, and nothing fires when Umami is disabled.

## v1.9 highlights

Shipped on top of v1.8. The OpenAPI surface is `1.9.0`. This release adds account lifecycle endpoints, a privacy-reviewed nearby feed across web, API and Android, an opt-in public drink fact sheet, and social push coverage.

- **Account lifecycle API:** `GET /api/v1/me/export` returns the same JSON export as `/export.json` as a raw attachment, and `DELETE /api/v1/me` closes the account after echoing the handle in `{"confirm":"<handle>"}`. Deletion removes sessions, revokes API and inbound tokens, then anonymises the row — email, handle, display name, bio, country, avatar and password are erased and the handle is released — while check-ins and comments stay as a deleted user. The last live admin cannot be deleted (`409 last_admin`), and there is no purge job.
- **Nearby feed:** signed-in members can search for visible pours around a one-shot location on `/nearby`, or call `GET /api/v1/feed/nearby` with latitude, longitude and a 0.1–25 km radius. Coordinates are used only for the request, snapped before querying, never stored or echoed, and distances are returned in 100 m buckets. The feed respects friendship, follow, visibility and block rules; there is no global or anonymous nearby feed.
- **Public read-only drink API:** an admin can publish a drink, after which `GET /api/v1/public/drinks/{slug}` serves a minimal catalog fact sheet without authentication. Unpublished, provisional, merged, discontinued and unknown slugs all return the same `404`, there is no collection or search route, and ratings appear only once three people have rated the drink.
- **Push coverage:** browser push subscription now enables `push_enabled`, so delivery is not silently blocked. Friend requests, accepts, toasts, comments and mentions dispatch through the same integration/Web Push path; badges and system notices stay in-app. Native Android push remains deferred.
- **Android Nearby and account controls:** the app adds a Nearby screen from Discover, with coarse or fine one-shot location, radius chips and distance buckets, plus account export and closure in Settings. Admin surfaces and native push are still not in the app.

## v1.8 highlights

Shipped on top of v1.7. The OpenAPI surface is `1.6.1`; most of this release closes the Android parity gap and adds the APIs that made it possible.

- **Native Android parity:** drink detail with per-100 ml facts, flavour intensity and a community gallery; native video playback for check-in clips; compare 2–6 sodas; a friends directory with requests; rich check-ins with serving, venue, visibility, a 1,000-character note and camera/gallery photo or short video; venue photo/menu upload; full list CRUD; passport stamps; AI drink drafting from notes or a barcode; saved posts; comment replies, mention links and pagination.
- **Mobile account controls:** a Settings screen for profile, theme, units, email/push preferences, public profile, analytics opt-out, caffeine bedtime, password change, session revoke, blocked people and account counts. Theme changes apply app-wide. Native registration, email-verification status/resend, and password-reset request complete the onboarding flow.
- **Offline reads:** the last friends feed and the last 30 viewed drinks with galleries are cached. When the network fails the app shows the cached copy with a refresh banner, and queued check-ins flush when connectivity returns or the app resumes.
- **API additions:** list create/update/delete and item add/remove, `GET /api/v1/compare`, passport stamps (`totals`, `styles`, `venue_kinds`, `countries`, `recent`), `GET/PATCH /api/v1/me/settings`, session list/revoke, password change, blocked people, public `auth/config`, registration, email verification and resend, password-reset request/confirm, and a viewer-specific `saved` flag on check-in detail.
- **Still web-only:** admin tools, account export/closure, Web Push registration, and the public read-only API. Nearby remains deferred pending privacy review.

## v1.7 highlights

Shipped on top of v1.6. The OpenAPI surface is unchanged at `1.3.0`; this release is operational tooling and HTML admin pages, with no new `/api/v1` routes.

- **Automatic backups and an offline restore:** `internal/backup` takes consistent snapshots with `VACUUM INTO`, writes `sodapop-YYYYMMDD-HHMMSS.db` into `${DATA_DIR}/backups` (default `data/backups`) with mode `0600`, verifies each with a read-only integrity check, and keeps the 14 newest. A snapshot runs at startup and then hourly behind a 24-hour gate and a `backup` lease in `scheduler_state`. Restore is deliberately offline: stop the server and run `go run ./cmd/restore -from <backup> -db <database> -yes`. There is no HTTP restore endpoint.
- **System pane:** `/admin/system` shows version, uptime, Go/OS/arch, database path and size, WAL size, migration version and name, the backup directory, snapshot count and last backup, outbox depth, table counts, scheduler leases and the backup list. `POST /admin/backup` creates a snapshot on demand.
- **Badge management:** `/admin/badges` lists every definition with its award count, creates badges, edits name/description/kind/rule (the slug is permanent) and deletes a definition only when nobody has earned it.
- **Venue merge:** `/admin/venues` searches by venue name, city or known alias, shows the source venue's aliases, and merges a source into a target with cycle, missing and invalid-id errors. The merge records a `venue` catalog revision with `merged_from`/`merged_into`.
- **Digest status:** `/admin/digest` is a read-only view of last run, the next Monday 09:00 UTC run, lease lock, recipient count and pending digest emails, alongside the existing CSRF-protected manual trigger.
- **Starter catalog:** `SEED_CATALOG=1` (`task seed:catalog`) idempotently adds 21 brands and 29 drinks by slug without barcodes or images; uncertain nutrition stays unset, and plastic containers use `pet`.
- **Admin navigation and access:** an admin nav now spans `/admin`, `/admin/settings`, `/admin/badges`, `/admin/venues`, `/admin/digest` and `/admin/system`, and the More menu exposes Admin only to `role=admin`. Moderators keep the `/admin` overview; the new pages are admin-only.

## v1.6 highlights

Shipped on top of v1.5. The OpenAPI surface is now `1.3.0`.

- **Saved check-ins:** bookmark any check-in you can see (including your own), idempotently, from the feed or detail page. `/saved` pages them newest-save-first, and `GET /api/v1/me/saved` returns the same list with `saved: true` and no totals. A bookmark never widens visibility.
- **@mentions:** `@handle` in a comment links to the profile and sends a best-effort mention notification that respects blocks and the parent check-in's visibility.
- **Comment pagination:** threads load oldest-first in keyset pages via `before`, 50 per page by default and 100 maximum, with `has_more`/`next_before` and no total, so long threads are not silently cut off.
- **Report controls:** comments and drink gallery images can be reported through the same moderation queue, and comment/mention notifications deep-link to `/checkins/{id}#comments`.

## v1.2 highlights

Shipped on top of v1.1. See [docs/product.md](docs/product.md) for the product surface and [docs/architecture.md](docs/architecture.md) for routes and access rules.

- **Comments on check-ins:** flat threads on any check-in the viewer can see, capped at 1,000 characters and 30 comments per user per hour. Comment visibility inherits the parent check-in, and blocked pairs are filtered from the thread.
- **Venue photos and menus:** verified members can attach up to 6 active photos or menus per venue (20 per venue) with an optional 80-character label; the uploader or a moderator can remove them.
- **Compare sodas:** `/compare` renders 2–6 drinks side by side, including nutrition per 100 ml, container, taxonomy and ratings once the three-rater threshold is met.
- **Richer public profiles:** opted-in `/u/{handle}` pages show earned badges, top styles and visible lists. Unearned badges and their progress stay private.
- **Reporting:** check-ins, comments and profiles can be reported from the Android app's overflow menu or from the check-in and profile pages in the browser, and all of them land in one moderation queue at `/admin`. Fixed reasons keep the queue filterable, and a repeat report while one is open returns the existing entry.
- **Moderation actions:** an admin or moderator can resolve, dismiss or remove the reported content, rewrite a comment or check-in note in place, or suspend the account behind a user report. Removing a check-in or comment is a soft delete, and suspension signs the account out everywhere and revokes its API tokens and push devices. Suspended accounts stay listed on `/admin` so a suspension can be reversed once the mistake is clear.
- **Blocks and safety:** block or unblock from a profile or `/settings/blocked`. Blocking removes friendships and follows in both directions and hides both users from feeds, profiles, comments, toasts and notifications; API list reads also return 404. Cross-user reads stay `404`, never `403`.
- **Drink image galleries:** verified members can add attributed images through the same 12 MiB image pipeline; admins set the primary image and remove images. Open Food Facts images remain proxied and attributed under the existing ODbL boundary.
- **AI draft sessions:** conversational drink drafting persists turns in `ai_draft_sessions` with message, revise and commit endpoints, reusing the same `x-opencode-session` across the conversation.
- **Catalog audit and admin notes:** reports carry internal admin notes, catalog writes keep their revision trail, and runtime settings changes are audited.
- **First-run setup and runtime settings:** a fresh instance prints a one-time `setup required:` token, `/setup` creates the first verified admin, and `/admin/settings` overlays audited runtime values with `default|env|db` source badges.
- **Expanded API and Android:** OpenAPI `1.2.0` added comments, media, lists, mixes, taste, badges/passport, saved venues, follows/blocks and admin notes. The Android app covers check-in detail and comments, other-user profiles with follow/block, notification actions, lists, saved venues, venue search/detail, insights, taste, passport/badges and mixes; video clips still open in the web app.

## Planning & Specification Docs

| Document | Covers |
|---|---|
| [docs/product.md](docs/product.md) | Positioning, soda taxonomy, user flows for scanning, check-ins, nearby pours, notifications, settings, account lifecycle, profiles, insights and drops, public drink facts, barcode & PWA requirements, OIDC, OpenCode AI, integrations, Android app, acceptance criteria |
| [docs/architecture.md](docs/architecture.md) | Go 1.27 + Ent ORM + SQLite migrations, HTTP surface including nearby, account lifecycle and the public drink route, indexability rules, Home Assistant webhook auth, Authelia OIDC + local email verification, OFF v3.6, OpenCode ("opencode2") AI, OTel, Umami, Docker/CI |
| [docs/data-model.md](docs/data-model.md) | Ent ORM schemas (`ent/schema/`), versioned migration registry (`internal/db/migrations.go` plus `internal/db/migrations/*.sql`, through `0010`), `schema_consistency_test.go`, and full resulting SQLite DDL + FTS5 + views |
| [docs/design-direction.md](docs/design-direction.md) | Fresh lime visual system (`#B4E32C` fill, `#16241A` forest ink, `#F2F4E6` cream / `#0C130E` dark), typography, components, scanner overlay, accessibility |
| [docs/mobile.md](docs/mobile.md) | Flutter Android app (`mobile/`): server onboarding, OIDC Custom Tab + one-time code + `sd_` token exchange, native registration and reset, `mobile_scanner` ML Kit, Nearby with one-shot location, account export/closure, full member parity, offline check-in outbox and read cache, APK CI/release |
| [docs/roadmap.md](docs/roadmap.md) | Dependency graph and phases `P0`–`P11` with build lists, exit criteria, shipped v1.1–v1.9 status, and definition of done |

## Highlights

- **Check-ins that keep the moment:** JPEG/PNG/GIF/WebP photos are re-encoded to stripped, resized JPEG with thumbnails; MP4/WebM/QuickTime clips are stored as-is.
- **Taste Twin:** friends with similar palates, scored from overlapping quarter-star ratings.
- **Mix Lab:** publish soda mixes with up to six components and parts, then log them like any other drink.
- **Soda Passport:** styles, venue kinds and countries collected, with recent pours.
- **Badges, lists and Wishlist:** idempotent badge evaluation, curated lists, and a system Wishlist.
- **PWA with a real build:** TypeScript sources compile through Vite to hashed assets; the Go binary serves the manifest-resolved bundle, service worker, offline queue and Web Push.
- **Integrations without noise:** weekly email digest, Web Push, Home Assistant webhook, Matrix room notifications, TRMNL/RSS feed, and CSV/JSON import/export. No Discord.
- **Home Assistant inbound:** `POST /hooks/ha/{token}` accepts a machine check-in by GTIN or slug with an optional quarter-star rating, note, venue and serving; tokens are minted and revoked at `/integrations`, stored hashed, one active per user, and rate limited. `GET /api/v1/integrations/home-assistant` reports wiring state for a sensor.
- **Notifications:** `/notifications` lists friend requests, accepts, new check-ins from people you follow, toasts, comments, mentions, badges, catalog drops and system messages with an unread badge in the nav, per-item and mark-all read, plus `GET /api/v1/notifications` and `POST /api/v1/notifications/read`. A followed member's new check-in notifies followers who may see it, respects the per-user `friend_checkin_alerts` toggle, and reaches the web, Web Push and FCM.
- **Settings that cover the account:** profile and avatar, theme, metric/imperial units, caffeine bedtime, notification channels, default visibility, opt-in public profile, analytics opt-out that removes the Umami script, password change, session list and revoke, sign out everywhere, API tokens, JSON export and immediate account deletion.
- **Check-in detail:** `/checkins/{id}` and `GET /api/v1/checkins/{id}` render one pour with owner/friend/anonymous visibility, 404 for private rows, flat comments, and toast or soft-delete actions.
- **Catalog browse:** `/drinks`, `/brands`, `/brands/{slug}`, `/styles` and `/styles/{slug}` with style (including children), brand, flavour, caffeine-free, sugar-free and lifecycle status filters, name/rated/newest sorts, 24 per page. HTML only; there is no collection API.
- **Drops:** drink statuses `limited`, `seasonal` and `discontinued` with `limited_until` and `discontinued_at`, a `/drops` page, an admin status action, and one idempotent wishlist notification when a wishlisted soda is discontinued.
- **Public profiles and insights:** opt-in `/u/{handle}` pages with friend-aware check-in visibility, and `/insights` with sugar/caffeine/calorie totals derived from per-100 ml facts and logged volume, a zero-filled daily series, caffeine clearance at a 5 h half-life and a late-caffeine flag against your bedtime.
- **Year in soda:** `/recap/{year}` reads the signed-in member's own year without stored counters — check-ins, unique drinks, styles and new styles, venues, cities and countries, longest streak clipped to the year, average rating, top drink/brand/styles/venue, rating distribution, an overall-rating year delta and a flavour fingerprint. Empty years render an empty state instead of a 404, and `GET /api/v1/me/recap/{year}` returns the same aggregate plus `years_with_data`, the year's `badges` and `fingerprint.whole_history`, so the Android Year in Soda screen needs no probing and no second request.

- **Barcode-first check-ins:** native `BarcodeDetector` where available plus a self-hosted ZXing-C++ WebAssembly fallback (`barcode-detector`, `zxing_reader.wasm`) on iOS Safari and Firefox, and native CameraX/ML Kit (`mobile_scanner`) on Android; `GET /scan?gtin=` resolves a code, the scanner decodes at about 10 fps with torch when supported and releases the camera on close or tab hide; GTIN-14 normalization; local cache → Open Food Facts v3.6 (ODbL-isolated) → 20-second unknown-soda creation flow.
- **Soda-native taxonomy:** 17 parent style families with substyles, intensity-scored flavour tags, sweetener/acid/carbonation descriptors, caffeine/sugar/calorie facts per 100 ml, and packaging presets.
- **Venues that fit soda:** hotels (minibar & lobby fridge finds), corner shops, cafés, bars, restaurants, festivals, and vending machines, with Nominatim address lookup and 150 m deduplication.
- **Venue shelf:** members report what is on a venue's shelf, with an optional price, an ISO-4217 currency and a short note. Reports merge with the last 30 days of check-ins into fresh and stale bands, reports can be retracted, and `/nearby` adds a "Your wishlist, nearby" block when a nearby venue carries a wished-for drink. Web, `GET|POST /api/v1/venues/{id}/shelf` and the Android venue screen.
- **Wishlist alerts:** two in-app-only notifications, off by default and deduplicated for seven days: a friend checks in a wishlisted drink, or a saved venue reports one in stock. Toggles live on `/settings`, in the Android settings screen and at `GET|PUT /api/v1/me/wishlist/alerts`; they never become push messages.
- **Editing, prices and spend:** authors can correct a check-in or a comment for 24 hours, check-ins record an optional price with a currency, and `/insights` totals spend per currency. A repeated shelved price now carries its currency too.
- **Saved searches and catalog drops:** standing catalog queries notify the owner once when a matching soda enters the catalog, debounced for 24 hours and capped at 25 searches per member.
- **Barcode contribution:** any verified member can attach a barcode to an existing drink; the code is GTIN-14 normalized with a verified check digit, conflicts name the owning drink, and each new row lands in the catalog revision trail.
- **Follower and following lists:** per-user `/u/{handle}/followers` and `/u/{handle}/following` pages and the matching API reads, with the same visibility, block and 404 rules as profiles.
- **Quiet social:** mutual friends, one-way follows, chronological keyset feed, one-tap toast with 5 s undo, personal stats, custom lists, Wishlist, and retroactive-safe badges.
- **Authelia OIDC + verified local accounts:** OIDC Authorization Code + PKCE S256 with RS256 JWKS verification and `admins` group sync, alongside local email+password signup with mandatory email verification (`ALLOW_PASSWORD_FALLBACK`). The Android app can also sign in with a 6-character device pairing code approved on `/auth/device` (Device Pairing v1, `POST /auth/device/start|poll`, minting a read/write/feed `sd_` token).
- **First-run setup without a default password:** a fresh instance prints a one-time `setup required:` token (or reads `SETUP_TOKEN`); `/setup` atomically creates the first verified admin, then closes after that admin exists and reopens only when no live admin remains (see the last-admin recovery note in `docs/architecture.md`). No seeded credentials.
- **Admin settings panel:** `/admin/settings` manages site name, SMTP, Umami, registration and password fallback, allowlists and AI, with masked secrets, `default|env|db` source badges and restart labels for startup-only OTel. Values apply from an immutable runtime snapshot; secrets are encrypted with `SESSION_SECRET`.
- **OpenCode ("opencode2") AI assistant:** optional admin-configured OpenCode Zen (`https://opencode.ai/zen/go/v1`) or OpenAI-compatible endpoints (`ai_endpoints` with AES-GCM encrypted keys, `NormalizeAIBaseURL`, honest `User-Agent: sodapop/<version>` and `x-opencode-session` headers) for conversational/vision drink drafting, check-in tasting-note polish, and Soda Sommelier recommendations.
- **Observability & privacy-first analytics:** OpenTelemetry (`v1.47.0`) traces, metrics (`/metrics`), and correlated JSON logs via OTLP, plus optional self-hosted Umami analytics with an event allowlist and per-user opt-out.
- **Store-ready legal pages:** `/privacy`, `/terms` and `/account/delete` are public, render only the processors the instance actually runs, and are configured with `LEGAL_CONTROLLER_NAME`, `LEGAL_CONTACT_EMAIL`, `LEGAL_CONTACT_ADDRESS` and `LEGAL_HOSTING_REGION`. Deleting an account anonymises the user, revokes every credential and keeps shared content as a deleted user (see `docs/legal.md` and `docs/play-store.md`).

## MCP server

Sodapop ships a personal read/write [Model Context Protocol](https://modelcontextprotocol.io/) server over Streamable HTTP at `POST /api/mcp`. It uses JSON-RPC 2.0 with JSON responses, accepts only `Authorization: Bearer <token>` (never cookies, OIDC sessions or CSRF form posts), and supports protocol versions `2024-11-05`, `2025-03-26`, `2025-06-18` and `2025-11-25`. Requests larger than 4 MiB and JSON-RPC batches are rejected.

Two credentials are accepted:

- A personal API token created at `/settings/tokens`. Read tools need the `read` scope; write tools need the `write` scope and, like the REST routes they delegate to, a verified email where applicable. Every tool is scoped to the token owner and inherits the normal visibility, friendship, block, rate-limit, ownership and admin rules.
- An optional deployment fallback token in `SODAPOP_MCP_TOKEN` (non-empty only, compared in constant time). It acts as the oldest active admin, or the oldest active member when no admin exists. Ownership checks still use that resolved user, and admin-only tools still require an admin role.

Read tools:

| Tool | Description |
|---|---|
| `get_profile` | Token owner's handle, display name, bio, avatar URL, creation date and pinned favourite drink |
| `get_stats` | Check-in totals, unique drinks, styles, venues, badges, toasts received and streaks |
| `list_checkins` | Owner's check-ins with date, visibility, rating, photo and sort filters (limit capped at 50) |
| `get_checkin` | One check-in by ID, respecting visibility and block rules; invisible rows report not found |
| `get_feed` | Owner's chronological feed, optionally the following tab (limit capped at 50) |
| `search_venues` | Venue search by name, city or alias (query at least 2 characters, results capped at 20) |

Write tools call the existing REST handlers with the authenticated token, so response shapes, validation and side effects match the API:

| Area | Tools |
|---|---|
| Check-ins | `create_checkin`, `update_checkin`, `delete_checkin`, `toast_checkin`, `untoast_checkin`, `bookmark_checkin`, `unbookmark_checkin` |
| Comments & reports | `create_comment`, `update_comment`, `delete_comment`, `create_report` |
| Social | `request_friend`, `accept_friend`, `remove_friend`, `follow_user`, `unfollow_user`, `block_user`, `unblock_user` |
| Lists, searches & mixes | `create_list`, `update_list`, `delete_list`, `add_list_item`, `remove_list_item`, `create_saved_search`, `delete_saved_search`, `create_mix` |
| Venues | `create_venue`, `save_venue`, `unsave_venue`, `upload_venue_media`, `delete_venue_media`, `add_venue_shelf_report`, `delete_venue_shelf_report` |
| Catalog | `create_drink`, `contribute_barcode`, `upload_drink_image`, `set_drink_image_primary`, `delete_drink_image` |
| Account | `update_settings`, `set_avatar`, `delete_avatar`, `set_favourite_drink`, `clear_favourite_drink`, `register_push_device`, `unregister_push_device`, `revoke_session`, `revoke_all_sessions`, `update_wishlist_alerts`, `mark_notifications_read` |
| AI & moderation | `create_ai_draft`, `ai_draft_message`, `ai_draft_revise`, `ai_draft_commit`, `list_ai_endpoints`, `create_ai_endpoint`, `update_ai_endpoint`, `delete_ai_endpoint`, `toggle_ai_endpoint`, `list_report_notes`, `create_report_note`, `delete_admin_note` |

Image upload tools accept base64-encoded bytes (`image_base64`, optional `filename` and `content_type`). Account deletion, password changes, API token management, backups/configuration, push test sends and AI endpoint test calls are deliberately not exposed. Email addresses, password hashes, sessions, API tokens and other users' private rows are never exposed. Example OpenCode remote MCP configuration:

```json
{
  "mcp": {
    "servers": {
      "sodapop": {
        "type": "remote",
        "url": "https://sodapop.vandijke.xyz/api/mcp",
        "headers": {
          "Authorization": "Bearer {env:SODAPOP_MCP_TOKEN}"
        },
        "oauth": false,
        "disabled": false,
        "codemode": false
      }
    }
  }
}
```

Set `SODAPOP_MCP_TOKEN` in the environment to either a personal `sd_` token (with `read` and/or `write` scope) or the deployment's `SODAPOP_MCP_TOKEN` value, and keep it out of version control.

## TRMNL plugins

Four polling plugins for a [TRMNL](https://usetrmnl.com) e-ink display live in `trmnl/`. They hold no transform code: each one polls a ready-to-render JSON endpoint under `/api/v1/trmnl/`, so the Liquid views render exactly what the server returns.

| Plugin | Shows | Auth needed |
| --- | --- | --- |
| `trmnl/checkins` | Latest public pours, or one member's pours | None (public feed) |
| `trmnl/new-drinks` | New drinks, venues and members | `read` API token on an admin or moderator account |
| `trmnl/admin` | Moderation queue and site activity | `read` API token on an admin or moderator account |
| `trmnl/me` | Your stats, streaks, recent pours and notifications | `read` API token |

Three plugins need a Bearer token: create one at `/settings/tokens` with the `read` scope and paste it into the plugin's `api_token` password field. The `admin` and `new-drinks` endpoints additionally require the token owner to have the admin or moderator role; a member token gets a 404 there. `trmnl/checkins` is public, and its optional `handle` field narrows the feed to one public profile (leave it blank for the community feed).

CI lints every plugin in `.github/workflows/trml.yaml`, and the release workflow calls it to push. Pushing needs the `TRML_TOKEN` repository secret (a TRMNL plugin API key). The first push of a plugin without an `id:` creates it, then the job prints the new ID and fails; pin it as `id: <n>` in that plugin's `src/settings.yml` and commit, so later pushes update the existing plugin instead of creating a duplicate. `trmnl/README.md` covers local preview, lint, push and each plugin's custom fields.

### TRMNL API

Each response is always HTTP 200 with a complete object (empty arrays and zero counters included), absolute URLs based on `BASE_URL`, and integer ratings formatted as stars. The check-ins route is public and shares the preview IP rate limit; the other three require a `read` bearer token, with the admin and new-drinks routes restricted to admin or moderator accounts.

| Endpoint | Returns | Auth |
| --- | --- | --- |
| `GET /api/v1/trmnl/checkins` | Recent public pours, optional `?handle=` and `?limit=` (max 20) | None |
| `GET /api/v1/trmnl/new-drinks` | Recent drinks, venues or members, `?scope=drinks\|venues\|users\|all` | `read` + admin/moderator |
| `GET /api/v1/trmnl/admin` | Counters, open reports, activity and an attention banner | `read` + admin/moderator |
| `GET /api/v1/trmnl/me` | Your stats, streaks, notifications and recent pours | `read` token |


## Stack

- **Backend:** Go 1.27, stdlib `net/http`, `html/template`, pure-Go SQLite (`modernc.org/sqlite`, WAL, FTS5), **Ent ORM (`entgo.io/ent v0.14.6`)** + versioned migration registry (`internal/db/migrations`)
- **Web / PWA:** Vite 8, TypeScript 7, hashed assets served by Go, service worker + offline check-in queue
- **Android:** Flutter (`mobile/`, Material 3, Riverpod, GoRouter, Dio, `mobile_scanner`, `webview_flutter`, `flutter_secure_storage`)
- **Observability & Analytics:** OpenTelemetry (`otelhttp`, `otelslog`, OTLP/Prometheus) + Umami

## License

[MIT](LICENSE)
