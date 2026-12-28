package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"sodapop/internal/audit"
	"sodapop/internal/catalog"
)

func auditRows(t *testing.T, h *harness, f audit.Filter) []audit.Record {
	t.Helper()
	rows, _, err := audit.New(h.server.DB, nil).Query(context.Background(), f)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	return rows
}

func TestAuditBusinessMutationAndAdminAPI(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	d, _, err := h.server.Catalog.CreateProvisional(ctx, h.alice, catalog.CreateInput{
		Name: "Audit Cola", Brand: "Test", Container: "can", VolumeML: 330,
	})
	if err != nil {
		t.Fatalf("drink: %v", err)
	}
	body := `{"drink_id":` + strconv.Itoa(d.ID) + `,"rating":4.0,"visibility":"public","note":"secret-free"}`
	rec := h.do(t, http.MethodPost, "/api/v1/checkins", body, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create checkin: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}

	rows := auditRows(t, h, audit.Filter{Action: "checkin.create"})
	if len(rows) != 1 {
		t.Fatalf("audit rows for checkin.create = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ActorID != h.alice || row.ActorUsername != "alice" {
		t.Errorf("actor = %q/%q, want alice", row.ActorID, row.ActorUsername)
	}
	if row.AuthMethod != "bearer" {
		t.Errorf("auth_method = %q, want bearer", row.AuthMethod)
	}
	if row.IP != "192.0.2.1" {
		t.Errorf("ip = %q, want 192.0.2.1", row.IP)
	}
	if row.EntityType != "checkin" || row.EntityID != created.Data.ID {
		t.Errorf("entity = %s/%s, want checkin/%s", row.EntityType, row.EntityID, created.Data.ID)
	}
	if !strings.Contains(row.Summary, "alice") || !strings.Contains(row.Summary, created.Data.ID) {
		t.Errorf("summary = %q, want actor and check-in id", row.Summary)
	}
	var meta map[string]any
	if err := json.Unmarshal(row.Metadata, &meta); err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta["drink_id"] != float64(d.ID) {
		t.Errorf("metadata drink_id = %v, want %d", meta["drink_id"], d.ID)
	}
	if row.Outcome != "success" || row.HTTPStatus != http.StatusCreated {
		t.Errorf("outcome/status = %s/%d, want success/201", row.Outcome, row.HTTPStatus)
	}

	// Admin query API: non-admin gets 404, anonymous 401, admin sees filters.
	if rec := h.do(t, http.MethodGet, "/api/v1/admin/audit", "", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("anon admin audit = %d, want 401", rec.Code)
	}
	if rec := h.do(t, http.MethodGet, "/api/v1/admin/audit", "", true); rec.Code != http.StatusNotFound {
		t.Errorf("member admin audit = %d, want 404", rec.Code)
	}
	admin, err := h.server.DB.Client.User.Create().
		SetHandle("root").SetEmail("root@example.com").SetDisplayName("Root").
		SetRole("admin").SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	adminTok, _, err := h.server.Auth.CreateAPIToken(ctx, admin.ID, "admin", []string{"read", "write", "feed"})
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}
	r2 := h.doToken(t, http.MethodGet, "/api/v1/admin/audit?action=checkin.create&entity_type=checkin&actor=alice&ip=192.0.2.1&limit=10", adminTok)
	if r2.Code != http.StatusOK {
		t.Fatalf("admin audit = %d %s", r2.Code, r2.Body.String())
	}
	var page struct {
		Data []audit.Record `json:"data"`
		Meta struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(r2.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if len(page.Data) != 1 || page.Meta.Total != 1 {
		t.Fatalf("filtered page = %d rows total %d, want 1", len(page.Data), page.Meta.Total)
	}
	if page.Data[0].Action != "checkin.create" {
		t.Errorf("action = %q", page.Data[0].Action)
	}
	// A filter that matches nothing returns an empty page.
	r3 := h.doToken(t, http.MethodGet, "/api/v1/admin/audit?action=does.not.exist", adminTok)
	if r3.Code != http.StatusOK || !strings.Contains(r3.Body.String(), `"data":[]`) {
		t.Errorf("empty filter: %d %s", r3.Code, r3.Body.String())
	}
}

func TestAuditLoginSuccessFailureAndTokenRedaction(t *testing.T) {
	h := newHarness(t)
	h.server.Cfg.PasswordFallback = true
	ctx := context.Background()
	hash, err := h.server.Auth.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := h.server.DB.Client.User.Create().
		SetHandle("carol").SetEmail("carol@example.com").SetDisplayName("Carol").
		SetPasswordHash(hash).SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx); err != nil {
		t.Fatalf("carol: %v", err)
	}

	bad := h.do(t, http.MethodPost, "/api/v1/auth/token", `{"login":"carol","password":"wrong-password"}`, false)
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("bad login: %d", bad.Code)
	}
	fails := auditRows(t, h, audit.Filter{Action: "auth.login.failure"})
	if len(fails) != 1 {
		t.Fatalf("login failure rows = %d, want 1", len(fails))
	}
	if fails[0].ActorUsername != "carol" || fails[0].Outcome != "failure" {
		t.Errorf("failure row = %+v", fails[0])
	}
	if strings.Contains(fails[0].Summary+string(fails[0].Metadata), "wrong-password") {
		t.Errorf("password leaked into audit: %+v", fails[0])
	}

	good := h.do(t, http.MethodPost, "/api/v1/auth/token", `{"login":"carol","password":"correct-horse-battery"}`, false)
	if good.Code != http.StatusOK {
		t.Fatalf("good login: %d %s", good.Code, good.Body.String())
	}
	var payload struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(good.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	rows := auditRows(t, h, audit.Filter{})
	var success, tokenCreate bool
	for _, row := range rows {
		blob := row.Summary + string(row.Metadata)
		if strings.Contains(blob, payload.Data.Token) {
			t.Errorf("plaintext token leaked into audit row %s: %s", row.Action, blob)
		}
		if strings.Contains(blob, "correct-horse-battery") {
			t.Errorf("password leaked into audit row %s", row.Action)
		}
		switch row.Action {
		case "auth.login.success":
			success = true
			if row.ActorUsername != "carol" {
				t.Errorf("login success actor = %q", row.ActorUsername)
			}
		case "auth.token.create":
			tokenCreate = true
		}
	}
	if !success || !tokenCreate {
		t.Errorf("expected auth.login.success and auth.token.create, got success=%v token=%v", success, tokenCreate)
	}
}

func TestAuditMetadataRedaction(t *testing.T) {
	h := newHarness(t)
	w := audit.New(h.server.DB, nil)
	w.Record(context.Background(), audit.Entry{
		Action: "test.redaction", EntityType: "test", EntityID: "1",
		Summary: "redaction check",
		Metadata: map[string]any{
			"password":      "hunter2",
			"api_token":     "sd_plaintext_token",
			"authorization": "Bearer abc.def.ghi",
			"cookie":        "sd_session=secret",
			"nested": map[string]any{
				"fcm_service_account": `{"private_key":"-----BEGIN"}`,
				"safe":                "visible",
			},
		},
	})
	rows := auditRows(t, h, audit.Filter{Action: "test.redaction"})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	meta := string(rows[0].Metadata)
	for _, secret := range []string{"hunter2", "sd_plaintext_token", "abc.def.ghi", "sd_session=secret", "BEGIN"} {
		if strings.Contains(meta, secret) {
			t.Errorf("secret %q leaked into metadata: %s", secret, meta)
		}
	}
	if !strings.Contains(meta, "[redacted]") || !strings.Contains(meta, "visible") {
		t.Errorf("metadata missing redaction marker or safe value: %s", meta)
	}
}

func TestAuditMCPWriteIsRecorded(t *testing.T) {
	fx := newMCPTestFixture(t)
	h := fx.h
	sc := mcpWriteOK(t, h, h.token, "create_checkin", map[string]any{"drink_id": fx.drink1.ID, "rating": 4.0})
	if sc == nil {
		t.Fatal("mcp create_checkin returned nothing")
	}
	rows := auditRows(t, h, audit.Filter{Action: "checkin.create"})
	if len(rows) != 1 {
		t.Fatalf("mcp checkin.create rows = %d, want 1", len(rows))
	}
	if rows[0].ActorUsername != "alice" || rows[0].AuthMethod != "bearer" {
		t.Errorf("mcp audit actor = %q method = %q", rows[0].ActorUsername, rows[0].AuthMethod)
	}
}

func (h *harness) doToken(t *testing.T, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}
