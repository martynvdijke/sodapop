package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sodapop/ent"
	"sodapop/ent/checkin"
	"sodapop/internal/checkins"
)

type mcpTestFixture struct {
	h          *harness
	aliceToken string
	bobToken   string
	drink1     *ent.Drink
	drink2     *ent.Drink
	c1         *ent.Checkin // alice public, rating 18, 2026-01-03
	c2         *ent.Checkin // alice private, rating 6, 2026-01-02
	c3         *ent.Checkin // alice friends, rating 12, 2026-01-01
	bobSecret  *ent.Checkin // bob private, 2026-01-04
	bobPublic  *ent.Checkin // bob public, 2026-01-05
	venueID    int
}

func newMCPTestFixture(t *testing.T) *mcpTestFixture {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	drink1 := newDrink(t, h, "Cola Classic", "cola-classic", nil)
	drink2 := newDrink(t, h, "Lemon Fizz", "lemon-fizz", nil)

	seed := func(userID string, drink *ent.Drink, rating int, visibility, createdAt, note string) *ent.Checkin {
		t.Helper()
		row, err := h.server.DB.Client.Checkin.Create().
			SetUserID(userID).
			SetDrinkID(drink.ID).
			SetRating(rating).
			SetVisibility(checkin.Visibility(visibility)).
			SetCreatedAt(createdAt).
			SetNote(note).
			Save(ctx)
		if err != nil {
			t.Fatalf("seed checkin: %v", err)
		}
		return row
	}

	c1 := seed(h.alice, drink1, 18, "public", "2026-01-03T00:00:00Z", "Crisp public note")
	c2 := seed(h.alice, drink1, 6, "private", "2026-01-02T00:00:00Z", "Private note")
	c3 := seed(h.alice, drink2, 12, "friends", "2026-01-01T00:00:00Z", "Friends note")
	bobSecret := seed(h.bob, drink1, 20, "private", "2026-01-04T00:00:00Z", "Bob private secret")
	bobPublic := seed(h.bob, drink2, 15, "public", "2026-01-05T00:00:00Z", "Bob public note")

	venue, err := h.server.DB.Client.Venue.Create().
		SetName("Cafe Cola").
		SetSlug("cafe-cola").
		SetKind("cafe").
		SetCity("Leeds").
		SetCountry("GB").
		Save(ctx)
	if err != nil {
		t.Fatalf("venue: %v", err)
	}

	return &mcpTestFixture{
		h:          h,
		aliceToken: h.token,
		bobToken:   h.tokenFor(t, h.bob),
		drink1:     drink1,
		drink2:     drink2,
		c1:         c1,
		c2:         c2,
		c3:         c3,
		bobSecret:  bobSecret,
		bobPublic:  bobPublic,
		venueID:    venue.ID,
	}
}

func mcpRequest(t *testing.T, h *harness, method, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

type mcpTestEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func mcpDecodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) mcpTestEnvelope {
	t.Helper()
	var env mcpTestEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON-RPC envelope (%q): %v", rec.Body.String(), err)
	}
	return env
}

func mcpPost(t *testing.T, h *harness, token string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return mcpRequest(t, h, http.MethodPost, token, string(b))
}

func mcpCallTool(t *testing.T, h *harness, token, name string, args any) (map[string]any, bool, string) {
	t.Helper()
	rec := mcpPost(t, h, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("tool %s: status %d body %s", name, rec.Code, rec.Body.String())
	}
	env := mcpDecodeEnvelope(t, rec)
	if env.Error != nil {
		t.Fatalf("tool %s: unexpected RPC error %+v", name, env.Error)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("tool %s: invalid result: %v (%s)", name, err, string(env.Result))
	}
	text := ""
	if len(result.Content) > 0 {
		text = result.Content[0].Text
	}
	return result.StructuredContent, result.IsError, text
}

func mcpItems(t *testing.T, v any) []map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %T", v)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("expected object item, got %T", raw)
		}
		out = append(out, m)
	}
	return out
}

func TestMCPAuthMethodsAndEnvToken(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h

	// Non-POST is rejected before auth, with JSON and Allow: POST.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		rec := mcpRequest(t, h, method, "", "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s: got %d, want 405", method, rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "POST" {
			t.Errorf("%s: Allow = %q, want POST", method, got)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%s: content-type = %q", method, ct)
		}
		env := mcpDecodeEnvelope(t, rec)
		if env.Error == nil || env.Error.Code != -32600 {
			t.Errorf("%s: error = %+v", method, env.Error)
		}
	}

	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, tc := range []struct {
		name, auth string
	}{
		{"missing", ""},
		{"not bearer", "Basic abc"},
		{"empty bearer", "Bearer "},
		{"unknown token", "Bearer sd_doesnotexist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(ping))
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			h.mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("got %d, want 401 (%s)", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("WWW-Authenticate = %q, want Bearer", got)
			}
			env := mcpDecodeEnvelope(t, rec)
			if env.Error == nil || env.Error.Code != -32001 {
				t.Errorf("error = %+v", env.Error)
			}
		})
	}

	// Cookie sessions are not accepted; MCP is bearer-token only.
	sess, err := h.server.Auth.CreateSession(context.Background(), h.alice, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(ping))
	req.AddCookie(&http.Cookie{Name: "sd_session", Value: sess.Token})
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-only request: got %d, want 401", rec.Code)
	}

	// A valid token without the read scope is refused with 403.
	feedOnly, _, err := h.server.Auth.CreateAPIToken(context.Background(), h.alice, "feed only", []string{"feed"})
	if err != nil {
		t.Fatalf("feed token: %v", err)
	}
	rec = mcpRequest(t, h, http.MethodPost, feedOnly, ping)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("feed-only token: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// Deployment fallback token: non-empty only, maps to the oldest active admin.
	admin, err := h.server.DB.Client.User.Create().
		SetHandle("operator").SetEmail("operator@example.com").SetDisplayName("Operator").
		SetRole("admin").SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(context.Background())
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	t.Setenv("SODAPOP_MCP_TOKEN", "deploy-secret-token")
	structured, isErr, _ := mcpCallTool(t, h, "deploy-secret-token", "get_profile", map[string]any{})
	if isErr {
		t.Fatalf("env token profile errored")
	}
	if structured["handle"] != admin.Handle {
		t.Fatalf("env token resolved to %v, want admin %s", structured["handle"], admin.Handle)
	}
	rec = mcpRequest(t, h, http.MethodPost, "wrong-deploy-token", ping)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong env token: got %d, want 401", rec.Code)
	}
	// A personal token still works while the env token is configured.
	rec = mcpRequest(t, h, http.MethodPost, fx.aliceToken, ping)
	if rec.Code != http.StatusOK {
		t.Fatalf("personal token with env set: got %d", rec.Code)
	}
	// An empty env value must never authenticate.
	t.Setenv("SODAPOP_MCP_TOKEN", "")
	req = httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(ping))
	req.Header.Set("Authorization", "Bearer ")
	rec = httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty env token: got %d, want 401", rec.Code)
	}
}

func TestMCPLifecycleAndMalformedRequests(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h

	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"} {
		rec := mcpRequest(t, h, http.MethodPost, fx.aliceToken,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("initialize %s: got %d: %s", version, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("MCP-Protocol-Version"); got != version {
			t.Errorf("initialize %s: MCP-Protocol-Version = %q", version, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("Content-Type = %q", ct)
		}
		env := mcpDecodeEnvelope(t, rec)
		if env.Error != nil {
			t.Fatalf("initialize %s: RPC error %+v", version, env.Error)
		}
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools struct {
					ListChanged bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(env.Result, &init); err != nil {
			t.Fatalf("decode initialize: %v", err)
		}
		if init.ProtocolVersion != version || init.ServerInfo.Name != "sodapop" || init.ServerInfo.Version != "1.0.0" {
			t.Errorf("initialize %s = %+v", version, init)
		}
		if init.Capabilities.Tools.ListChanged {
			t.Errorf("tools.listChanged must be false")
		}
		if strings.TrimSpace(init.Instructions) == "" {
			t.Errorf("instructions must not be empty")
		}
	}

	// Unknown protocol falls back to the latest legacy revision.
	rec := mcpRequest(t, h, http.MethodPost, fx.aliceToken,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`)
	if got := rec.Header().Get("MCP-Protocol-Version"); got != "2025-11-25" {
		t.Errorf("fallback protocol = %q, want 2025-11-25", got)
	}

	// initialized notification is accepted with 202 and no body.
	rec = mcpRequest(t, h, http.MethodPost, fx.aliceToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notifications/initialized: got %d, want 202", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("notification body = %q, want empty", rec.Body.String())
	}

	// ping
	rec = mcpRequest(t, h, http.MethodPost, fx.aliceToken, `{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	env := mcpDecodeEnvelope(t, rec)
	if env.Error != nil || string(env.ID) != `"p1"` || strings.TrimSpace(string(env.Result)) != `{}` {
		t.Errorf("ping response = %s", rec.Body.String())
	}

	// tools/list
	rec = mcpRequest(t, h, http.MethodPost, fx.aliceToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	env = mcpDecodeEnvelope(t, rec)
	var list struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(env.Result, &list); err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	readTools := map[string]bool{
		"get_profile": true, "get_stats": true, "list_checkins": true,
		"get_checkin": true, "get_feed": true, "search_venues": true,
	}
	writeTools := map[string]bool{
		"create_checkin": true, "update_checkin": true, "delete_checkin": true,
		"create_comment": true, "create_report": true, "create_list": true,
		"create_mix": true, "create_venue": true, "create_drink": true,
		"update_settings": true, "set_avatar": true, "create_saved_search": true,
		"follow_user": true, "block_user": true, "register_push_device": true,
	}
	forbidden := map[string]bool{
		"delete_account": true, "change_password": true, "create_api_token": true,
		"delete_api_token": true, "test_push": true, "admin_backup": true,
	}
	wantCount := len(mcpToolDefinitions())
	if len(list.Tools) != wantCount {
		t.Fatalf("tools count = %d, want %d", len(list.Tools), wantCount)
	}
	seenWrite := map[string]bool{}
	for _, tool := range list.Tools {
		name, _ := tool["name"].(string)
		if readTools[name] {
			ann, _ := tool["annotations"].(map[string]any)
			if ann["readOnlyHint"] != true {
				t.Errorf("%s missing readOnlyHint", name)
			}
		} else if writeTools[name] {
			seenWrite[name] = true
			ann, _ := tool["annotations"].(map[string]any)
			if ann["readOnlyHint"] != false {
				t.Errorf("%s readOnlyHint = %v, want false", name, ann["readOnlyHint"])
			}
		}
		if forbidden[name] {
			t.Errorf("forbidden tool exposed: %q", name)
		}
		schema, _ := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" {
			t.Errorf("%s schema type = %v", name, schema["type"])
		}
	}
	for name := range writeTools {
		if !seenWrite[name] {
			t.Errorf("missing write tool %q", name)
		}
	}
	// Read tools remain callable alongside the new write tools.
	if _, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_profile", map[string]any{}); isErr {
		t.Fatalf("get_profile after write-tool listing: %s", text)
	}

	// Malformed requests.
	for _, tc := range []struct {
		name   string
		body   string
		status int
		code   int
	}{
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, http.StatusBadRequest, -32600},
		{"invalid json", `{`, http.StatusBadRequest, -32700},
		{"wrong jsonrpc", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, http.StatusBadRequest, -32600},
		{"missing method", `{"jsonrpc":"2.0","id":1}`, http.StatusBadRequest, -32600},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"nope/nope"}`, http.StatusOK, -32601},
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delete_all","arguments":{}}}`, http.StatusOK, -32602},
		{"missing tool name", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`, http.StatusOK, -32602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := mcpRequest(t, h, http.MethodPost, fx.aliceToken, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			env := mcpDecodeEnvelope(t, rec)
			if env.Error == nil || env.Error.Code != tc.code {
				t.Fatalf("error = %+v, want code %d", env.Error, tc.code)
			}
		})
	}

	// Body larger than 4 MiB is rejected with 413.
	big := strings.Repeat(" ", mcpMaxRequestBody+1)
	rec = mcpRequest(t, h, http.MethodPost, fx.aliceToken, big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body: got %d, want 413", rec.Code)
	}
	env = mcpDecodeEnvelope(t, rec)
	if env.Error == nil || env.Error.Code != -32600 {
		t.Errorf("oversize error = %+v", env.Error)
	}
}

func TestMCPToolsAndFilters(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h

	// get_profile: own public profile only, never email/password/token.
	profile, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_profile", map[string]any{})
	if isErr {
		t.Fatalf("get_profile errored: %s", text)
	}
	if profile["handle"] != "alice" || profile["display_name"] != "Alice" {
		t.Errorf("profile = %v", profile)
	}
	for _, sheet := range []string{text, mustJSON(t, profile)} {
		for _, secret := range []string{"alice@example.com", "bob@example.com", "password_hash", fx.aliceToken} {
			if strings.Contains(sheet, secret) {
				t.Errorf("profile leaks %q", secret)
			}
		}
	}

	// get_stats: only alice's check-ins count.
	stats, isErr, _ := mcpCallTool(t, h, fx.aliceToken, "get_stats", map[string]any{})
	if isErr {
		t.Fatalf("get_stats errored")
	}
	if mcpNum(stats["checkins"]) != 3 || mcpNum(stats["unique_drinks"]) != 2 {
		t.Errorf("stats = %v, want checkins 3 unique_drinks 2", stats)
	}

	// Default list_checkins: newest first, owner only.
	list, isErr, text := mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{})
	if isErr {
		t.Fatalf("list_checkins errored: %s", text)
	}
	items := mcpItems(t, list["items"])
	if len(items) != 3 {
		t.Fatalf("list_checkins len = %d, want 3", len(items))
	}
	for i, want := range []string{fx.c1.ID, fx.c2.ID, fx.c3.ID} {
		if items[i]["id"] != want {
			t.Errorf("item %d id = %v, want %s", i, items[i]["id"], want)
		}
		if items[i]["user_id"] != h.alice {
			t.Errorf("item %d user_id = %v, want alice", i, items[i]["user_id"])
		}
	}
	if strings.Contains(text, "Bob private secret") || strings.Contains(text, "Bob public note") {
		t.Errorf("list_checkins leaked another user's check-in")
	}

	// Visibility filter.
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"visibility": "private"})
	if got := mcpItems(t, list["items"]); len(got) != 1 || got[0]["id"] != fx.c2.ID {
		t.Errorf("private filter = %v", got)
	}

	// Rating filters.
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"rating_min": 12})
	if got := mcpItems(t, list["items"]); len(got) != 2 || got[0]["id"] != fx.c1.ID || got[1]["id"] != fx.c3.ID {
		t.Errorf("rating_min filter = %v", got)
	}
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"rating_min": 10, "rating_max": 15})
	if got := mcpItems(t, list["items"]); len(got) != 1 || got[0]["id"] != fx.c3.ID {
		t.Errorf("rating range filter = %v", got)
	}

	// Date range (to is inclusive for YYYY-MM-DD).
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"from": "2026-01-02", "to": "2026-01-02"})
	if got := mcpItems(t, list["items"]); len(got) != 1 || got[0]["id"] != fx.c2.ID {
		t.Errorf("date filter = %v", got)
	}

	// Sort and paging.
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"sort": "rating_high"})
	if got := mcpItems(t, list["items"]); len(got) != 3 || got[0]["id"] != fx.c1.ID {
		t.Errorf("rating_high sort = %v", got)
	}
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"limit": 2})
	items = mcpItems(t, list["items"])
	meta, _ := list["meta"].(map[string]any)
	if len(items) != 2 || meta["has_next"] != true || meta["next_before"] == nil {
		t.Errorf("paged list = %v meta %v", items, meta)
	}
	nextCursor, _ := meta["next_before"].(string)
	list, _, _ = mcpCallTool(t, h, fx.aliceToken, "list_checkins", map[string]any{"limit": 999, "before": nextCursor})
	items = mcpItems(t, list["items"])
	if len(items) != 1 || items[0]["id"] != fx.c3.ID {
		t.Errorf("next page = %v", items)
	}

	// get_checkin own row includes the structured detail.
	detail, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_checkin", map[string]any{"id": fx.c1.ID})
	if isErr {
		t.Fatalf("get_checkin errored: %s", text)
	}
	if detail["id"] != fx.c1.ID || mcpNum(detail["rating"]) != 18 || detail["note"] != "Crisp public note" {
		t.Errorf("get_checkin = %v", detail)
	}
	if !json.Valid([]byte(text)) {
		t.Errorf("text content is not JSON: %q", text)
	}

	// A private check-in owned by another user is not found and does not leak.
	secret, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_checkin", map[string]any{"id": fx.bobSecret.ID})
	if !isErr {
		t.Fatalf("bob private checkin unexpectedly readable: %v", secret)
	}
	if strings.Contains(text, "Bob private secret") {
		t.Errorf("error leaks private note: %s", text)
	}
	// Bob cannot read alice's private row either.
	_, isErr, _ = mcpCallTool(t, h, fx.bobToken, "get_checkin", map[string]any{"id": fx.c2.ID})
	if !isErr {
		t.Errorf("bob read alice's private checkin")
	}
	// Bob's own listing is scoped to bob only.
	bobList, _, _ := mcpCallTool(t, h, fx.bobToken, "list_checkins", map[string]any{})
	bobItems := mcpItems(t, bobList["items"])
	if len(bobItems) != 2 {
		t.Fatalf("bob list len = %d, want 2", len(bobItems))
	}
	for _, it := range bobItems {
		if it["user_id"] != h.bob {
			t.Errorf("bob list leaked user_id %v", it["user_id"])
		}
	}

	// Feed: alice sees her own rows; after following bob she sees bob's public
	// row but never bob's private one.
	feed, isErr, text := mcpCallTool(t, h, fx.aliceToken, "get_feed", map[string]any{})
	if isErr {
		t.Fatalf("get_feed errored: %s", text)
	}
	feedItems := mcpItems(t, feed["items"])
	if len(feedItems) != 3 {
		t.Fatalf("feed len = %d, want 3", len(feedItems))
	}
	for _, it := range feedItems {
		if it["user_id"] != h.alice {
			t.Errorf("feed leaked user %v before follow", it["user_id"])
		}
	}
	if err := h.server.Social.Follow(context.Background(), h.alice, "bob"); err != nil {
		t.Fatalf("follow bob: %v", err)
	}
	feed, _, text = mcpCallTool(t, h, fx.aliceToken, "get_feed", map[string]any{})
	if strings.Contains(text, "Bob private secret") {
		t.Errorf("feed leaked bob private checkin")
	}
	if !strings.Contains(text, "Bob public note") {
		t.Errorf("feed did not include followed bob's public checkin: %s", text)
	}
	feed, _, _ = mcpCallTool(t, h, fx.aliceToken, "get_feed", map[string]any{"tab": "following"})
	if len(mcpItems(t, feed["items"])) != 4 {
		t.Errorf("following feed = %v", feed["items"])
	}

	// Venue search.
	venues, isErr, text := mcpCallTool(t, h, fx.aliceToken, "search_venues", map[string]any{"q": "cola"})
	if isErr {
		t.Fatalf("search_venues errored: %s", text)
	}
	venueRows := mcpItems(t, venues["venues"])
	if len(venueRows) != 1 || venueRows[0]["name"] != "Cafe Cola" {
		t.Errorf("venue search = %v", venueRows)
	}
	venues, _, _ = mcpCallTool(t, h, fx.aliceToken, "search_venues", map[string]any{"q": "zzzzzz"})
	if len(mcpItems(t, venues["venues"])) != 0 {
		t.Errorf("empty venue search = %v", venues)
	}
	// Limits above the cap are clamped, not rejected.
	venues, isErr, _ = mcpCallTool(t, h, fx.aliceToken, "search_venues", map[string]any{"q": "cola", "limit": 9999})
	if isErr || len(mcpItems(t, venues["venues"])) != 1 {
		t.Errorf("clamped venue search = %v err=%v", venues, isErr)
	}
}

func TestMCPInvalidArgumentsAreToolErrors(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h

	cases := []struct {
		name string
		tool string
		args any
	}{
		{"unknown field", "list_checkins", map[string]any{"bogus": true}},
		{"wrong type", "list_checkins", map[string]any{"limit": "ten"}},
		{"rating too high", "list_checkins", map[string]any{"rating_min": 21}},
		{"rating inverted", "list_checkins", map[string]any{"rating_min": 15, "rating_max": 5}},
		{"bad visibility", "list_checkins", map[string]any{"visibility": "world"}},
		{"bad sort", "list_checkins", map[string]any{"sort": "random"}},
		{"bad date", "list_checkins", map[string]any{"from": "yesterday"}},
		{"missing id", "get_checkin", map[string]any{}},
		{"blank id", "get_checkin", map[string]any{"id": "   "}},
		{"missing checkin", "get_checkin", map[string]any{"id": "does-not-exist"}},
		{"bad feed tab", "get_feed", map[string]any{"tab": "everyone"}},
		{"feed wrong type", "get_feed", map[string]any{"limit": 2.5}},
		{"missing q", "search_venues", map[string]any{}},
		{"short q", "search_venues", map[string]any{"q": "a"}},
		{"venue unknown field", "search_venues", map[string]any{"q": "cola", "city": "Leeds"}},
		{"extra profile arg", "get_profile", map[string]any{"handle": "bob"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			structured, isErr, text := mcpCallTool(t, h, fx.aliceToken, tc.tool, tc.args)
			if !isErr {
				t.Fatalf("%s %s unexpectedly succeeded: %v", tc.tool, tc.name, structured)
			}
			if strings.TrimSpace(text) == "" {
				t.Errorf("tool error has empty text")
			}
			if structured != nil {
				t.Errorf("tool error returned structuredContent: %v", structured)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func mcpNum(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return -1
}

// Compile-time reminder that the fixture uses the real check-in service types
// through the harness; kept here so imports stay honest if helpers move.
var _ = checkins.ErrNotFound
