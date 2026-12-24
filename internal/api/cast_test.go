package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sodapop/ent/checkin"
)

func issueCastLink(t *testing.T, h *harness, token, mediaID string) (string, string) {
	t.Helper()
	rec := h.doWith(t, token, http.MethodPost, "/api/v1/cast/links", `{"media_id":"`+mediaID+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("issue cast link: got %d, body %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data struct {
			Token string `json:"token"`
			Path  string `json:"path"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode link: %v", err)
	}
	if payload.Data.Token == "" || payload.Data.Path != "/api/v1/cast/media/"+payload.Data.Token {
		t.Fatalf("unexpected link payload: %s", rec.Body.String())
	}
	return payload.Data.Token, payload.Data.Path
}

func TestCastLinkRequiresAuthAndVisibility(t *testing.T) {
	h := newHarness(t)
	drink := newDrink(t, h, "Cast Cola", "cast-cola", nil)
	media := storeCheckinPhoto(t, h, h.alice)
	mediaCheckin(t, h, h.alice, drink.ID, media.ID, "private", false)

	if rec := h.do(t, http.MethodPost, "/api/v1/cast/links", `{"media_id":"`+media.ID+`"}`, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous issue: got %d, want 401", rec.Code)
	}
	if rec := h.do(t, http.MethodPost, "/api/v1/cast/links", `{}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing media_id: got %d, want 400", rec.Code)
	}
	carol := newAPIUser(t, h, "carol")
	if rec := h.doWith(t, h.tokenFor(t, carol), http.MethodPost, "/api/v1/cast/links", `{"media_id":"`+media.ID+`"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger issue: got %d, want 404", rec.Code)
	}
}

func TestCastMediaStreamsWithRangeAndNoStore(t *testing.T) {
	h := newHarness(t)
	drink := newDrink(t, h, "Cast Stream", "cast-stream", nil)
	media := storeCheckinPhoto(t, h, h.alice)
	mediaCheckin(t, h, h.alice, drink.ID, media.ID, "public", false)

	_, path := issueCastLink(t, h, h.token, media.ID)

	rec := h.do(t, http.MethodGet, path, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("public token fetch: got %d, body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("content-type = %q, want image/jpeg", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("cache-control = %q, want no-store", cc)
	}

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Range", "bytes=0-99")
	rangeRec := httptest.NewRecorder()
	h.mux.ServeHTTP(rangeRec, req)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("range fetch: got %d, want 206", rangeRec.Code)
	}
	if got := rangeRec.Header().Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-99/") {
		t.Errorf("content-range = %q", got)
	}
	if rangeRec.Body.Len() != 100 {
		t.Errorf("range body length = %d, want 100", rangeRec.Body.Len())
	}
}

func TestCastMediaRevokedWhenVisibilityChanges(t *testing.T) {
	h := newHarness(t)
	drink := newDrink(t, h, "Cast Revoke", "cast-revoke", nil)
	media := storeCheckinPhoto(t, h, h.alice)
	row := mediaCheckin(t, h, h.alice, drink.ID, media.ID, "public", false)

	_, path := issueCastLink(t, h, h.tokenFor(t, h.bob), media.ID)
	if rec := h.do(t, http.MethodGet, path, "", false); rec.Code != http.StatusOK {
		t.Fatalf("before revoke: got %d", rec.Code)
	}

	if err := row.Update().SetVisibility(checkin.VisibilityPrivate).Exec(context.Background()); err != nil {
		t.Fatalf("hide checkin: %v", err)
	}
	rec := h.do(t, http.MethodGet, path, "", false)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("after revoke: got %d, want 404", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("revoked cache-control = %q, want no-store", cc)
	}
}

func TestCastMediaExpiresAndUnknownToken(t *testing.T) {
	h := newHarness(t)
	drink := newDrink(t, h, "Cast Expiry", "cast-expiry", nil)
	media := storeCheckinPhoto(t, h, h.alice)
	mediaCheckin(t, h, h.alice, drink.ID, media.ID, "public", false)

	_, path := issueCastLink(t, h, h.token, media.ID)
	if rec := h.do(t, http.MethodGet, path, "", false); rec.Code != http.StatusOK {
		t.Fatalf("fresh link: got %d", rec.Code)
	}

	store := h.server.castStore()
	expired := store.now().Add(store.ttl + time.Second)
	store.now = func() time.Time { return expired }
	rec := h.do(t, http.MethodGet, path, "", false)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expired link: got %d, want 404", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("expired cache-control = %q, want no-store", cc)
	}

	unknown := h.do(t, http.MethodGet, "/api/v1/cast/media/not-a-real-token", "", false)
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown token: got %d, want 404", unknown.Code)
	}
}
