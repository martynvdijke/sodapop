package web

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sodapop/ent"
	"sodapop/ent/apitoken"
	"sodapop/ent/emailverificationtoken"
	"sodapop/ent/list"
	"sodapop/ent/style"
	"sodapop/ent/user"
	"sodapop/internal/audit"
	"sodapop/internal/auth"
	"sodapop/internal/catalog"
	"sodapop/internal/checkins"
	"sodapop/internal/db"
	"sodapop/internal/integrations"
	"sodapop/internal/search"
	"sodapop/internal/social"
	"sodapop/internal/venues"
)

var handleRE = regexp.MustCompile(`^[a-z0-9_]{3,24}$`)

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	data := map[string]any{"Title": "Sodapop"}
	if u != nil {
		var feed []social.FeedItem
		if r.URL.Query().Get("tab") == "following" {
			feed, _ = s.Social.FeedFollowing(r.Context(), u.ID, 20, "")
			data["FeedTab"] = "following"
		} else {
			feed, _ = s.Social.Feed(r.Context(), u.ID, 20, "")
			data["FeedTab"] = "friends"
		}
		csrf := ""
		if sess := SessionFromContext(r); sess != nil {
			csrf = sess.CsrfToken
		}
		for i := range feed {
			feed[i].CSRF = csrf
		}
		// Mark bookmarks in one query; a lookup failure leaves them unmarked
		// rather than breaking the feed.
		ids := make([]string, len(feed))
		for i := range feed {
			ids[i] = feed[i].ID
		}
		if saved, err := s.Saves.SavedIDs(r.Context(), u.ID, ids); err == nil {
			for i := range feed {
				feed[i].Saved = saved[feed[i].ID]
			}
		}
		data["Feed"] = feed
		data["Stats"], _ = s.Checkins.Stats(r.Context(), u.ID)
		aiEnabled, aiRecs := s.aiRecommendations(r.Context(), u.ID)
		data["AIEnabled"] = aiEnabled
		data["AIRecommendations"] = aiRecs
	} else {
		// Logged-out visitors get a read-only preview of public pours and
		// opted-in public profiles. Nothing here is friend- or private-scoped.
		feed, next := s.previewFeed(r)
		data["PublicFeed"] = feed
		data["PublicFeedNext"] = next
		data["PublicPeople"], _ = s.Checkins.PublicPeople(r.Context(), 8)
	}
	s.render(w, r, http.StatusOK, "home", data)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if UserFromContext(r) != nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.render(w, r, http.StatusOK, "login", s.loginData(r.URL.Query().Get("next"), nil))
}

// loginData is the shared view model for the login page. The demo credentials
// are intentionally included in the HTML: they are advertised public
// credentials, not secrets.
func (s *Server) loginData(next string, extra map[string]any) map[string]any {
	d := map[string]any{
		"Title":    "Sign in",
		"Next":     next,
		"Fallback": s.passwordFallback(),
	}
	if s.Cfg != nil && s.Cfg.DemoUserEnabled && s.passwordFallback() {
		d["DemoEnabled"] = true
		d["DemoHandle"] = s.Cfg.DemoUserHandle
		d["DemoPassword"] = s.Cfg.DemoUserPassword
	}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	next := r.FormValue("next")
	if !s.passwordFallback() {
		http.Error(w, "password login is disabled", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ident := strings.ToLower(strings.TrimSpace(r.FormValue("identifier")))
	password := r.FormValue("password")
	key := "login:" + clientIP(r) + "|" + ident
	if !s.Limiter.Allow(key, 5, 15*time.Minute) {
		s.audit(r, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: ident, AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusTooManyRequests, Summary: "login rate limited for " + ident, Metadata: map[string]any{"reason": "rate_limited"}})
		s.render(w, r, http.StatusTooManyRequests, "login", s.loginData(next, map[string]any{
			"Error": "Too many attempts. Try again in a few minutes.",
		}))
		return
	}
	if ident == "" || password == "" {
		s.audit(r, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: ident, AuthMethod: "password", Outcome: "failure", HTTPStatus: http.StatusBadRequest, Summary: "login attempt with missing credentials", Metadata: map[string]any{"reason": "missing_credentials"}})
		s.render(w, r, http.StatusBadRequest, "login", s.loginData(next, map[string]any{
			"Error": "Enter your email or handle and password.",
		}))
		return
	}
	// Durable lockout is checked with the same generic response as a wrong
	// password, so an attacker cannot tell a locked key from a bad guess.
	if s.Auth.LoginLocked(r.Context(), ident) {
		s.audit(r, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: ident, AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusUnauthorized, Summary: "login attempt for locked account " + ident, Metadata: map[string]any{"reason": "locked"}})
		s.render(w, r, http.StatusUnauthorized, "login", s.loginData(next, map[string]any{
			"Error": "That email/handle and password combination did not match.",
		}))
		return
	}
	u, err := s.Auth.Client.User.Query().
		Where(user.Or(user.EmailEqualFold(ident), user.HandleEqualFold(ident)), user.DeletedAtIsNil()).
		Only(r.Context())
	if err != nil || u.PasswordHash == nil || !auth.CheckPassword(*u.PasswordHash, password) {
		_ = s.Auth.RecordLoginFailure(r.Context(), ident)
		s.audit(r, audit.Entry{Action: "auth.login.failure", EntityType: "user", ActorUsername: ident, AuthMethod: "password", Outcome: "failure", HTTPStatus: http.StatusUnauthorized, Summary: "failed password login for " + ident, Metadata: map[string]any{"reason": "invalid_credentials"}})
		s.render(w, r, http.StatusUnauthorized, "login", s.loginData(next, map[string]any{
			"Error": "That email/handle and password combination did not match.",
		}))
		return
	}
	_ = s.Auth.ClearLoginFailures(r.Context(), ident)
	if u.Status != "active" {
		s.audit(r, audit.Entry{Action: "auth.login.failure", EntityType: "user", EntityID: u.ID, ActorUsername: u.Handle, AuthMethod: "password", Outcome: "denied", HTTPStatus: http.StatusForbidden, Summary: "disabled account " + u.Handle + " attempted login", Metadata: map[string]any{"reason": "account_disabled"}})
		s.render(w, r, http.StatusForbidden, "login", s.loginData(next, map[string]any{
			"Error": "This account is disabled.",
		}))
		return
	}
	res, err := s.Auth.CreateSession(r.Context(), u.ID, clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Auth.SetSessionCookie(w, r, res.Token, res.ExpiresAt)
	s.audit(r, audit.Entry{Action: "auth.login.success", EntityType: "user", EntityID: u.ID, ActorType: "user", ActorID: u.ID, ActorUsername: u.Handle, ActorRole: string(u.Role), AuthMethod: "password", HTTPStatus: http.StatusFound, Summary: u.Handle + " signed in with password"})
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	if !s.passwordFallback() {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if !s.registrationOpen() {
		s.render(w, r, http.StatusOK, "register", map[string]any{
			"Title":            "Create an account",
			"RegistrationOpen": false,
		})
		return
	}
	s.render(w, r, http.StatusOK, "register", map[string]any{
		"Title":            "Create an account",
		"RegistrationOpen": true,
	})
}

func (s *Server) registerSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.passwordFallback() {
		http.Error(w, "password registration is disabled", http.StatusForbidden)
		return
	}
	if !s.registrationOpen() {
		s.render(w, r, http.StatusForbidden, "register", map[string]any{
			"Title": "Create an account",
			"Error": "Registration is currently closed.",
		})
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	handle := strings.ToLower(strings.TrimSpace(r.FormValue("handle")))
	email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
	display := strings.TrimSpace(r.FormValue("display_name"))
	password := r.FormValue("password")
	renderErr := func(status int, msg string) {
		s.render(w, r, status, "register", map[string]any{
			"Title": "Create an account", "Error": msg, "RegistrationOpen": true,
			"Handle": handle, "Email": email, "DisplayName": display,
		})
	}
	if !handleRE.MatchString(handle) {
		renderErr(http.StatusBadRequest, "Handle must be 3–24 characters: lowercase letters, numbers or underscores.")
		return
	}
	if _, err := mail.ParseAddress(email); err != nil {
		renderErr(http.StatusBadRequest, "Enter a valid email address.")
		return
	}
	if !s.emailAllowed(email) {
		renderErr(http.StatusForbidden, "Registration is not available for this email address.")
		return
	}
	if len(password) < 10 {
		renderErr(http.StatusBadRequest, "Use at least 10 characters for your password.")
		return
	}
	ctx := r.Context()
	hash, err := s.Auth.HashPassword(password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	reg, err := s.Auth.RegisterLocal(ctx, s.Auth.Client, auth.RegisterInput{
		Handle:       handle,
		Email:        email,
		DisplayName:  display,
		PasswordHash: hash,
	})
	if err != nil {
		if errors.Is(err, auth.ErrRegistrationConflict) {
			s.audit(r, audit.Entry{Action: "auth.register.failure", EntityType: "user", ActorUsername: handle, AuthMethod: "password", Outcome: "failure", HTTPStatus: http.StatusConflict, Summary: "registration conflict for @" + handle, Metadata: map[string]any{"reason": "conflict"}})
			renderErr(http.StatusConflict, "That handle or email is already in use.")
			return
		}
		s.fail(w, r, err)
		return
	}
	u := reg.User
	raw := reg.VerificationToken
	if u.EmailVerifiedAt == nil {
		if err := s.Mailer.Verification(ctx, email, handle, raw); err != nil {
			s.Log.Warn("queue verification email failed", "err", err)
		}
	}
	res, err := s.Auth.CreateSession(ctx, u.ID, clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Auth.SetSessionCookie(w, r, res.Token, res.ExpiresAt)
	s.audit(r, audit.Entry{Action: "auth.register.success", EntityType: "user", EntityID: u.ID, ActorUsername: u.Handle, ActorRole: string(u.Role), AuthMethod: "password", HTTPStatus: http.StatusCreated, Summary: "registered account @" + u.Handle, Metadata: map[string]any{"handle": u.Handle, "email_verified": u.EmailVerifiedAt != nil}})
	if u.EmailVerifiedAt != nil {
		http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
		return
	}
	data := map[string]any{
		"Title":   "Check your inbox",
		"Pending": true,
		"Email":   email,
	}
	if s.Cfg.Env != "production" {
		data["DevLink"] = s.baseURL() + "/verify?token=" + raw
	}
	s.render(w, r, http.StatusOK, "verify", data)
}

func (s *Server) verify(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("token"))
	if raw == "" {
		s.render(w, r, http.StatusOK, "verify", map[string]any{
			"Title": "Verify your email", "Pending": false,
			"Error": "Open the verification link from your email to confirm your address.",
		})
		return
	}
	ctx := r.Context()
	row, err := s.Auth.Client.EmailVerificationToken.Query().
		Where(emailverificationtoken.TokenHash(auth.HashToken(raw)), emailverificationtoken.UsedAtIsNil()).
		Only(ctx)
	if err != nil {
		s.audit(r, audit.Entry{Action: "auth.email.verify.failure", EntityType: "user", AuthMethod: "session", Outcome: "failure", HTTPStatus: http.StatusBadRequest, Summary: "email verification failed", Metadata: map[string]any{"reason": "invalid_token"}})
		s.render(w, r, http.StatusBadRequest, "verify", map[string]any{
			"Title": "Verify your email", "Pending": false, "Error": "This verification link is invalid or has already been used.",
		})
		return
	}
	expires, _ := time.Parse(time.RFC3339, row.ExpiresAt)
	if time.Now().UTC().After(expires) {
		s.render(w, r, http.StatusBadRequest, "verify", map[string]any{
			"Title": "Verify your email", "Pending": false, "Error": "This verification link has expired.",
		})
		return
	}
	if _, err := s.Auth.Client.User.UpdateOneID(row.UserID).
		SetEmailVerifiedAt(db.Now()).SetUpdatedAt(db.Now()).Save(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	_, _ = row.Update().SetUsedAt(db.Now()).Save(ctx)
	s.audit(r, audit.Entry{Action: "auth.email.verify.success", EntityType: "user", EntityID: row.UserID, ActorType: "user", ActorID: row.UserID, ActorUsername: row.Email, AuthMethod: "session", HTTPStatus: http.StatusOK, Summary: "email verified for " + row.Email})
	s.render(w, r, http.StatusOK, "verify", map[string]any{
		"Title": "Email confirmed", "Pending": false, "Success": true,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	if u := UserFromContext(r); u != nil {
		s.audit(r, audit.Entry{Action: "auth.logout", EntityType: "user", EntityID: u.ID, ActorUsername: u.Handle, ActorRole: string(u.Role), AuthMethod: "session", HTTPStatus: http.StatusFound, Summary: u.Handle + " signed out"})
	}
	s.Auth.DestroySession(r.Context(), r)
	s.Auth.ClearSessionCookie(w, r)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	all := strings.EqualFold(query.Get("type"), "all") ||
		strings.EqualFold(query.Get("scope"), "all")
	style := strings.TrimSpace(query.Get("style"))
	bevType := strings.ToLower(strings.TrimSpace(query.Get("beverage_type")))
	if !validBeverageType(bevType) {
		bevType = ""
	}
	filter := catalog.SearchFilter{
		Query:        q,
		StyleSlug:    style,
		BeverageType: bevType,
		CaffeineFree: formBool(query.Get("caffeine_free")),
		SugarFree:    formBool(query.Get("sugar_free")),
	}

	active := []string{}
	if bevType != "" {
		active = append(active, BeverageTypeLabel(bevType))
	}
	if style != "" {
		active = append(active, "Style · "+filterLabel(style))
	}
	if filter.CaffeineFree {
		active = append(active, "Caffeine-free")
	}
	if filter.SugarFree {
		active = append(active, "Sugar-free")
	}

	styles, _ := s.Catalog.ListStyles(r.Context())
	data := map[string]any{
		"Title":   "Search",
		"Query":   q,
		"All":     all,
		"Unified": search.Results{},
		"Filters": map[string]any{
			"Style":        style,
			"BeverageType": bevType,
			"CaffeineFree": filter.CaffeineFree,
			"SugarFree":    filter.SugarFree,
		},
		"BeverageTypes":   savedSearchBeverageTypes(),
		"StyleOptions":    styleFilterOptions(styles),
		"ActiveFilters":   active,
		"ClearFiltersURL": searchURL(q, all, filter, true),
		"DrinksOnlyURL":   searchURL(q, false, filter, false),
		"AllURL":          searchURL(q, true, filter, false),
	}
	if q != "" {
		if len([]rune(q)) < catalog.MinSearchLen {
			data["Error"] = "Type at least two characters."
		} else if all {
			results, err := search.New(s.Catalog).SearchFiltered(r.Context(), q, filter, 0)
			if err != nil {
				data["Error"] = "Search is temporarily unavailable."
			}
			data["Unified"] = results
		} else {
			filter.Limit = 10
			results, err := s.Catalog.SearchFiltered(r.Context(), filter)
			if err != nil {
				data["Error"] = "Search is temporarily unavailable."
			}
			data["Results"] = results
		}
	}
	s.render(w, r, http.StatusOK, "search", data)
}

// searchURL preserves the query, scope and facets across scope toggles and
// the clear-filters link. clear drops the facets only.
func searchURL(q string, all bool, f catalog.SearchFilter, clear bool) string {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if all {
		v.Set("type", "all")
	}
	if !clear {
		if f.StyleSlug != "" {
			v.Set("style", f.StyleSlug)
		}
		if f.BeverageType != "" {
			v.Set("beverage_type", f.BeverageType)
		}
		if f.CaffeineFree {
			v.Set("caffeine_free", "1")
		}
		if f.SugarFree {
			v.Set("sugar_free", "1")
		}
	}
	if encoded := v.Encode(); encoded != "" {
		return "/search?" + encoded
	}
	return "/search"
}

func (s *Server) drinkPage(w http.ResponseWriter, r *http.Request) {
	d, err := s.Catalog.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.drinkNotFound(w, r)
		return
	}
	s.renderDrinkPage(w, r, http.StatusOK, d, nil)
}

// renderDrinkPage renders the drink detail. extra lets a POST handler re-render
// the same page with its own validation message and submitted values instead of
// duplicating the load logic.
func (s *Server) renderDrinkPage(w http.ResponseWriter, r *http.Request, status int, d *catalog.DrinkDetail, extra map[string]any) {
	lists, _ := s.Auth.Client.List.Query().
		Where(list.UserID(UserFromContext(r).ID)).
		Order(ent.Asc(list.FieldName)).All(r.Context())
	u := UserFromContext(r)
	gallery := s.GalleryPageData(r.Context(), d.Drink.ID, u)
	favouriteID := 0
	isFavourite := false
	if u != nil && u.FavouriteDrinkID != nil {
		favouriteID = *u.FavouriteDrinkID
		isFavourite = favouriteID == d.Drink.ID
	}
	data := map[string]any{
		"Title": d.Drink.Name, "Drink": d, "Lists": lists,
		"CanManage":        u != nil && (u.Role == "admin" || u.Role == "moderator"),
		"Images":           gallery.Images,
		"CanUpload":        gallery.CanUpload,
		"CanModerate":      gallery.CanModerate,
		"GalleryError":     gallery.GalleryError,
		"IsFavourite":      isFavourite,
		"FavouriteDrinkID": favouriteID,
		"Pairings":         s.Pairings.ForDrink(r.Context(), d.Drink.Slug),
		"PairingsBase":     s.Pairings.Base(),
		"BarcodeNotice":    barcodeNoticeFromQuery(r.URL.Query().Get("barcode")),
	}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, r, status, "drink", data)
}

// barcodeNoticeFromQuery phrases the post-redirect notice for a contributed
// barcode. Unknown values render nothing rather than a stray banner.
func barcodeNoticeFromQuery(value string) string {
	switch value {
	case "added":
		return "Barcode added. Thanks for the help."
	case "present":
		return "That barcode was already on this soda."
	default:
		return ""
	}
}

// drinkFavourite pins the drink to the signed-in member's profile. It requires
// auth and CSRF; an unknown drink is a 404, not a redirect to a broken page.
func (s *Server) drinkFavourite(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	d, err := s.Catalog.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.drinkNotFound(w, r)
		return
	}
	if err := s.Auth.SetFavouriteDrink(r.Context(), u.ID, d.Drink.ID); err != nil {
		if err == auth.ErrDrinkNotFound {
			s.drinkNotFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	s.audit(r, audit.Entry{Action: "profile.favourite.set", EntityType: "drink", EntityID: intID(d.Drink.ID), Summary: u.Handle + " pinned " + d.Drink.Name + " as favourite drink", HTTPStatus: http.StatusFound, Metadata: map[string]any{"slug": d.Drink.Slug, "name": d.Drink.Name}})
	http.Redirect(w, r, "/drinks/"+url.PathEscape(d.Drink.Slug), http.StatusFound)
}

// drinkUnfavourite clears the member's pinned drink. Unlike unfavouriting a
// specific slug, it is idempotent: clearing an already-empty pin succeeds.
func (s *Server) drinkUnfavourite(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	d, err := s.Catalog.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.drinkNotFound(w, r)
		return
	}
	if err := s.Auth.ClearFavouriteDrink(r.Context(), u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, audit.Entry{Action: "profile.favourite.clear", EntityType: "drink", EntityID: intID(d.Drink.ID), Summary: u.Handle + " cleared favourite drink", HTTPStatus: http.StatusFound, Metadata: map[string]any{"slug": d.Drink.Slug}})
	http.Redirect(w, r, "/drinks/"+url.PathEscape(d.Drink.Slug), http.StatusFound)
}

func (s *Server) drinkNotFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusNotFound, "error", map[string]any{"Title": "Not found", "Message": "That soda is not in the catalog yet."})
}

func (s *Server) checkinPage(w http.ResponseWriter, r *http.Request) {
	slug := r.URL.Query().Get("slug")
	d, err := s.Catalog.GetBySlug(r.Context(), slug)
	if err != nil {
		http.Redirect(w, r, "/search", http.StatusFound)
		return
	}
	data := s.checkinFormData(r.Context(), r, d)
	data["Title"] = "Log " + d.Drink.Name
	s.render(w, r, http.StatusOK, "checkin", data)
}

func (s *Server) checkinSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 126<<20)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
	}
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	photoID := ""
	if file, header, err := r.FormFile("media"); err == nil {
		defer file.Close()
		row, err := s.Media.Store(r.Context(), u.ID, "checkin", file, header.Filename, header.Header.Get("Content-Type"))
		if err != nil {
			s.Log.Warn("media upload failed", "err", err)
			http.Error(w, "could not store that photo or video: "+err.Error(), http.StatusBadRequest)
			return
		}
		photoID = row.ID
	} else if err != http.ErrMissingFile {
		http.Error(w, "could not read upload", http.StatusBadRequest)
		return
	}
	drinkID, _ := strconv.Atoi(r.FormValue("drink_id"))
	var rating *int
	if v := strings.TrimSpace(r.FormValue("rating")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || f > 5 {
			http.Error(w, "invalid rating", http.StatusBadRequest)
			return
		}
		scaled := int(math.Round(f * 4))
		rating = &scaled
	}
	price, err := parseShelfPrice(r.FormValue("price"))
	if err != nil {
		http.Error(w, "enter a price like 1.50, or leave it blank.", http.StatusBadRequest)
		return
	}
	currency := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	lat, lng, err := optionalCoordinates(r.FormValue("lat"), r.FormValue("lng"))
	if err != nil {
		http.Error(w, "that location could not be read. Turn on location and try again.", http.StatusBadRequest)
		return
	}

	var venueID *int
	if v, err := strconv.Atoi(r.FormValue("venue_id")); err == nil && v > 0 {
		venueID = &v
	}
	atHome := formBool(r.FormValue("at_home")) || r.FormValue("where_mode") == "home"
	if atHome {
		// At home wins over any leftover venue pick from a no-JS round trip.
		venueID = nil
		lat, lng = nil, nil
	}
	// An external place chosen from the nearby list is promoted to a real venue
	// first. The provider identifiers only travel with this explicit choice.
	if provider := strings.TrimSpace(r.FormValue("external_provider")); provider != "" {
		providerID := strings.TrimSpace(r.FormValue("external_id"))
		var vLat, vLng float64
		if lat != nil {
			vLat, vLng = *lat, *lng
		}
		id, err := s.Venues.CreateFromExternal(r.Context(), provider, providerID,
			r.FormValue("new_venue_name"), r.FormValue("external_kind"),
			r.FormValue("external_city"), r.FormValue("external_country"), vLat, vLng)
		if err != nil {
			s.Log.Warn("external venue promote failed", "err", err)
			http.Error(w, "could not add that place: "+err.Error(), http.StatusBadRequest)
			return
		}
		venueID = &id
	}
	// An inline new venue wins over the selected list entry: the fields are
	// only filled when the member chose to add one.
	if name := strings.TrimSpace(r.FormValue("new_venue_name")); name != "" && strings.TrimSpace(r.FormValue("external_provider")) == "" {
		var vLat, vLng float64
		if lat != nil {
			vLat, vLng = *lat, *lng
		}
		v, _, err := s.Venues.Create(r.Context(), u.ID, venues.CreateInput{
			Name:    name,
			Address: strings.TrimSpace(r.FormValue("new_venue_address")),
			City:    strings.TrimSpace(r.FormValue("new_venue_city")),
			Country: strings.TrimSpace(r.FormValue("new_venue_country")),
			Lat:     vLat,
			Lng:     vLng,
		})
		if err != nil {
			s.Log.Warn("venue create from check-in failed", "err", err)
			http.Error(w, "could not add that venue: "+err.Error(), http.StatusBadRequest)
			return
		}
		venueID = &v.ID
	}

	c, created, err := s.Checkins.Create(r.Context(), u, checkins.CreateInput{
		DrinkID:        drinkID,
		VenueID:        venueID,
		Rating:         rating,
		Serving:        r.FormValue("serving"),
		PrepMethod:     r.FormValue("prep_method"),
		PrepNote:       strings.TrimSpace(r.FormValue("prep_note")),
		Note:           strings.TrimSpace(r.FormValue("note")),
		Visibility:     r.FormValue("visibility"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		PriceCents:     price,
		PriceCurrency:  currency,
		PhotoMediaID:   photoID,
		Lat:            lat,
		Lng:            lng,
		FriendIDs:      r.Form["friend_ids"],
		AtHome:         atHome,
	})
	if err != nil {
		s.Log.Warn("checkin failed", "err", err)
		switch {
		case errors.Is(err, checkins.ErrAtHomeConflict):
			http.Error(w, "choose either at home or a venue.", http.StatusBadRequest)
		case errors.Is(err, checkins.ErrInvalidCoords):
			http.Error(w, "that location could not be read. Turn on location and try again.", http.StatusBadRequest)
		case errors.Is(err, checkins.ErrInvalidFriend):
			http.Error(w, "you can only tag people you are friends with.", http.StatusBadRequest)
		case errors.Is(err, checkins.ErrTooManyFriends):
			http.Error(w, "tag up to 10 friends on one check-in.", http.StatusBadRequest)
		case errors.Is(err, checkins.ErrInvalidPrice):
			http.Error(w, "enter a price like 1.50, or leave it blank.", http.StatusBadRequest)
		case errors.Is(err, checkins.ErrInvalidCurrency):
			http.Error(w, "currency must be a three-letter code such as EUR, or blank.", http.StatusBadRequest)
		default:
			http.Error(w, "could not save check-in", http.StatusBadRequest)
		}
		return
	}
	auditMeta := map[string]any{"drink_id": drinkID, "visibility": c.Visibility, "at_home": atHome, "has_photo": photoID != "", "tagged_friends": len(r.Form["friend_ids"]), "created": created}
	if rating != nil {
		auditMeta["rating"] = *rating
	}
	if venueID != nil {
		auditMeta["venue_id"] = *venueID
	}
	s.audit(r, audit.Entry{Action: "checkin.create", EntityType: "checkin", EntityID: c.ID, Summary: u.Handle + " logged check-in #" + c.ID + " for drink #" + strconv.Itoa(drinkID), HTTPStatus: http.StatusFound, Metadata: auditMeta})
	if created {
		earned, err := s.Badges.Evaluate(r.Context(), u.ID)
		if err != nil {
			s.Log.Warn("badge evaluation failed", "err", err)
		}
		for _, slug := range earned {
			s.Integrations.Dispatch(r.Context(), integrations.Event{
				UserID: u.ID, Kind: "badge", Text: "Earned the " + slug + " badge.", URL: s.baseURL() + "/you",
			})
		}
		s.Integrations.Dispatch(r.Context(), integrations.Event{
			UserID: u.ID, Kind: "checkin", Text: "Logged a new soda.", URL: s.baseURL() + "/checkins/" + c.ID,
		})
	}
	// The scan flow lands on the new pour so the member can see the photo,
	// tags and location they just attached. The composer keeps its feed
	// destination.
	destination := "/"
	if r.FormValue("next") == "checkin" {
		destination = "/checkins/" + c.ID
	}
	http.Redirect(w, r, destination, http.StatusFound)
}

func (s *Server) friendsPage(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	f, err := s.Social.Friends(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "friends", map[string]any{"Title": "Friends", "Friends": f})
}

func (s *Server) friendRequest(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	handle := strings.TrimSpace(r.FormValue("handle"))
	fr, err := s.Social.Request(r.Context(), u.ID, handle)
	if err != nil && !errors.Is(err, social.ErrSelfAction) {
		s.fail(w, r, err)
		return
	}
	if err == nil && fr != nil && string(fr.Status) == "pending" && s.Mailer != nil {
		ctx := r.Context()
		target, terr := s.Auth.Client.User.Query().
			Where(user.HandleEqualFold(strings.ToLower(strings.TrimSpace(handle))), user.DeletedAtIsNil()).
			Only(ctx)
		if terr == nil && target.Email != "" {
			if settings, serr := s.Auth.GetOrCreateSettings(ctx, target.ID); serr == nil && settings.EmailFriendReq {
				if merr := s.Mailer.FriendRequest(ctx, target.Email, target.DisplayName, u.Handle); merr != nil {
					s.Log.Warn("friend request email failed", "err", merr)
				}
			}
		}
	}
	s.audit(r, audit.Entry{Action: "friend.request", EntityType: "user", EntityID: handle, Summary: u.Handle + " requested to be friends with @" + handle, HTTPStatus: http.StatusFound, Metadata: map[string]any{"handle": handle}})
	http.Redirect(w, r, "/friends", http.StatusFound)
}

func (s *Server) friendAccept(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	id := r.PathValue("id")
	if err := s.Social.Accept(r.Context(), u.ID, id); err != nil {
		http.Error(w, "could not accept request", http.StatusBadRequest)
		return
	}
	s.audit(r, audit.Entry{Action: "friend.accept", EntityType: "friend_request", EntityID: id, Summary: u.Handle + " accepted friend request #" + id, HTTPStatus: http.StatusFound})
	http.Redirect(w, r, "/friends", http.StatusFound)
}

func (s *Server) friendRemove(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	id := r.PathValue("id")
	if err := s.Social.Remove(r.Context(), u.ID, id); err != nil {
		http.Error(w, "could not remove friend", http.StatusBadRequest)
		return
	}
	s.audit(r, audit.Entry{Action: "friend.remove", EntityType: "user", EntityID: id, Summary: u.Handle + " removed friend #" + id, HTTPStatus: http.StatusFound})
	http.Redirect(w, r, "/friends", http.StatusFound)
}

func (s *Server) tokensPage(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	tokens, err := s.Auth.Client.APIToken.Query().
		Where(apitoken.UserID(u.ID)).
		Order(ent.Desc(apitoken.FieldCreatedAt)).All(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "tokens", map[string]any{"Title": "API tokens", "Tokens": tokens})
}

func (s *Server) tokensCreate(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	if u.EmailVerifiedAt == nil {
		http.Error(w, "verify your email first", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "Personal token"
	}
	raw, tokRow, err := s.Auth.CreateAPIToken(r.Context(), u.ID, name, []string{"read", "write", "feed"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tokID := ""
	if tokRow != nil {
		tokID = tokRow.ID
	}
	s.audit(r, audit.Entry{Action: "auth.token.create", EntityType: "token", EntityID: tokID, Summary: u.Handle + " created API token " + name, HTTPStatus: http.StatusCreated, Metadata: map[string]any{"name": name, "scopes": []string{"read", "write", "feed"}}})
	tokens, _ := s.Auth.Client.APIToken.Query().
		Where(apitoken.UserID(u.ID)).Order(ent.Desc(apitoken.FieldCreatedAt)).All(r.Context())
	s.render(w, r, http.StatusCreated, "tokens", map[string]any{
		"Title": "API tokens", "Tokens": tokens, "NewToken": raw,
		"Notice": "Copy this token now. It is not shown again.",
	})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("web request failed", "err", err, "path", r.URL.Path)
	s.render(w, r, http.StatusInternalServerError, "error", map[string]any{
		"Title": "Something went wrong", "Message": "The request could not be completed. Try again.",
	})
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	return r.RemoteAddr
}

func ratingChoices() []string {
	out := make([]string, 0, 21)
	for i := 0; i <= 20; i++ {
		out = append(out, fmt.Sprintf("%.2f", float64(i)/4))
	}
	return out
}

func (s *Server) checkinToast(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	id := r.PathValue("id")
	var err error
	if r.FormValue("undo") == "1" {
		err = s.Social.Untoast(r.Context(), u.ID, id)
	} else {
		err = s.Social.Toast(r.Context(), u.ID, id)
	}
	if err != nil && !errors.Is(err, social.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	action := "checkin.toast"
	if r.FormValue("undo") == "1" {
		action = "checkin.untoast"
	}
	s.audit(r, audit.Entry{Action: action, EntityType: "checkin", EntityID: id, Summary: u.Handle + " " + strings.TrimPrefix(action, "checkin.") + "ed check-in " + id, HTTPStatus: http.StatusFound, Metadata: map[string]any{"checkin_id": id}})
	target := r.Referer()
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) untoast(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	id := r.PathValue("id")
	if err := s.Social.Untoast(r.Context(), u.ID, id); err != nil &&
		!errors.Is(err, social.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	s.audit(r, audit.Entry{Action: "checkin.untoast", EntityType: "checkin", EntityID: id, Summary: u.Handle + " removed toast from check-in " + id, HTTPStatus: http.StatusFound, Metadata: map[string]any{"checkin_id": id}})
	target := r.Referer()
	if target == "" {
		target = "/"
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) newDrinkPage(w http.ResponseWriter, r *http.Request) {
	styles, _ := s.Auth.Client.Style.Query().
		Order(ent.Asc(style.FieldName)).All(r.Context())
	s.render(w, r, http.StatusOK, "newdrink", map[string]any{
		"Title":   "Add a soda",
		"Styles":  styles,
		"Barcode": r.URL.Query().Get("barcode"),
	})
}

func (s *Server) newDrinkSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	u := UserFromContext(r)
	volume, _ := strconv.Atoi(r.FormValue("volume_ml"))
	abv, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("abv_percent")), 64)
	d, created, err := s.Catalog.CreateProvisional(r.Context(), u.ID, catalog.CreateInput{
		Name:         r.FormValue("name"),
		Brand:        r.FormValue("brand"),
		StyleSlug:    r.FormValue("style"),
		Container:    r.FormValue("container"),
		BeverageType: r.FormValue("beverage_type"),
		ABVPercent:   abv,
		VolumeML:     volume,
		Sweetener:    r.FormValue("sweetener"),
		Carbonation:  r.FormValue("carbonation"),
		Acid:         r.FormValue("acid"),
		Barcode:      r.FormValue("barcode"),
		Description:  r.FormValue("description"),
	})
	if err != nil {
		s.render(w, r, http.StatusBadRequest, "newdrink", map[string]any{
			"Title": "Add a soda", "Error": err.Error(),
			"Barcode": r.FormValue("barcode"),
		})
		return
	}
	action := "drink.create"
	if !created {
		action = "drink.match_existing"
	}
	s.audit(r, audit.Entry{Action: action, EntityType: "drink", EntityID: intID(d.ID), Summary: u.Handle + " added soda " + d.Name + " (#" + strconv.Itoa(d.ID) + ")", HTTPStatus: http.StatusFound, Metadata: map[string]any{"slug": d.Slug, "name": d.Name, "brand": r.FormValue("brand"), "created": created}})
	if !created {
		// Someone already catalogued this soda; send the contributor there.
		http.Redirect(w, r, "/drinks/"+d.Slug+"?existing=1", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/drinks/"+d.Slug+"?created=1", http.StatusFound)
}
