package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sodapop/ent"
	"sodapop/ent/drink"
)

func (h *v12Harness) servePage(t *testing.T, u *ent.User, target string, handler http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	h.srv.Render = renderer
	rec := httptest.NewRecorder()
	handler(rec, h.request(http.MethodGet, target, u, url.Values{}))
	return rec
}

func TestBrowseFilterPanelOffersFlavourSelectAndActiveFilterPills(t *testing.T) {
	h := newV12Harness(t)
	u := h.user(t, "ada")
	ctx := context.Background()
	b, err := h.db.Client.Brand.Create().SetName("Cola Company").SetSlug("cola-company").Save(ctx)
	if err != nil {
		t.Fatalf("brand: %v", err)
	}
	fl, err := h.db.Client.Flavour.Create().SetName("Citrus").SetSlug("citrus").Save(ctx)
	if err != nil {
		t.Fatalf("flavour: %v", err)
	}
	d, err := h.db.Client.Drink.Create().
		SetName("Cola Classic").SetSlug("cola-classic").SetStatus(drink.StatusActive).
		SetBrandID(b.ID).Save(ctx)
	if err != nil {
		t.Fatalf("drink: %v", err)
	}
	if _, err := h.db.Client.DrinkFlavour.Create().SetDrinkID(d.ID).SetFlavourID(fl.ID).SetIntensity(3).Save(ctx); err != nil {
		t.Fatalf("drink flavour: %v", err)
	}

	rec := h.servePage(t, u, "/drinks?brand=cola-company&flavour=citrus&sort=rated", h.srv.browseDrinksPage)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, body)
	}
	for _, want := range []string{
		`<select name="flavour">`,
		`<option value="citrus" selected>Citrus</option>`,
		`Filtering by`,
		`Brand · Cola Company`,
		`Flavour · Citrus`,
		`Sort · Top rated`,
		`href="/drinks?flavour=citrus&amp;sort=rated"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("browse page missing %q", want)
		}
	}
}

func TestRandomDrinkRedirectsToVisibleSoda(t *testing.T) {
	h := newV12Harness(t)
	u := h.user(t, "ada")
	ctx := context.Background()
	if _, err := h.db.Client.Drink.Create().
		SetName("Cola Classic").SetSlug("cola-classic").SetStatus(drink.StatusActive).Save(ctx); err != nil {
		t.Fatalf("drink: %v", err)
	}
	rec := httptest.NewRecorder()
	h.srv.randomDrink(rec, h.request(http.MethodGet, "/drinks/random", u, url.Values{}))
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/drinks/cola-classic" {
		t.Fatalf("Location = %q, want /drinks/cola-classic", loc)
	}
}

func TestRandomDrinkRedirectsToBrowseWhenCatalogEmpty(t *testing.T) {
	h := newV12Harness(t)
	u := h.user(t, "ada")
	rec := httptest.NewRecorder()
	h.srv.randomDrink(rec, h.request(http.MethodGet, "/drinks/random", u, url.Values{}))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/drinks" {
		t.Fatalf("status/location = %d %q, want 302 /drinks", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSearchPageStartPanelOffersQuickStarts(t *testing.T) {
	h := newV12Harness(t)
	u := h.user(t, "ada")
	rec := h.servePage(t, u, "/search", h.srv.searchPage)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, body)
	}
	for _, want := range []string{
		`href="/search?q=ginger+beer"`,
		`href="/drinks/random"`,
		`Surprise me`,
		`Browse drinks`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("search start panel missing %q", want)
		}
	}
}

func TestHomeFeedRendersReadableDate(t *testing.T) {
	h := newV12Harness(t)
	u := h.user(t, "ada")
	ctx := context.Background()
	d, err := h.db.Client.Drink.Create().SetName("Cola Classic").SetSlug("cola-classic").SetStatus(drink.StatusActive).Save(ctx)
	if err != nil {
		t.Fatalf("drink: %v", err)
	}
	if _, err := h.db.Client.Checkin.Create().
		SetUserID(u.ID).SetDrinkID(d.ID).SetRating(16).SetVisibility("public").
		SetCreatedAt("2026-12-24T08:29:28Z").Save(ctx); err != nil {
		t.Fatalf("checkin: %v", err)
	}
	renderer, err := NewRenderer()
	if err != nil {
		t.Fatalf("renderer: %v", err)
	}
	h.srv.Render = renderer
	// Render the home feed with a fixed timestamp to pin the human date
	// formatter used by the home and public feeds.
	rec := httptest.NewRecorder()
	h.srv.render(rec, h.request(http.MethodGet, "/", u, url.Values{}), http.StatusOK, "home", map[string]any{
		"Feed": []map[string]any{{
			"ID": "c1", "Handle": "ada", "DisplayName": "Ada", "DrinkSlug": "cola-classic",
			"DrinkName": "Cola Classic", "Brand": "Cola Company", "CreatedAt": "2026-12-24T08:29:28Z",
			"VolumeML": 355, "Container": "can", "Visibility": "public",
		}},
		"FeedTab": "friends",
	})
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, body)
	}
	if !strings.Contains(body, `<time datetime="2026-12-24T08:29:28Z">24 Dec 2026</time>`) {
		t.Fatalf("feed row missing readable date: %s", body)
	}
	if strings.Contains(body, "2026-12-24T08:29:28Z</div>") {
		t.Fatalf("feed row still prints raw ISO date: %s", body)
	}
}
