package api

import (
	"context"
	"net/http"
	"testing"

	"sodapop/ent/checkin"
	"sodapop/ent/drink"
)

func TestFeedTabFollowingLimitsToFollowedPeople(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	friend := apiFriend(t, h, "friend")
	carol, err := h.server.DB.Client.User.Create().
		SetHandle("carol").SetEmail("carol@example.com").SetDisplayName("Carol").
		SetEmailVerifiedAt("2026-01-01T00:00:00Z").Save(ctx)
	if err != nil {
		t.Fatalf("carol: %v", err)
	}
	if err := h.server.Social.Follow(ctx, h.alice, "carol"); err != nil {
		t.Fatalf("follow carol: %v", err)
	}
	d, err := h.server.DB.Client.Drink.Create().
		SetName("Cola Classic").SetSlug("cola-classic").SetStatus(drink.StatusActive).Save(ctx)
	if err != nil {
		t.Fatalf("drink: %v", err)
	}
	for i, userID := range []string{friend.ID, carol.ID} {
		if _, err := h.server.DB.Client.Checkin.Create().
			SetUserID(userID).SetDrinkID(d.ID).SetVisibility(checkin.VisibilityPublic).
			SetCreatedAt([]string{"2026-01-02T00:00:00Z", "2026-01-01T00:00:00Z"}[i]).Save(ctx); err != nil {
			t.Fatalf("checkin %d: %v", i, err)
		}
	}

	all := h.do(t, http.MethodGet, "/api/v1/feed", "", true)
	if all.Code != http.StatusOK {
		t.Fatalf("default feed status = %d, body %s", all.Code, all.Body.String())
	}
	handles := map[string]bool{}
	for _, raw := range dataList(t, all) {
		row, _ := raw.(map[string]any)
		handle, _ := row["handle"].(string)
		handles[handle] = true
	}
	if !handles["friend"] || !handles["carol"] {
		t.Fatalf("default feed handles = %v, want friend and carol", handles)
	}

	following := h.do(t, http.MethodGet, "/api/v1/feed?tab=following", "", true)
	if following.Code != http.StatusOK {
		t.Fatalf("following feed status = %d, body %s", following.Code, following.Body.String())
	}
	only := dataList(t, following)
	if len(only) != 1 {
		t.Fatalf("following feed = %+v, want only carol", only)
	}
	if row, _ := only[0].(map[string]any); row["handle"] != "carol" {
		t.Fatalf("following feed handle = %v, want carol", row["handle"])
	}

	badTab := h.do(t, http.MethodGet, "/api/v1/feed?tab=bogus", "", true)
	if badTab.Code != http.StatusBadRequest {
		t.Fatalf("bad tab status = %d, want 400", badTab.Code)
	}
}
