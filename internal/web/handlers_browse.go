package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sodapop/internal/catalog"
)

// browseDrinksPage renders the catalog browse grid with its filter state.
func (s *Server) browseDrinksPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	f := catalog.BrowseFilter{
		Style:        q.Get("style"),
		Brand:        q.Get("brand"),
		Flavour:      q.Get("flavour"),
		Status:       q.Get("status"),
		Sort:         q.Get("sort"),
		CaffeineFree: q.Get("caffeine_free") == "1",
		SugarFree:    q.Get("sugar_free") == "1",
		Page:         page,
	}
	res, err := s.Catalog.BrowseDrinks(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	total := "No sodas match these filters."
	if n := len(res.Drinks); n > 0 {
		total = fmt.Sprintf("%d sodas", n)
		if page > 1 {
			total = fmt.Sprintf("%d sodas · page %d", n, page)
		}
	}
	// Suggestions for the filter fields. A failed lookup only costs the
	// datalist options, never the catalog page.
	brands, _ := s.Catalog.ListBrands(r.Context())
	styles, _ := s.Catalog.ListStyles(r.Context())
	flavours, _ := s.Catalog.ListFlavours(r.Context())
	firstURL, prevURL, nextURL := "", "", ""
	if page > 1 {
		firstURL = browsePageURL(f, 1)
		prevURL = browsePageURL(f, page-1)
	}
	if res.HasNext {
		nextURL = browsePageURL(f, page+1)
	}
	s.render(w, r, http.StatusOK, "browse", map[string]any{
		"Title": "Drinks",
		"Mode":  "drinks",
		"Filters": map[string]any{
			"Style":        f.Style,
			"Brand":        f.Brand,
			"Flavour":      f.Flavour,
			"Status":       f.Status,
			"Sort":         f.Sort,
			"Page":         page,
			"CaffeineFree": f.CaffeineFree,
			"SugarFree":    f.SugarFree,
		},
		"BrandOptions":   brandFilterOptions(brands),
		"StyleOptions":   styleFilterOptions(styles),
		"FlavourOptions": flavourFilterOptions(flavours),
		"ActiveFilters":  browseActiveFilters(f, brands, styles, flavours),
		"Drinks":         res.Drinks,
		"HasNext":        res.HasNext,
		"NextPage":       page + 1,
		"FirstURL":       firstURL,
		"PrevURL":        prevURL,
		"NextURL":        nextURL,
		"Count":          len(res.Drinks),
		"TotalLabel":     total,
	})
}

// catalogFilterOption is one suggestion in a slug filter field.
type catalogFilterOption struct {
	Slug string
	Name string
}

func brandFilterOptions(brands []catalog.BrandSummary) []catalogFilterOption {
	out := make([]catalogFilterOption, 0, len(brands))
	for _, b := range brands {
		out = append(out, catalogFilterOption{Slug: b.Slug, Name: b.Name})
	}
	return out
}

func styleFilterOptions(styles []catalog.StyleSummary) []catalogFilterOption {
	out := []catalogFilterOption{}
	for _, st := range styles {
		out = append(out, catalogFilterOption{Slug: st.Slug, Name: st.Name})
		for _, child := range st.Children {
			out = append(out, catalogFilterOption{Slug: child.Slug, Name: child.Name})
		}
	}
	return out
}

func flavourFilterOptions(flavours []catalog.FlavourSummary) []catalogFilterOption {
	out := make([]catalogFilterOption, 0, len(flavours))
	for _, f := range flavours {
		out = append(out, catalogFilterOption{Slug: f.Slug, Name: f.Name})
	}
	return out
}

// browseActiveFilter is one removable pill above the result grid.
type browseActiveFilter struct {
	Label     string
	RemoveURL string
}

// browseActiveFilters turns the applied query parameters into readable pills
// whose links drop exactly one condition and return to page one. The labels use
// catalog names where the slug resolves, falling back to a title-cased slug.
func browseActiveFilters(f catalog.BrowseFilter, brands []catalog.BrandSummary, styles []catalog.StyleSummary, flavours []catalog.FlavourSummary) []browseActiveFilter {
	brandNames := map[string]string{}
	for _, b := range brands {
		brandNames[b.Slug] = b.Name
	}
	styleNames := map[string]string{}
	for _, st := range styles {
		styleNames[st.Slug] = st.Name
		for _, child := range st.Children {
			styleNames[child.Slug] = child.Name
		}
	}
	flavourNames := map[string]string{}
	for _, fl := range flavours {
		flavourNames[fl.Slug] = fl.Name
	}
	nameOr := func(names map[string]string, slug string) string {
		if name, ok := names[slug]; ok && name != "" {
			return name
		}
		return titleCase(strings.ReplaceAll(slug, "-", " "))
	}

	out := []browseActiveFilter{}
	add := func(label string, clear func(*catalog.BrowseFilter)) {
		next := f
		clear(&next)
		next.Page = 1
		out = append(out, browseActiveFilter{Label: label, RemoveURL: browsePageURL(next, 1)})
	}
	if f.Style != "" {
		add("Style · "+nameOr(styleNames, f.Style), func(next *catalog.BrowseFilter) { next.Style = "" })
	}
	if f.Brand != "" {
		add("Brand · "+nameOr(brandNames, f.Brand), func(next *catalog.BrowseFilter) { next.Brand = "" })
	}
	if f.Flavour != "" {
		add("Flavour · "+nameOr(flavourNames, f.Flavour), func(next *catalog.BrowseFilter) { next.Flavour = "" })
	}
	if f.Status != "" {
		add("Status · "+LifecycleLabel(f.Status), func(next *catalog.BrowseFilter) { next.Status = "" })
	}
	if f.CaffeineFree {
		add("Caffeine free", func(next *catalog.BrowseFilter) { next.CaffeineFree = false })
	}
	if f.SugarFree {
		add("Sugar free", func(next *catalog.BrowseFilter) { next.SugarFree = false })
	}
	if f.Sort == "rated" || f.Sort == "newest" {
		label := "Newest"
		if f.Sort == "rated" {
			label = "Top rated"
		}
		add("Sort · "+label, func(next *catalog.BrowseFilter) { next.Sort = "" })
	}
	return out
}

// browsePageURL rebuilds /drinks for another page while carrying the active
// filters, so paging never silently drops a narrowing.
func browsePageURL(f catalog.BrowseFilter, page int) string {
	v := url.Values{}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if s := strings.TrimSpace(f.Style); s != "" {
		v.Set("style", s)
	}
	if s := strings.TrimSpace(f.Brand); s != "" {
		v.Set("brand", s)
	}
	if s := strings.TrimSpace(f.Flavour); s != "" {
		v.Set("flavour", s)
	}
	if s := strings.TrimSpace(f.Status); s != "" {
		v.Set("status", s)
	}
	if s := strings.TrimSpace(f.Sort); s != "" {
		v.Set("sort", s)
	}
	if f.CaffeineFree {
		v.Set("caffeine_free", "1")
	}
	if f.SugarFree {
		v.Set("sugar_free", "1")
	}
	if encoded := v.Encode(); encoded != "" {
		return "/drinks?" + encoded
	}
	return "/drinks"
}

// browseBrandsPage lists every brand with its drink count.
func (s *Server) browseBrandsPage(w http.ResponseWriter, r *http.Request) {
	brands, err := s.Catalog.ListBrands(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "browse", map[string]any{
		"Title":  "Brands",
		"Mode":   "brands",
		"Brands": brands,
	})
}

// brandPage shows one brand and its drinks.
func (s *Server) brandPage(w http.ResponseWriter, r *http.Request) {
	b, err := s.Catalog.GetBrand(r.Context(), r.PathValue("slug"))
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			s.render(w, r, http.StatusNotFound, "error", map[string]any{
				"Title":   "Not found",
				"Message": "That brand is not in the catalog yet.",
			})
			return
		}
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "brand", map[string]any{
		"Title":       b.Name,
		"Name":        b.Name,
		"Slug":        b.Slug,
		"Description": b.Description,
		"Drinks":      b.Drinks,
		"Count":       b.Count,
	})
}

// browseStylesPage lists style families with their children.
func (s *Server) browseStylesPage(w http.ResponseWriter, r *http.Request) {
	styles, err := s.Catalog.ListStyles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "browse", map[string]any{
		"Title":  "Styles",
		"Mode":   "styles",
		"Styles": styles,
	})
}

// stylePage shows one style, its parent, children and drinks.
func (s *Server) stylePage(w http.ResponseWriter, r *http.Request) {
	st, err := s.Catalog.GetStyle(r.Context(), r.PathValue("slug"))
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			s.render(w, r, http.StatusNotFound, "error", map[string]any{
				"Title":   "Not found",
				"Message": "That style is not in the catalog yet.",
			})
			return
		}
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "style", map[string]any{
		"Title":       st.Name,
		"Name":        st.Name,
		"Slug":        st.Slug,
		"Description": st.Description,
		"ParentName":  st.ParentName,
		"Children":    st.Children,
		"Drinks":      st.Drinks,
		"Count":       st.Count,
	})
}

// randomDrink sends the member to one currently produced soda. It is a small
// discovery affordance on the catalog, never an API collection endpoint.
func (s *Server) randomDrink(w http.ResponseWriter, r *http.Request) {
	slug, err := s.Catalog.RandomDrinkSlug(r.Context())
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			http.Redirect(w, r, "/drinks", http.StatusFound)
			return
		}
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/drinks/"+url.PathEscape(slug), http.StatusFound)
}

// dropsPage shows limited, seasonal and discontinued sodas.
func (s *Server) dropsPage(w http.ResponseWriter, r *http.Request) {
	drops, err := s.Catalog.BrowseDrops(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "drops", map[string]any{
		"Title":        "Drops",
		"Limited":      drops.Limited,
		"Seasonal":     drops.Seasonal,
		"Discontinued": drops.Discontinued,
	})
}
