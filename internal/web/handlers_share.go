package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"sodapop/ent"
	"sodapop/ent/user"
	"sodapop/internal/audit"
	"sodapop/internal/checkins"
	"sodapop/internal/sharecard"
	"sodapop/internal/sharelinks"
)

// shareLinkView is the owner-facing row on /passport and /you.
type shareLinkView struct {
	ID        string
	Kind      string
	KindLabel string
	Year      int
	URL       string
	CreatedOn string
}

// shareCell is one small stat on the public share page.
type shareCell struct {
	Label string
	Value int
}

// shareView is the template contract for pages/share.html.
type shareView struct {
	URL            string
	CardURL        string
	Kind           string
	KindLabel      string
	DisplayName    string
	Handle         string
	Initial        string
	HeadlineValue  int
	HeadlineLabel  string
	Cells          []shareCell
	Checkins       int
	CurrentStreak  int
	GeneratedOn    string
	ImageAlt       string
	KindDescriptor string
}

func shareKindLabel(kind string, year int) string {
	switch kind {
	case "streak":
		return "Streak card"
	case "recap":
		if year > 0 {
			return strconv.Itoa(year) + " recap card"
		}
		return "Recap card"
	case "fingerprint":
		return "Flavour fingerprint card"
	default:
		return "Passport card"
	}
}

// shareRecapYear resolves the calendar year a recap link describes, defaulting
// to the current UTC year when the row predates year scoping.
func shareRecapYear(link *sharelinks.Link) int {
	if link != nil && link.Year > 0 {
		return link.Year
	}
	return time.Now().UTC().Year()
}

func (s *Server) buildShareView(r *http.Request, link *sharelinks.Link, ownerHandle, ownerName string, passport *checkins.Passport, stats *checkins.Stats, recap *checkins.Recap) shareView {
	handle := strings.TrimSpace(ownerHandle)
	name := strings.TrimSpace(ownerName)
	if name == "" {
		name = handle
	}
	if name == "" {
		name = "Sodapop member"
	}
	relative := "/share/" + link.Token
	absolute := s.absoluteURL(r, relative)

	kind := link.Kind
	switch kind {
	case "streak", "recap", "fingerprint":
	default:
		kind = "passport"
	}

	headline := passport.Totals.Checkins
	headlineLabel := "check-ins logged"
	if headline == 1 {
		headlineLabel = "check-in logged"
	}
	if kind == "streak" {
		headline = stats.CurrentStreak
		headlineLabel = "days in a row"
		if headline == 1 {
			headlineLabel = "day in a row"
		}
	}

	var cells []shareCell
	switch kind {
	case "streak":
		// The headline is already the current streak; show totals instead of
		// repeating the same number twice.
		cells = []shareCell{
			{Label: "Check-ins", Value: passport.Totals.Checkins},
			{Label: "Styles", Value: passport.Totals.Styles},
			{Label: "Venue kinds", Value: passport.Totals.VenueKinds},
			{Label: "Countries", Value: passport.Totals.Countries},
		}
	case "recap":
		headline = shareRecapYear(link)
		headlineLabel = "in soda"
		if recap != nil {
			if recap.Year > 0 {
				headline = recap.Year
			}
			cells = []shareCell{
				{Label: "Drinks", Value: recap.Totals.UniqueDrinks},
				{Label: "Check-ins", Value: recap.Totals.Checkins},
				{Label: "Styles", Value: recap.Totals.Styles},
				{Label: "Countries", Value: recap.Totals.Countries},
			}
		}
	default:
		cells = []shareCell{
			{Label: "Styles", Value: passport.Totals.Styles},
			{Label: "Venue kinds", Value: passport.Totals.VenueKinds},
			{Label: "Countries", Value: passport.Totals.Countries},
			{Label: "Longest streak", Value: stats.LongestStreak},
		}
	}
	visible := make([]shareCell, 0, len(cells))
	for _, cell := range cells {
		if cell.Value > 0 {
			visible = append(visible, cell)
		}
	}
	if len(visible) > 4 {
		visible = visible[:4]
	}

	kindDescriptor := "soda passport"
	switch kind {
	case "streak":
		kindDescriptor = "soda streak"
	case "recap":
		kindDescriptor = "year in soda"
	case "fingerprint":
		kindDescriptor = "flavour fingerprint"
	}
	return shareView{
		URL:            absolute,
		CardURL:        absolute + "/card.png",
		Kind:           kind,
		KindLabel:      shareKindLabel(kind, link.Year),
		DisplayName:    name,
		Handle:         handle,
		Initial:        initial(name),
		HeadlineValue:  headline,
		HeadlineLabel:  headlineLabel,
		Cells:          visible,
		Checkins:       passport.Totals.Checkins,
		CurrentStreak:  stats.CurrentStreak,
		GeneratedOn:    time.Now().UTC().Format("2 Jan 2006"),
		ImageAlt:       "Sodapop " + kindDescriptor + " card for " + name,
		KindDescriptor: kindDescriptor,
	}
}

// sharePage renders the public HTML card. It is intentionally noindex: the
// capability URL is for people and crawlers that fetch previews, not search.
func (s *Server) sharePage(w http.ResponseWriter, r *http.Request) {
	if s.ShareLinks == nil {
		s.shareNotFound(w, r, sharelinks.ErrNotFound)
		return
	}
	if !s.allowShareView(w, r) {
		return
	}
	link, err := s.ShareLinks.Resolve(r.Context(), r.PathValue("token"))
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	owner, err := s.shareOwner(r.Context(), link.UserID)
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	passport, stats, err := s.shareStats(r.Context(), owner.ID)
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	var recap *checkins.Recap
	if link.Kind == "recap" {
		recap, err = s.Checkins.Recap(r.Context(), owner.ID, shareRecapYear(link))
		if err != nil {
			s.shareNotFound(w, r, err)
			return
		}
	}
	view := s.buildShareView(r, link, owner.Handle, owner.DisplayName, passport, stats, recap)
	description := shareDescription(view)
	s.render(w, r, http.StatusOK, "share", map[string]any{
		"Title":           view.DisplayName,
		"Share":           view,
		"MetaTitle":       view.DisplayName + " · " + view.KindLabel + " · Sodapop",
		"MetaDescription": description,
		"CanonicalURL":    view.URL,
		"OGImage":         view.CardURL,
		"OGImageAlt":      view.ImageAlt,
		"OGType":          "website",
		"TwitterCard":     "summary_large_image",
		"MetaRobots":      "noindex,nofollow",
	})
}

// shareCard serves the raster preview. It is cacheable for a few minutes so
// crawler retries and chat previews do not re-render on every fetch.
func (s *Server) shareCard(w http.ResponseWriter, r *http.Request) {
	if s.ShareLinks == nil {
		s.shareNotFound(w, r, sharelinks.ErrNotFound)
		return
	}
	if !s.allowShareView(w, r) {
		return
	}
	link, err := s.ShareLinks.Resolve(r.Context(), r.PathValue("token"))
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	owner, err := s.shareOwner(r.Context(), link.UserID)
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	passport, stats, err := s.shareStats(r.Context(), owner.ID)
	if err != nil {
		s.shareNotFound(w, r, err)
		return
	}
	data, err := s.shareCardData(r.Context(), link, owner, passport, stats)
	if err != nil {
		s.shareFail(w, r, err)
		return
	}
	png, err := sharecard.Render(data)
	if err != nil {
		s.shareFail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// Deliberate tradeoff: a shared cache may serve a revoked card for up to
	// five minutes. The capability URL stays unguessable and the HTML page,
	// which is not cached, stops resolving the token immediately.
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(png)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// allowShareView applies a per-client-IP budget to anonymous share reads
// before the token is resolved. It protects both the aggregate queries and the
// PNG rasterizer from cheap enumeration or amplification.
func (s *Server) allowShareView(w http.ResponseWriter, r *http.Request) bool {
	if s.Limiter == nil {
		return true
	}
	if !s.Limiter.Allow("shareview:"+s.setupSourceIP(r), 60, time.Minute) {
		http.Error(w, "too many requests; try again later", http.StatusTooManyRequests)
		return false
	}
	return true
}

func (s *Server) shareNotFound(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sharelinks.ErrNotFound) {
		s.render(w, r, http.StatusNotFound, "error", map[string]any{
			"Title":   "Not found",
			"Message": "That share link is not available.",
		})
		return
	}
	s.shareFail(w, r, err)
}

// shareFail logs a share failure without writing the capability token from the
// URL path into the logs.
func (s *Server) shareFail(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("share request failed", "err", err)
	s.render(w, r, http.StatusInternalServerError, "error", map[string]any{
		"Title": "Something went wrong", "Message": "The request could not be completed. Try again.",
	})
}

func (s *Server) shareOwner(ctx context.Context, userID string) (*userView, error) {
	row, err := s.Auth.Client.User.Query().
		Where(
			user.ID(userID),
			user.DeletedAtIsNil(),
			user.StatusNEQ(user.StatusDeleted),
		).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, sharelinks.ErrNotFound
		}
		return nil, err
	}
	return &userView{ID: row.ID, Handle: row.Handle, DisplayName: row.DisplayName}, nil
}

// userView is the narrow identity the share page needs.
type userView struct {
	ID          string
	Handle      string
	DisplayName string
}

func (s *Server) shareStats(ctx context.Context, userID string) (*checkins.Passport, *checkins.Stats, error) {
	passport, err := s.Checkins.Passport(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	stats, err := s.Checkins.Stats(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	return passport, stats, nil
}

// shareCardData collects and maps the aggregates a card needs. The mapping
// lives here so internal/sharecard never imports internal/checkins.
func (s *Server) shareCardData(ctx context.Context, link *sharelinks.Link, owner *userView, passport *checkins.Passport, stats *checkins.Stats) (sharecard.Data, error) {
	data := sharecard.Data{
		Handle:        owner.Handle,
		DisplayName:   owner.DisplayName,
		Checkins:      passport.Totals.Checkins,
		Styles:        passport.Totals.Styles,
		Countries:     passport.Totals.Countries,
		VenueKinds:    passport.Totals.VenueKinds,
		CurrentStreak: stats.CurrentStreak,
		LongestStreak: stats.LongestStreak,
		UniqueDrinks:  stats.UniqueDrinks,
		Badges:        stats.Badges,
		Kind:          link.Kind,
		GeneratedAt:   time.Now().UTC(),
	}
	switch link.Kind {
	case "recap":
		year := shareRecapYear(link)
		data.Year = year
		recap, err := s.Checkins.Recap(ctx, owner.ID, year)
		if err != nil {
			return sharecard.Data{}, err
		}
		if recap != nil {
			if recap.Year > 0 {
				data.Year = recap.Year
			}
			data.UniqueDrinks = recap.Totals.UniqueDrinks
			data.Checkins = recap.Totals.Checkins
			data.Styles = recap.Totals.Styles
			data.Countries = recap.Totals.Countries
			data.LongestStreak = recap.Totals.LongestStreak
			if recap.TopVenue != nil {
				data.TopVenue = recap.TopVenue.Name
			}
			if len(recap.TopStyles) > 0 {
				data.TopStyle = recap.TopStyles[0].Name
			}
		}
	case "fingerprint":
		fingerprint, err := s.Checkins.Fingerprint(ctx, owner.ID)
		if err != nil {
			return sharecard.Data{}, err
		}
		if fingerprint != nil {
			data.Axes = shareCardAxes(fingerprint.Axes)
		}
	}
	return data, nil
}

// shareCardAxes maps the fingerprint onto at most five radar axes. A member
// with more flavour categories keeps the five strongest, in the order the
// service returned them so the pentagon stays stable between renders.
func shareCardAxes(axes []checkins.FingerprintAxis) []sharecard.Axis {
	if len(axes) > 5 {
		order := make([]int, len(axes))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool {
			return axes[order[a]].Score > axes[order[b]].Score
		})
		keep := make([]bool, len(axes))
		for _, i := range order[:5] {
			keep[i] = true
		}
		kept := make([]checkins.FingerprintAxis, 0, 5)
		for i, axis := range axes {
			if keep[i] {
				kept = append(kept, axis)
			}
		}
		axes = kept
	}
	out := make([]sharecard.Axis, 0, len(axes))
	for _, axis := range axes {
		out = append(out, sharecard.Axis{Label: axis.Label, Score: axis.Score})
	}
	return out
}

func shareDescription(view shareView) string {
	name := view.DisplayName
	if view.Handle != "" {
		name = "@" + view.Handle
	}
	switch view.Kind {
	case "streak":
		if view.CurrentStreak == 1 {
			return name + " is on a 1-day soda streak on Sodapop."
		}
		return name + " is on a " + strconv.Itoa(view.CurrentStreak) + "-day soda streak on Sodapop."
	case "recap":
		return name + "'s " + strconv.Itoa(view.HeadlineValue) + " in soda, recapped on Sodapop."
	case "fingerprint":
		return name + "'s flavour fingerprint, measured on Sodapop."
	}
	return name + " has logged " + strconv.Itoa(view.Checkins) + " soda check-ins on Sodapop."
}

// shareCreate mints a new link and sends the owner back to the page they used.
func (s *Server) shareCreate(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	if s.ShareLinks == nil {
		s.fail(w, r, errors.New("share links are not configured"))
		return
	}
	u := UserFromContext(r)
	kind := strings.TrimSpace(r.FormValue("kind"))
	back := safeBackPath(r, "/passport")
	if !sharelinks.ValidKind(kind) {
		http.Redirect(w, r, withQuery(back, "share_error", "invalid"), http.StatusFound)
		return
	}
	year := 0
	if raw := strings.TrimSpace(r.FormValue("year")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			http.Redirect(w, r, withQuery(back, "share_error", "invalid"), http.StatusFound)
			return
		}
		year = parsed
	}
	if kind == "recap" && year == 0 {
		year = time.Now().UTC().Year()
	}
	if s.Limiter != nil && !s.Limiter.Allow("share:"+u.ID, 20, time.Hour) {
		http.Error(w, "too many share links; try again later", http.StatusTooManyRequests)
		return
	}
	link, err := s.ShareLinks.CreateForYear(r.Context(), u.ID, kind, year)
	if err != nil {
		if errors.Is(err, sharelinks.ErrInvalidYear) {
			http.Redirect(w, r, withQuery(back, "share_error", "invalid"), http.StatusFound)
			return
		}
		s.fail(w, r, err)
		return
	}
	s.audit(r, audit.Entry{Action: "share.create", EntityType: "share_link", EntityID: link.ID, Summary: u.Handle + " created share link #" + link.ID + " (" + link.Kind + ")", HTTPStatus: http.StatusFound, Metadata: map[string]any{"kind": link.Kind, "year": link.Year}})
	http.Redirect(w, r, withQuery(back, "share", "/share/"+link.Token), http.StatusFound)
}

// shareRevoke revokes one of the signed-in user's links. The service scopes the
// update by user id, so an id guessed from elsewhere changes nothing.
func (s *Server) shareRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.csrfOK(w, r) {
		return
	}
	if s.ShareLinks == nil {
		s.fail(w, r, errors.New("share links are not configured"))
		return
	}
	u := UserFromContext(r)
	id := r.PathValue("id")
	if _, err := s.ShareLinks.Revoke(r.Context(), u.ID, id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, audit.Entry{Action: "share.revoke", EntityType: "share_link", EntityID: id, Summary: u.Handle + " revoked share link #" + id, HTTPStatus: http.StatusFound})
	http.Redirect(w, r, safeBackPath(r, "/passport"), http.StatusFound)
}

// shareLinkViews lists the owner's active links for the management panel.
func (s *Server) shareLinkViews(r *http.Request, userID string) []shareLinkView {
	if s.ShareLinks == nil {
		return nil
	}
	links, err := s.ShareLinks.ListForUser(r.Context(), userID, 20)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("list share links", "err", err)
		}
		return nil
	}
	views := make([]shareLinkView, 0, len(links))
	for _, link := range links {
		views = append(views, shareLinkView{
			ID:        link.ID,
			Kind:      link.Kind,
			KindLabel: shareKindLabel(link.Kind, link.Year),
			Year:      link.Year,
			URL:       s.absoluteURL(r, "/share/"+link.Token),
			CreatedOn: shareDate(link.CreatedAt),
		})
	}
	return views
}

func shareDate(value string) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return t.Format("2 Jan 2006")
}

// absoluteURL builds a crawler-safe absolute URL. Configured BaseURL wins so a
// reverse proxy and the site identity agree; otherwise the request host is used.
func (s *Server) absoluteURL(r *http.Request, path string) string {
	if base := strings.TrimRight(s.baseURL(), "/"); base != "" {
		return base + path
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	if r.Host == "" {
		return path
	}
	return scheme + "://" + r.Host + path
}

// safeBackPath accepts only a same-host absolute path from the Referer. It
// falls back to a known page instead of ever redirecting off-site.
func safeBackPath(r *http.Request, fallback string) string {
	ref := strings.TrimSpace(r.Header.Get("Referer"))
	if ref == "" {
		return fallback
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return fallback
	}
	if parsed.Host != "" && !strings.EqualFold(parsed.Host, r.Host) {
		return fallback
	}
	p := parsed.EscapedPath()
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return fallback
	}
	if parsed.RawQuery != "" {
		p += "?" + parsed.RawQuery
	}
	return p
}

func withQuery(target, key, value string) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := parsed.Query()
	q.Set(key, value)
	parsed.RawQuery = q.Encode()
	return parsed.RequestURI()
}

// shareNotice reads the post-create URL and any fixed error code from the
// query. The URL is only shown when it resolves to an active link owned by
// userID, so a crafted ?share= cannot make the page advertise somebody else's
// capability token.
func (s *Server) shareNotice(r *http.Request, userID string) (string, string) {
	shareURL := strings.TrimSpace(r.URL.Query().Get("share"))
	if !strings.HasPrefix(shareURL, "/share/") || strings.Contains(shareURL, "..") {
		shareURL = ""
	}
	if shareURL != "" && !s.ownsShareURL(r.Context(), userID, shareURL) {
		shareURL = ""
	}
	message := ""
	switch r.URL.Query().Get("share_error") {
	case "invalid":
		message = "Choose a valid share card to continue."
	}
	return shareURL, message
}

// ownsShareURL reports whether path names an active capability link belonging
// to userID. Unknown, revoked, and foreign tokens all return false.
func (s *Server) ownsShareURL(ctx context.Context, userID, path string) bool {
	if s.ShareLinks == nil {
		return false
	}
	token := strings.TrimPrefix(path, "/share/")
	if token == "" || strings.ContainsAny(token, "/?#") {
		return false
	}
	link, err := s.ShareLinks.Resolve(ctx, token)
	if err != nil {
		return false
	}
	return link.UserID == userID
}
