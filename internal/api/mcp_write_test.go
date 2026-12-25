package api

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mcpWriteCall(t *testing.T, h *harness, token, name string, args any) (map[string]any, bool, string) {
	t.Helper()
	return mcpCallTool(t, h, token, name, args)
}

func mcpWriteOK(t *testing.T, h *harness, token, name string, args any) map[string]any {
	t.Helper()
	sc, isErr, text := mcpWriteCall(t, h, token, name, args)
	if isErr {
		t.Fatalf("%s unexpectedly errored: %s", name, text)
	}
	return sc
}

func mcpWriteData(t *testing.T, h *harness, token, name string, args any) map[string]any {
	t.Helper()
	sc := mcpWriteOK(t, h, token, name, args)
	if d, ok := sc["data"].(map[string]any); ok {
		return d
	}
	return sc
}

func mcpWriteErr(t *testing.T, h *harness, token, name string, args any) string {
	t.Helper()
	_, isErr, text := mcpWriteCall(t, h, token, name, args)
	if !isErr {
		t.Fatalf("%s unexpectedly succeeded", name)
	}
	return text
}

func TestMCPWriteScopeVerifiedAndEnvToken(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	ctx := context.Background()
	// Pin the deterministic operator order: the deployment token resolves to
	// the oldest active admin, else the oldest active member.
	for i, id := range []string{h.alice, h.bob} {
		if _, err := h.server.DB.Client.User.UpdateOneID(id).
			SetCreatedAt("2020-01-0" + strconv.Itoa(i+1) + "T00:00:00Z").Save(ctx); err != nil {
			t.Fatalf("pin created_at: %v", err)
		}
	}

	// A read-only token can read but cannot write.
	readOnly, _, err := h.server.Auth.CreateAPIToken(ctx, h.alice, "read only", []string{"read"})
	if err != nil {
		t.Fatalf("read token: %v", err)
	}
	if msg := mcpWriteErr(t, h, readOnly, "create_checkin", map[string]any{"drink_id": fx.drink1.ID}); !strings.Contains(msg, "insufficient scope") {
		t.Errorf("read-only write error = %q, want insufficient scope", msg)
	}
	if _, isErr, text := mcpWriteCall(t, h, readOnly, "list_checkins", map[string]any{}); isErr {
		t.Fatalf("read-only token read failed: %s", text)
	}

	// A write-only token can write but not call read tools.
	writeOnly, _, err := h.server.Auth.CreateAPIToken(ctx, h.alice, "write only", []string{"write"})
	if err != nil {
		t.Fatalf("write token: %v", err)
	}
	sc := mcpWriteOK(t, h, writeOnly, "create_checkin", map[string]any{"drink_id": fx.drink1.ID, "rating": 4.0})
	if _, ok := sc["data"].(map[string]any); !ok {
		t.Fatalf("write-only create response = %v", sc)
	}
	if msg := mcpWriteErr(t, h, writeOnly, "list_checkins", map[string]any{}); !strings.Contains(msg, "insufficient scope") {
		t.Errorf("write-only read error = %q, want insufficient scope", msg)
	}

	// Unverified accounts cannot use verified-email write routes.
	unverified, err := h.server.DB.Client.User.Create().
		SetHandle("carol").SetEmail("carol@example.com").SetDisplayName("Carol").
		SetRole("user").Save(ctx)
	if err != nil {
		t.Fatalf("unverified user: %v", err)
	}
	unverifiedTok, _, err := h.server.Auth.CreateAPIToken(ctx, unverified.ID, "unverified", []string{"read", "write"})
	if err != nil {
		t.Fatalf("unverified token: %v", err)
	}
	if msg := mcpWriteErr(t, h, unverifiedTok, "create_checkin", map[string]any{"drink_id": fx.drink1.ID}); !strings.Contains(msg, "email not verified") {
		t.Errorf("unverified write error = %q, want email not verified", msg)
	}
	// The one write tool whose REST route does not require a verified email works.
	if _, isErr, text := mcpWriteCall(t, h, unverifiedTok, "mark_notifications_read", map[string]any{}); isErr {
		t.Errorf("unverified mark_notifications_read errored: %s", text)
	}

	// Deployment fallback token maps to the oldest active user (alice) when no
	// admin exists; ownership still applies and admin-only tools are refused.
	t.Setenv("SODAPOP_MCP_TOKEN", "deploy-secret-token")
	if msg := mcpWriteErr(t, h, "deploy-secret-token", "update_checkin", map[string]any{"id": fx.bobPublic.ID, "note": "hijacked"}); msg == "" {
		t.Errorf("env token foreign update returned no error")
	}
	if msg := mcpWriteErr(t, h, "deploy-secret-token", "set_drink_image_primary", map[string]any{"id": 1}); !strings.Contains(msg, "admin only") {
		t.Errorf("env token admin tool error = %q, want admin only", msg)
	}
	// Own check-in write works through the env token as that resolved user.
	if d := mcpWriteData(t, h, "deploy-secret-token", "create_checkin", map[string]any{"drink_id": fx.drink1.ID}); d["id"] == nil {
		t.Errorf("env token create_checkin = %v", d)
	}

	// With an admin present the env token resolves to the admin and can use
	// admin-only tools, while ownership rules still apply to regular tools.
	admin, err := h.server.DB.Client.User.Create().
		SetHandle("root").SetEmail("root@example.com").SetDisplayName("Root").
		SetRole("admin").SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	if _, isErr, text := mcpWriteCall(t, h, "deploy-secret-token", "list_report_notes", map[string]any{"id": 9999}); isErr && strings.Contains(text, "admin only") {
		t.Errorf("admin env token refused admin tool: %s", text)
	}
	if sc := mcpWriteOK(t, h, "deploy-secret-token", "update_settings", map[string]any{"theme": "dark"}); sc["data"] == nil {
		t.Errorf("admin env update_settings = %v", sc)
	}
	_ = admin
}

func TestMCPWriteCheckinLifecycleAndOwnership(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	ctx := context.Background()
	img := base64.StdEncoding.EncodeToString(jpegBytes(t))

	created := mcpWriteData(t, h, fx.aliceToken, "create_checkin", map[string]any{
		"drink_id": fx.drink1.ID, "rating": 4.5, "visibility": "public",
		"note": "mcp note", "image_base64": img, "filename": "p.jpg", "content_type": "image/jpeg",
	})
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create_checkin response missing id: %v", created)
	}
	if created["rating"] != float64(18) {
		t.Errorf("rating = %v, want 18 quarter-stars", created["rating"])
	}
	if created["photo_media_id"] == nil {
		t.Errorf("photo_media_id missing after image upload: %v", created)
	}

	// Owner update within the edit window.
	updated := mcpWriteData(t, h, fx.aliceToken, "update_checkin", map[string]any{
		"id": id, "rating": 12, "note": "updated note", "visibility": "friends",
	})
	if updated["rating"] != float64(12) || updated["note"] != "updated note" || updated["visibility"] != "friends" {
		t.Errorf("update_checkin = %v", updated)
	}

	// Change is visible through the read tool.
	detail, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_checkin", map[string]any{"id": id})
	if isErr {
		t.Fatalf("get_checkin after update: %s", text)
	}
	if detail["note"] != "updated note" || detail["rating"] != float64(12) {
		t.Errorf("get_checkin = %v", detail)
	}

	// Foreign user cannot update or delete it.
	if msg := mcpWriteErr(t, h, fx.bobToken, "update_checkin", map[string]any{"id": id, "note": "stolen"}); msg == "" {
		t.Errorf("foreign update returned no error")
	}
	mcpWriteErr(t, h, fx.bobToken, "delete_checkin", map[string]any{"id": id})
	// Seeded check-in is outside the 24h edit window.
	if msg := mcpWriteErr(t, h, fx.aliceToken, "update_checkin", map[string]any{"id": fx.c1.ID, "note": "old"}); !strings.Contains(msg, "edit_window_closed") {
		t.Errorf("expired edit error = %q, want edit_window_closed", msg)
	}
	// Keep the check-in alive after the foreign delete attempt.
	if _, isErr, _ := mcpCallTool(t, h, fx.aliceToken, "get_checkin", map[string]any{"id": id}); isErr {
		t.Fatalf("foreign delete actually removed the check-in")
	}

	// Toast / untoast and bookmark / unbookmark.
	if d := mcpWriteData(t, h, fx.aliceToken, "toast_checkin", map[string]any{"id": fx.bobPublic.ID}); d["toasted"] != true {
		t.Errorf("toast = %v", d)
	}
	if d := mcpWriteData(t, h, fx.aliceToken, "untoast_checkin", map[string]any{"id": fx.bobPublic.ID}); d["toasted"] != false {
		t.Errorf("untoast = %v", d)
	}
	mcpWriteOK(t, h, fx.aliceToken, "bookmark_checkin", map[string]any{"id": fx.bobPublic.ID})
	rec := h.doWith(t, fx.aliceToken, http.MethodGet, "/api/v1/me/saved", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), fx.bobPublic.ID) {
		t.Errorf("bookmark not visible in saved list: %d %s", rec.Code, rec.Body.String())
	}
	mcpWriteOK(t, h, fx.aliceToken, "unbookmark_checkin", map[string]any{"id": fx.bobPublic.ID})

	// Owner delete removes the new check-in and the read tool reports not found.
	mcpWriteOK(t, h, fx.aliceToken, "delete_checkin", map[string]any{"id": id})
	if _, isErr, _ := mcpCallTool(t, h, fx.aliceToken, "get_checkin", map[string]any{"id": id}); !isErr {
		t.Errorf("deleted check-in still readable")
	}

	// Invalid creation is a tool error.
	mcpWriteErr(t, h, fx.aliceToken, "create_checkin", map[string]any{"drink_id": 99999})
	mcpWriteErr(t, h, fx.aliceToken, "create_checkin", map[string]any{"drink_id": fx.drink1.ID, "rating": 9.0})
	_ = ctx
}

func TestMCPWriteCommentsReportsAndSocial(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	ctx := context.Background()

	// Comments: create, update own, foreign update/delete fails, delete own.
	comment := mcpWriteData(t, h, fx.aliceToken, "create_comment", map[string]any{"id": fx.bobPublic.ID, "body": "first"})
	cid, _ := comment["id"].(string)
	if cid == "" || comment["body"] != "first" {
		t.Fatalf("create_comment = %v", comment)
	}
	edited := mcpWriteData(t, h, fx.aliceToken, "update_comment", map[string]any{"id": cid, "body": "edited"})
	if edited["body"] != "edited" {
		t.Errorf("update_comment = %v", edited)
	}
	mcpWriteErr(t, h, fx.bobToken, "update_comment", map[string]any{"id": cid, "body": "hijack"})
	mcpWriteErr(t, h, fx.bobToken, "delete_comment", map[string]any{"id": cid})
	mcpWriteOK(t, h, fx.aliceToken, "delete_comment", map[string]any{"id": cid})

	// Reports: create and idempotent re-file.
	report := mcpWriteData(t, h, fx.aliceToken, "create_report", map[string]any{
		"entity": "checkin", "id": fx.bobPublic.ID, "reason": "spam", "details": "duplicate",
	})
	if report["id"] == nil || report["entity"] != "checkin" {
		t.Fatalf("create_report = %v", report)
	}
	again := mcpWriteData(t, h, fx.aliceToken, "create_report", map[string]any{
		"entity": "checkin", "id": fx.bobPublic.ID, "reason": "spam",
	})
	if again["id"] != report["id"] {
		t.Errorf("duplicate report id = %v, want %v", again["id"], report["id"])
	}
	mcpWriteErr(t, h, fx.aliceToken, "create_report", map[string]any{"entity": "user", "handle": "alice", "reason": "spam"})
	mcpWriteErr(t, h, fx.aliceToken, "create_report", map[string]any{"entity": "checkin", "id": fx.bobSecret.ID, "reason": "spam"})

	// Follow / unfollow, block / unblock.
	mcpWriteOK(t, h, fx.aliceToken, "follow_user", map[string]any{"handle": "bob"})
	feed, _, _ := mcpCallTool(t, h, fx.aliceToken, "get_feed", map[string]any{})
	if !strings.Contains(mustJSON(t, feed), "Bob public note") {
		t.Errorf("feed did not include followed bob: %v", feed)
	}
	mcpWriteOK(t, h, fx.aliceToken, "unfollow_user", map[string]any{"handle": "bob"})
	mcpWriteErr(t, h, fx.aliceToken, "follow_user", map[string]any{"handle": "alice"})
	if d := mcpWriteData(t, h, fx.aliceToken, "block_user", map[string]any{"handle": "bob"}); d["blocked"] != true {
		t.Errorf("block_user = %v", d)
	}
	if d := mcpWriteData(t, h, fx.aliceToken, "unblock_user", map[string]any{"handle": "bob"}); d["blocked"] != false {
		t.Errorf("unblock_user = %v", d)
	}

	// Friend request / accept / remove.
	if d := mcpWriteData(t, h, fx.aliceToken, "request_friend", map[string]any{"handle": "bob"}); d["status"] != "requested" {
		t.Errorf("request_friend = %v", d)
	}
	rows, err := h.server.Auth.Client.Friendship.Query().All(ctx)
	if err != nil || len(rows) == 0 {
		t.Fatalf("friendship rows: %v (%d)", err, len(rows))
	}
	fid := strconv.Itoa(rows[len(rows)-1].ID)
	mcpWriteOK(t, h, fx.bobToken, "accept_friend", map[string]any{"id": fid})
	if !h.server.Social.AreFriends(ctx, h.alice, h.bob) {
		t.Errorf("friendship not accepted")
	}
	accepted, err := h.server.Auth.Client.Friendship.Query().All(ctx)
	if err != nil || len(accepted) == 0 {
		t.Fatalf("accepted friendship rows: %v", err)
	}
	mcpWriteOK(t, h, fx.aliceToken, "remove_friend", map[string]any{"id": strconv.Itoa(accepted[len(accepted)-1].ID)})
	if h.server.Social.AreFriends(ctx, h.alice, h.bob) {
		t.Errorf("friendship not removed")
	}

	// Existing read tools still operate after these writes.
	if _, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_stats", map[string]any{}); isErr {
		t.Errorf("get_stats after writes: %s", text)
	}
}

func TestMCPWriteListsSearchesAndMixes(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	ctx := context.Background()

	list := mcpWriteData(t, h, fx.aliceToken, "create_list", map[string]any{
		"name": "Favourites", "description": "best", "visibility": "private",
	})
	lid, _ := list["id"].(string)
	if lid == "" {
		t.Fatalf("create_list = %v", list)
	}
	upd := mcpWriteData(t, h, fx.aliceToken, "update_list", map[string]any{"id": lid, "name": "Top Picks"})
	if upd["name"] != "Top Picks" {
		t.Errorf("update_list = %v", upd)
	}
	item := mcpWriteData(t, h, fx.aliceToken, "add_list_item", map[string]any{"id": lid, "drink_id": fx.drink1.ID, "note": "cold"})
	if item["drink_id"] != float64(fx.drink1.ID) {
		t.Errorf("add_list_item = %v", item)
	}
	// Foreign user cannot edit, delete, or remove items from alice's list.
	mcpWriteErr(t, h, fx.bobToken, "update_list", map[string]any{"id": lid, "name": "Not mine"})
	mcpWriteErr(t, h, fx.bobToken, "delete_list", map[string]any{"id": lid})
	mcpWriteErr(t, h, fx.bobToken, "remove_list_item", map[string]any{"id": lid, "drink_id": fx.drink1.ID})
	mcpWriteOK(t, h, fx.aliceToken, "remove_list_item", map[string]any{"id": lid, "drink_id": fx.drink1.ID})
	mcpWriteOK(t, h, fx.aliceToken, "delete_list", map[string]any{"id": lid})
	if rec := h.doWith(t, fx.aliceToken, http.MethodGet, "/api/v1/lists/"+lid, ""); rec.Code != http.StatusNotFound {
		t.Errorf("deleted list GET = %d, want 404", rec.Code)
	}

	// System lists are immutable.
	sys, err := h.server.DB.Client.List.Create().SetUserID(h.alice).SetName("Wishlist").SetIsSystem(true).SetVisibility("private").Save(ctx)
	if err != nil {
		t.Fatalf("system list: %v", err)
	}
	if msg := mcpWriteErr(t, h, fx.aliceToken, "update_list", map[string]any{"id": sys.ID, "name": "Renamed"}); !strings.Contains(msg, "invalid_request") {
		t.Errorf("system list update error = %q", msg)
	}
	mcpWriteErr(t, h, fx.aliceToken, "delete_list", map[string]any{"id": sys.ID})

	// Saved searches: create and delete, foreign delete fails.
	search := mcpWriteData(t, h, fx.aliceToken, "create_saved_search", map[string]any{"name": "Cola", "query": "cola"})
	sid, _ := search["id"].(string)
	if sid == "" {
		t.Fatalf("create_saved_search = %v", search)
	}
	mcpWriteErr(t, h, fx.bobToken, "delete_saved_search", map[string]any{"id": sid})
	mcpWriteOK(t, h, fx.aliceToken, "delete_saved_search", map[string]any{"id": sid})
	if rec := h.doWith(t, fx.aliceToken, http.MethodGet, "/api/v1/me/searches", ""); !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Errorf("saved search delete not visible: %s", rec.Body.String())
	}

	// Mix create.
	mix := mcpWriteData(t, h, fx.aliceToken, "create_mix", map[string]any{
		"name": "Half and half", "visibility": "public",
		"components": []map[string]any{
			{"drink_id": fx.drink1.ID, "parts": 1},
			{"drink_id": fx.drink2.ID, "parts": 1},
		},
	})
	if mix["id"] == nil || mix["name"] != "Half and half" {
		t.Errorf("create_mix = %v", mix)
	}
	mcpWriteErr(t, h, fx.aliceToken, "create_mix", map[string]any{"name": "Broken", "components": []map[string]any{{"drink_id": fx.drink1.ID}}})
}

func TestMCPWriteVenuesCatalogAndAccount(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h

	venue := mcpWriteData(t, h, fx.aliceToken, "create_venue", map[string]any{
		"name": "MCP Cafe", "kind": "cafe", "city": "Leeds", "country": "GB",
	})
	vid := int(venue["id"].(float64))
	if vid == 0 {
		t.Fatalf("create_venue = %v", venue)
	}
	mcpWriteOK(t, h, fx.aliceToken, "save_venue", map[string]any{"id": vid})
	mcpWriteOK(t, h, fx.aliceToken, "unsave_venue", map[string]any{"id": vid})

	shelf := mcpWriteData(t, h, fx.aliceToken, "add_venue_shelf_report", map[string]any{
		"id": vid, "drink_slug": fx.drink1.Slug, "price_cents": 150, "currency": "GBP", "note": "bottom shelf",
	})
	reportID, _ := shelf["report_id"].(string)
	if reportID == "" {
		t.Fatalf("shelf report missing report_id: %v", shelf)
	}
	mcpWriteErr(t, h, fx.aliceToken, "add_venue_shelf_report", map[string]any{
		"id": vid, "drink_slug": fx.drink1.Slug, "seen_at": time.Now().Add(48 * time.Hour).Format(time.RFC3339),
	})
	mcpWriteErr(t, h, fx.bobToken, "delete_venue_shelf_report", map[string]any{"id": vid, "report_id": reportID})
	mcpWriteOK(t, h, fx.aliceToken, "delete_venue_shelf_report", map[string]any{"id": vid, "report_id": reportID})

	img := base64.StdEncoding.EncodeToString(jpegBytes(t))
	vmedia := mcpWriteData(t, h, fx.aliceToken, "upload_venue_media", map[string]any{
		"id": vid, "kind": "photo", "label": "front", "image_base64": img, "filename": "v.jpg", "content_type": "image/jpeg",
	})
	mid, _ := vmedia["id"].(string)
	if mid == "" {
		t.Fatalf("upload_venue_media = %v", vmedia)
	}
	mcpWriteErr(t, h, fx.bobToken, "delete_venue_media", map[string]any{"id": mid})
	mcpWriteOK(t, h, fx.aliceToken, "delete_venue_media", map[string]any{"id": mid})

	// Catalog create, barcode and gallery.
	drink := mcpWriteData(t, h, fx.aliceToken, "create_drink", map[string]any{
		"name": "MCP Fizz", "brand": "Test", "container": "can", "volume_ml": 330,
	})
	slug, _ := drink["slug"].(string)
	if slug == "" {
		t.Fatalf("create_drink = %v", drink)
	}
	bc := mcpWriteData(t, h, fx.aliceToken, "contribute_barcode", map[string]any{
		"slug": slug, "gtin": "4006381333931", "symbology": "ean13",
	})
	if bc["gtin"] == nil || bc["created"] != true {
		t.Errorf("contribute_barcode = %v", bc)
	}
	mcpWriteErr(t, h, fx.aliceToken, "contribute_barcode", map[string]any{"slug": slug, "gtin": "123"})

	gimg := mcpWriteData(t, h, fx.aliceToken, "upload_drink_image", map[string]any{
		"slug": slug, "attribution": "test", "image_base64": img, "filename": "g.jpg", "content_type": "image/jpeg",
	})
	gid := int(gimg["id"].(float64))
	if gid == 0 {
		t.Fatalf("upload_drink_image = %v", gimg)
	}
	// Gallery moderation is admin-only.
	if msg := mcpWriteErr(t, h, fx.aliceToken, "set_drink_image_primary", map[string]any{"id": gid}); !strings.Contains(msg, "admin only") {
		t.Errorf("non-admin primary error = %q", msg)
	}
	mcpWriteErr(t, h, fx.aliceToken, "delete_drink_image", map[string]any{"id": gid})
	admin, err := h.server.DB.Client.User.Create().
		SetHandle("root").SetEmail("root@example.com").SetDisplayName("Root").
		SetRole("admin").SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(context.Background())
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	adminTok := h.tokenFor(t, admin.ID)
	if d := mcpWriteData(t, h, adminTok, "set_drink_image_primary", map[string]any{"id": gid}); d["is_primary"] != true {
		t.Errorf("admin primary = %v", d)
	}
	mcpWriteOK(t, h, adminTok, "delete_drink_image", map[string]any{"id": gid})

	// Account settings, avatar, favourite drink, alerts, devices, sessions.
	settings := mcpWriteData(t, h, fx.aliceToken, "update_settings", map[string]any{"display_name": "Alice New", "theme": "dark"})
	if settings["prefs"] == nil {
		t.Fatalf("update_settings = %v", settings)
	}
	prefs, _ := settings["prefs"].(map[string]any)
	if prefs["theme"] != "dark" {
		t.Errorf("settings prefs theme = %v", prefs["theme"])
	}
	profile, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_profile", map[string]any{})
	if isErr || profile["display_name"] != "Alice New" {
		t.Errorf("get_profile after settings = %v (%s)", profile, text)
	}
	mcpWriteErr(t, h, fx.aliceToken, "update_settings", map[string]any{"theme": "neon"})

	avatar := mcpWriteOK(t, h, fx.aliceToken, "set_avatar", map[string]any{
		"image_base64": img, "filename": "a.jpg", "content_type": "image/jpeg",
	})
	if avatar["avatar_url"] == nil {
		t.Errorf("set_avatar = %v", avatar)
	}
	mcpWriteOK(t, h, fx.aliceToken, "delete_avatar", map[string]any{})

	fav := mcpWriteOK(t, h, fx.aliceToken, "set_favourite_drink", map[string]any{"drink_id": fx.drink1.ID})
	if fav["favourite_drink"] == nil {
		t.Errorf("set_favourite_drink = %v", fav)
	}
	mcpWriteOK(t, h, fx.aliceToken, "clear_favourite_drink", map[string]any{})
	mcpWriteErr(t, h, fx.aliceToken, "set_favourite_drink", map[string]any{"drink_id": 99999})

	alerts := mcpWriteData(t, h, fx.aliceToken, "update_wishlist_alerts", map[string]any{"friend_checkins": true})
	if alerts["friend_checkins"] != true {
		t.Errorf("update_wishlist_alerts = %v", alerts)
	}

	devTok := strings.Repeat("a", 40)
	mcpWriteOK(t, h, fx.aliceToken, "register_push_device", map[string]any{"token": devTok, "platform": "android"})
	mcpWriteErr(t, h, fx.aliceToken, "register_push_device", map[string]any{"token": "short", "platform": "android"})
	mcpWriteOK(t, h, fx.aliceToken, "unregister_push_device", map[string]any{"token": devTok})
	mcpWriteErr(t, h, fx.aliceToken, "unregister_push_device", map[string]any{"token": devTok})

	mcpWriteOK(t, h, fx.aliceToken, "mark_notifications_read", map[string]any{})

	sess, err := h.server.Auth.CreateSession(context.Background(), h.alice, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	_ = sess
	sessions, err := h.server.Auth.ListSessions(context.Background(), h.alice)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("sessions: %v", err)
	}
	mcpWriteOK(t, h, fx.aliceToken, "revoke_session", map[string]any{"id": sessions[0].ID})
	mcpWriteOK(t, h, fx.aliceToken, "revoke_all_sessions", map[string]any{})
}

func TestMCPWriteAdminNotesAndAIGuards(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	ctx := context.Background()

	// Create a report to attach a note to.
	report := mcpWriteData(t, h, fx.aliceToken, "create_report", map[string]any{
		"entity": "checkin", "id": fx.bobPublic.ID, "reason": "spam",
	})
	reportID := int(report["id"].(float64))

	// Non-admins are refused admin tools even with write scope.
	if msg := mcpWriteErr(t, h, fx.aliceToken, "list_report_notes", map[string]any{"id": reportID}); !strings.Contains(msg, "admin only") {
		t.Errorf("non-admin list notes error = %q", msg)
	}
	if msg := mcpWriteErr(t, h, fx.aliceToken, "create_report_note", map[string]any{"id": reportID, "body": "nope"}); !strings.Contains(msg, "admin only") {
		t.Errorf("non-admin create note error = %q", msg)
	}
	mcpWriteErr(t, h, fx.aliceToken, "delete_admin_note", map[string]any{"id": 1})
	mcpWriteErr(t, h, fx.aliceToken, "create_ai_endpoint", map[string]any{
		"name": "x", "type": "openai", "base_url": "http://127.0.0.1", "model": "m",
	})

	admin, err := h.server.DB.Client.User.Create().
		SetHandle("root").SetEmail("root@example.com").SetDisplayName("Root").
		SetRole("admin").SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	adminTok := h.tokenFor(t, admin.ID)

	if sc := mcpWriteOK(t, h, adminTok, "list_report_notes", map[string]any{"id": reportID}); sc["data"] == nil {
		t.Errorf("admin list_report_notes = %v", sc)
	}
	note := mcpWriteData(t, h, adminTok, "create_report_note", map[string]any{"id": reportID, "body": "reviewed"})
	nid := note["id"]
	if nid == nil {
		t.Fatalf("create_report_note = %v", note)
	}
	mcpWriteErr(t, h, adminTok, "create_report_note", map[string]any{"id": reportID, "body": ""})
	mcpWriteOK(t, h, adminTok, "delete_admin_note", map[string]any{"id": nid})

	// AI draft writes still enforce validation and service availability without
	// any external call (the harness has no AI service configured).
	mcpWriteErr(t, h, fx.aliceToken, "create_ai_draft", map[string]any{"notes": "x"})
	mcpWriteErr(t, h, fx.aliceToken, "ai_draft_message", map[string]any{"id": "missing", "content": ""})
	mcpWriteErr(t, h, fx.aliceToken, "ai_draft_commit", map[string]any{"id": "missing"})

	// Admin AI endpoint list with nil AI service returns a tool error rather
	// than panicking or exposing configuration.
	if _, isErr, _ := mcpWriteCall(t, h, adminTok, "list_ai_endpoints", map[string]any{}); !isErr {
		t.Errorf("list_ai_endpoints with no AI service unexpectedly succeeded")
	}
	if _, isErr, _ := mcpWriteCall(t, h, adminTok, "toggle_ai_endpoint", map[string]any{"id": 1}); !isErr {
		t.Errorf("toggle_ai_endpoint with no AI service unexpectedly succeeded")
	}
}

func TestMCPWriteRejectsUnknownAndBadArguments(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	cases := []struct {
		name string
		tool string
		args any
	}{
		{"unknown field", "create_checkin", map[string]any{"drink_id": fx.drink1.ID, "bogus": true}},
		{"wrong type", "create_checkin", map[string]any{"drink_id": "one"}},
		{"missing required", "create_list", map[string]any{"visibility": "public"}},
		{"missing path id", "delete_checkin", map[string]any{}},
		{"non object args", "delete_checkin", []any{1, 2}},
		{"bad image base64", "set_avatar", map[string]any{"image_base64": "not-base64!"}},
		{"bad settings value", "update_settings", map[string]any{"theme": "neon"}},
		{"non admin notes", "list_report_notes", map[string]any{"id": 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, isErr, text := mcpWriteCall(t, h, fx.aliceToken, tc.tool, tc.args)
			if !isErr {
				t.Fatalf("%s unexpectedly succeeded", tc.name)
			}
			if strings.TrimSpace(text) == "" {
				t.Errorf("empty tool error text")
			}
		})
	}
}
