package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"time"

	"sodapop/internal/audit"
	"sodapop/internal/auth"
)

// MCP write tools call the existing HTTP handlers directly with the
// authenticated personal token. Each spec mirrors the REST route's middleware
// (scope, verified email, rate-limit bucket, admin check) and then delegates to
// the same handler so ownership, validation and side effects stay identical.

type mcpPathArg struct {
	Arg  string
	Name string
}

type mcpMultipartSpec struct {
	FileField    string
	MaxBytes     int
	FileRequired bool
}

type mcpWriteSpec struct {
	Name        string
	Description string
	Method      string
	Path        string
	PathArgs    []mcpPathArg
	Static      map[string]string
	Body        bool
	Multipart   *mcpMultipartSpec
	Scope       string
	Verified    bool
	Strict      bool
	Admin       bool
	Props       map[string]any
	Required    []string
	Handler     func(*Server, http.ResponseWriter, *http.Request, *auth.APIToken) error
}

func mcpP(typ, desc string, extra ...map[string]any) map[string]any {
	p := map[string]any{"type": typ, "description": desc}
	for _, e := range extra {
		for k, v := range e {
			p[k] = v
		}
	}
	return p
}

func mcpEnum(desc string, vals ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": vals}
}

func mcpConstraints(min, max *float64) map[string]any {
	m := map[string]any{}
	if min != nil {
		m["minimum"] = *min
	}
	if max != nil {
		m["maximum"] = *max
	}
	return m
}

func mcpWriteToolDefinitions() []map[string]any {
	specs := mcpWriteSpecs()
	out := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		props := map[string]any{}
		for k, v := range sp.Props {
			props[k] = v
		}
		def := map[string]any{
			"name":        sp.Name,
			"description": sp.Description,
			"inputSchema": mcpInputSchema(props, sp.Required...),
			"annotations": map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": strings.HasPrefix(sp.Name, "delete_") || strings.HasPrefix(sp.Name, "remove_") || strings.HasPrefix(sp.Name, "revoke_") || strings.HasPrefix(sp.Name, "unblock_") || strings.HasPrefix(sp.Name, "unfollow_"),
			},
		}
		out = append(out, def)
	}
	return out
}

func mcpWriteSpecByName(name string) (mcpWriteSpec, bool) {
	for _, sp := range mcpWriteSpecs() {
		if sp.Name == name {
			return sp, true
		}
	}
	return mcpWriteSpec{}, false
}

func mcpWriteSpecs() []mcpWriteSpec {
	pStr := func(desc string) map[string]any { return mcpP("string", desc) }
	pInt := func(desc string) map[string]any { return mcpP("integer", desc) }
	pNum := func(desc string) map[string]any { return mcpP("number", desc) }
	pBool := func(desc string) map[string]any { return mcpP("boolean", desc) }
	idProp := func() map[string]any { return pStr("Resource ID.") }
	handleProp := func() map[string]any { return pStr("User handle (with or without @).") }
	imageBase64 := func() map[string]any { return pStr("Base64-encoded image bytes (JPEG, PNG, WebP or GIF).") }
	filenameProp := func() map[string]any { return pStr("Original filename for the uploaded image.") }
	contentTypeProp := func() map[string]any { return pStr("MIME type of the uploaded image.") }

	return []mcpWriteSpec{
		// Check-ins.
		{
			Name: "create_checkin", Description: "Create a check-in for the token owner. Accepts the same fields as POST /api/v1/checkins, plus an optional base64 image.",
			Method: http.MethodPost, Path: "/api/v1/checkins", Body: true,
			Multipart: &mcpMultipartSpec{FileField: "image", MaxBytes: 25 << 20},
			Scope:     "write", Verified: true, Handler: (*Server).createCheckin,
			Required: []string{"drink_id"},
			Props: map[string]any{
				"drink_id": pInt("Catalog drink ID."), "venue_id": pInt("Optional venue ID."),
				"rating":  pNum("Rating in stars (0-5, quarter-star increments)."),
				"serving": pStr("Serving form."), "prep_method": pStr("Preparation method."),
				"prep_note": pStr("Preparation note."), "note": pStr("Tasting note."),
				"visibility":      mcpEnum("Visibility.", "public", "friends", "private"),
				"idempotency_key": pStr("Idempotency key."),
				"lat":             pNum("Latitude."), "lng": pNum("Longitude."),
				"friend_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Friend user IDs to tag."},
				"at_home":     pBool("Whether the check-in was at home."),
				"price_cents": pInt("Price in minor units."), "price_currency": pStr("Currency code."),
				"image_base64": imageBase64(), "filename": filenameProp(), "content_type": contentTypeProp(),
			},
		},
		{
			Name: "update_checkin", Description: "Update an owned check-in inside the 24-hour edit window. Omitted fields are left unchanged; null clears optional fields.",
			Method: http.MethodPatch, Path: "/api/v1/checkins/{id}", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).updateCheckin, Required: []string{"id"},
			Props: map[string]any{
				"id": idProp(), "rating": pInt("Rating in quarter-stars (0-20), or null to clear."),
				"serving": pStr("Serving form."), "prep_method": pStr("Preparation method."),
				"prep_note": pStr("Preparation note."), "note": pStr("Tasting note."),
				"venue_id":       pInt("Venue ID, or null to clear."),
				"visibility":     mcpEnum("Visibility.", "public", "friends", "private"),
				"price_cents":    pInt("Price in minor units, or null to clear."),
				"price_currency": pStr("Currency code."),
			},
		},
		{
			Name: "delete_checkin", Description: "Delete an owned check-in.",
			Method: http.MethodDelete, Path: "/api/v1/checkins/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).deleteCheckin, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},
		{
			Name: "toast_checkin", Description: "Toast a visible check-in.",
			Method: http.MethodPost, Path: "/api/v1/checkins/{id}/toast",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).toast, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},
		{
			Name: "untoast_checkin", Description: "Remove a toast from a check-in.",
			Method: http.MethodDelete, Path: "/api/v1/checkins/{id}/toast",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).untoast, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},
		{
			Name: "bookmark_checkin", Description: "Bookmark a visible check-in for the token owner.",
			Method: http.MethodPost, Path: "/api/v1/checkins/{id}/save",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).bookmarkCheckin, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},
		{
			Name: "unbookmark_checkin", Description: "Remove a bookmark from a check-in.",
			Method: http.MethodDelete, Path: "/api/v1/checkins/{id}/save",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).unbookmarkCheckin, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},

		// Comments.
		{
			Name: "create_comment", Description: "Add a comment to a visible check-in.",
			Method: http.MethodPost, Path: "/api/v1/checkins/{id}/comments", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).createComment, Required: []string{"id", "body"},
			Props: map[string]any{"id": idProp(), "body": pStr("Comment text.")},
		},
		{
			Name: "update_comment", Description: "Rewrite a comment authored by the token owner.",
			Method: http.MethodPatch, Path: "/api/v1/comments/{id}", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).updateComment, Required: []string{"id", "body"},
			Props: map[string]any{"id": idProp(), "body": pStr("New comment text.")},
		},
		{
			Name: "delete_comment", Description: "Delete a comment authored by the token owner (admins may delete any).",
			Method: http.MethodDelete, Path: "/api/v1/comments/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).deleteComment, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},

		// Reports.
		{
			Name: "create_report", Description: "File a moderation report against a check-in, comment or user.",
			Method: http.MethodPost, Path: "/api/v1/reports", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).createReport,
			Required: []string{"entity"},
			Props: map[string]any{
				"entity":  mcpEnum("Report target type.", "checkin", "comment", "user"),
				"id":      pStr("Target check-in or comment ID."),
				"handle":  pStr("Target handle for a user report."),
				"reason":  mcpEnum("Reason category.", "spam", "harassment", "hate", "sexual", "violence", "self-harm", "other"),
				"details": pStr("Optional details (max 1000 characters)."),
			},
		},

		// Friends, follows and blocks.
		{
			Name: "request_friend", Description: "Send a friend request to another member.",
			Method: http.MethodPost, Path: "/api/v1/friends/requests", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).requestFriend, Required: []string{"handle"},
			Props: map[string]any{"handle": handleProp()},
		},
		{
			Name: "accept_friend", Description: "Accept an incoming friend request.",
			Method: http.MethodPost, Path: "/api/v1/friends/requests/{id}/accept",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).acceptFriend, Required: []string{"id"},
			Props: map[string]any{"id": pStr("Friend request ID.")},
		},
		{
			Name: "remove_friend", Description: "Remove a friend.",
			Method: http.MethodDelete, Path: "/api/v1/friends/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).removeFriend, Required: []string{"id"},
			Props: map[string]any{"id": pStr("Friend user ID.")},
		},
		{
			Name: "follow_user", Description: "Follow another member.",
			Method: http.MethodPost, Path: "/api/v1/users/{handle}/follow",
			PathArgs: []mcpPathArg{{"handle", "handle"}}, Scope: "write", Verified: true,
			Handler: (*Server).followUser, Required: []string{"handle"},
			Props: map[string]any{"handle": handleProp()},
		},
		{
			Name: "unfollow_user", Description: "Unfollow another member.",
			Method: http.MethodDelete, Path: "/api/v1/users/{handle}/follow",
			PathArgs: []mcpPathArg{{"handle", "handle"}}, Scope: "write", Verified: true,
			Handler: (*Server).unfollowUser, Required: []string{"handle"},
			Props: map[string]any{"handle": handleProp()},
		},
		{
			Name: "block_user", Description: "Block another member.",
			Method: http.MethodPost, Path: "/api/v1/users/{handle}/block",
			PathArgs: []mcpPathArg{{"handle", "handle"}}, Scope: "write", Verified: true,
			Handler: (*Server).blockUser, Required: []string{"handle"},
			Props: map[string]any{"handle": handleProp()},
		},
		{
			Name: "unblock_user", Description: "Unblock another member.",
			Method: http.MethodDelete, Path: "/api/v1/users/{handle}/block",
			PathArgs: []mcpPathArg{{"handle", "handle"}}, Scope: "write", Verified: true,
			Handler: (*Server).unblockUser, Required: []string{"handle"},
			Props: map[string]any{"handle": handleProp()},
		},

		// Lists.
		{
			Name: "create_list", Description: "Create an owner-scoped drink list.",
			Method: http.MethodPost, Path: "/api/v1/lists", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).createList, Required: []string{"name"},
			Props: map[string]any{
				"name": pStr("List name."), "description": pStr("List description."),
				"visibility": mcpEnum("Visibility.", "public", "friends", "private"),
			},
		},
		{
			Name: "update_list", Description: "Update an owned, non-system list.",
			Method: http.MethodPatch, Path: "/api/v1/lists/{id}", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).updateList, Required: []string{"id"},
			Props: map[string]any{
				"id": idProp(), "name": pStr("List name."), "description": pStr("List description."),
				"visibility": mcpEnum("Visibility.", "public", "friends", "private"),
			},
		},
		{
			Name: "delete_list", Description: "Delete an owned, non-system list and its items.",
			Method: http.MethodDelete, Path: "/api/v1/lists/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).deleteList, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},
		{
			Name: "add_list_item", Description: "Add a drink to an owned list by ID or slug.",
			Method: http.MethodPost, Path: "/api/v1/lists/{id}/items", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).addListItem, Required: []string{"id"},
			Props: map[string]any{
				"id": idProp(), "drink_id": pInt("Drink ID."), "slug": pStr("Drink slug."), "note": pStr("Note."),
			},
		},
		{
			Name: "remove_list_item", Description: "Remove a drink from an owned list.",
			Method: http.MethodDelete, Path: "/api/v1/lists/{id}/items/{drink_id}",
			PathArgs: []mcpPathArg{{"id", "id"}, {"drink_id", "drink_id"}}, Scope: "write", Verified: true,
			Handler: (*Server).removeListItem, Required: []string{"id", "drink_id"},
			Props: map[string]any{"id": idProp(), "drink_id": pInt("Drink ID.")},
		},

		// Saved searches.
		{
			Name: "create_saved_search", Description: "Save a standing search for the token owner.",
			Method: http.MethodPost, Path: "/api/v1/me/searches", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).createSavedSearch, Required: []string{"name"},
			Props: map[string]any{
				"name": pStr("Search name."), "query": pStr("Search query."),
				"beverage_type": pStr("Beverage type filter."), "style_slug": pStr("Style slug filter."),
				"brand_slug": pStr("Brand slug filter."), "flavour_slug": pStr("Flavour slug filter."),
				"caffeine_free": pBool("Only caffeine-free drinks."), "sugar_free": pBool("Only sugar-free drinks."),
				"notify_drops": pBool("Notify when new matching drinks appear."),
			},
		},
		{
			Name: "delete_saved_search", Description: "Delete an owned saved search.",
			Method: http.MethodDelete, Path: "/api/v1/me/searches/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).deleteSavedSearch, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},

		// Mixes.
		{
			Name: "create_mix", Description: "Publish a mix of 2-6 catalog drinks.",
			Method: http.MethodPost, Path: "/api/v1/mix", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).createMix, Required: []string{"name", "components"},
			Props: map[string]any{
				"name": pStr("Mix name."), "notes": pStr("Notes."),
				"visibility": mcpEnum("Visibility.", "public", "friends", "private"),
				"components": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"drink_id": pInt("Drink ID."), "parts": pInt("Parts."), "volume_ml": pInt("Volume in millilitres."),
						},
						"required":             []string{"drink_id"},
						"additionalProperties": false,
					},
				},
			},
		},

		// Venues.
		{
			Name: "create_venue", Description: "Create or promote a venue.",
			Method: http.MethodPost, Path: "/api/v1/venues", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).createVenue, Required: []string{"name"},
			Props: map[string]any{
				"name": pStr("Venue name."), "kind": pStr("Venue kind."),
				"address": pStr("Street address."), "city": pStr("City."), "region": pStr("Region."),
				"country": pStr("Country."), "lat": pNum("Latitude."), "lng": pNum("Longitude."),
				"website":           pStr("Website URL."),
				"external_provider": pStr("External provider name (promotion)."),
				"external_id":       pStr("External provider place ID (promotion)."),
			},
		},
		{
			Name: "save_venue", Description: "Save a venue for the token owner.",
			Method: http.MethodPost, Path: "/api/v1/venues/{id}/save",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).saveVenue, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Venue ID.")},
		},
		{
			Name: "unsave_venue", Description: "Remove a saved venue.",
			Method: http.MethodDelete, Path: "/api/v1/venues/{venueID}/{target}",
			PathArgs: []mcpPathArg{{"id", "venueID"}}, Static: map[string]string{"target": "save"},
			Scope: "write", Verified: true, Handler: (*Server).venueDelete, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Venue ID.")},
		},
		{
			Name: "upload_venue_media", Description: "Upload a venue photo or menu image (base64).",
			Method: http.MethodPost, Path: "/api/v1/venues/{id}/media",
			PathArgs:  []mcpPathArg{{"id", "id"}},
			Multipart: &mcpMultipartSpec{FileField: "image", MaxBytes: 25 << 20, FileRequired: true},
			Scope:     "write", Verified: true, Handler: (*Server).uploadVenueMedia, Required: []string{"id", "image_base64"},
			Props: map[string]any{
				"id": pInt("Venue ID."), "kind": pStr("Media kind (photo or menu)."), "label": pStr("Media label."),
				"image_base64": imageBase64(), "filename": filenameProp(), "content_type": contentTypeProp(),
			},
		},
		{
			Name: "delete_venue_media", Description: "Delete a venue photo or menu owned by the token owner (admins may delete any).",
			Method: http.MethodDelete, Path: "/api/v1/venues/{venueID}/{target}",
			PathArgs: []mcpPathArg{{"id", "target"}}, Static: map[string]string{"venueID": "media"},
			Scope: "write", Verified: true, Handler: (*Server).venueDelete, Required: []string{"id"},
			Props: map[string]any{"id": pStr("Venue media ID.")},
		},
		{
			Name: "add_venue_shelf_report", Description: "Record that the token owner saw a drink at a venue.",
			Method: http.MethodPost, Path: "/api/v1/venues/{id}/shelf", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).venueShelfPost, Required: []string{"id", "drink_slug"},
			Props: map[string]any{
				"id": pInt("Venue ID."), "drink_slug": pStr("Drink slug."),
				"price_cents": pInt("Price in minor units (0-100000)."), "currency": pStr("Currency code."),
				"note": pStr("Note (max 140 characters)."), "seen_at": pStr("RFC 3339 timestamp (default now)."),
			},
		},
		{
			Name: "delete_venue_shelf_report", Description: "Retract the token owner's venue shelf report.",
			Method: http.MethodDelete, Path: "/api/v1/venues/{id}/shelf/{report_id}",
			PathArgs: []mcpPathArg{{"id", "id"}, {"report_id", "report_id"}}, Scope: "write", Verified: true,
			Handler: (*Server).venueShelfDelete, Required: []string{"id", "report_id"},
			Props: map[string]any{"id": pInt("Venue ID."), "report_id": pStr("Shelf report ID.")},
		},

		// Catalog contributions and gallery.
		{
			Name: "create_drink", Description: "Create a provisional catalog drink.",
			Method: http.MethodPost, Path: "/api/v1/drinks", Body: true,
			Scope: "write", Verified: true, Strict: true, Handler: (*Server).createDrink, Required: []string{"name"},
			Props: map[string]any{
				"name": pStr("Drink name."), "brand": pStr("Brand name."), "style_slug": pStr("Style slug."),
				"container": pStr("Container type."), "beverage_type": pStr("Beverage type."),
				"abv_percent": pNum("ABV percent."), "volume_ml": pInt("Volume in millilitres."),
				"sweetener": pStr("Sweetener."), "carbonation": pStr("Carbonation."), "acid": pStr("Acid."),
				"barcode": pStr("GTIN barcode."), "description": pStr("Description."),
			},
		},
		{
			Name: "contribute_barcode", Description: "Attach a member-supplied barcode to a drink.",
			Method: http.MethodPost, Path: "/api/v1/drinks/{slug}/barcodes", Body: true,
			PathArgs: []mcpPathArg{{"slug", "slug"}},
			Scope:    "write", Verified: true, Strict: true, Handler: (*Server).contributeBarcode,
			Required: []string{"slug", "gtin"},
			Props:    map[string]any{"slug": pStr("Drink slug."), "gtin": pStr("GTIN-8/12/13/14 barcode."), "symbology": pStr("Barcode symbology.")},
		},
		{
			Name: "upload_drink_image", Description: "Upload a gallery image for a drink (base64).",
			Method: http.MethodPost, Path: "/api/v1/drinks/{slug}/images",
			PathArgs:  []mcpPathArg{{"slug", "slug"}},
			Multipart: &mcpMultipartSpec{FileField: "image", MaxBytes: 25 << 20, FileRequired: true},
			Scope:     "write", Verified: true, Handler: (*Server).uploadDrinkImage,
			Required: []string{"slug", "image_base64"},
			Props: map[string]any{
				"slug": pStr("Drink slug."), "attribution": pStr("Image attribution."),
				"image_base64": imageBase64(), "filename": filenameProp(), "content_type": contentTypeProp(),
			},
		},
		{
			Name: "set_drink_image_primary", Description: "Promote a drink gallery image to primary (admin only).",
			Method: http.MethodPost, Path: "/api/v1/drinks/images/{id}/primary",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Admin: true,
			Handler: (*Server).setDrinkImagePrimary, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Drink image ID.")},
		},
		{
			Name: "delete_drink_image", Description: "Delete a drink gallery image (admin only).",
			Method: http.MethodDelete, Path: "/api/v1/drinks/images/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Admin: true,
			Handler: (*Server).deleteDrinkImage, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Drink image ID.")},
		},

		// Account settings and devices.
		{
			Name: "update_settings", Description: "Update the token owner's profile and preferences (same fields as PATCH /api/v1/me/settings).",
			Method: http.MethodPatch, Path: "/api/v1/me/settings", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).meSettingsPatch,
			Props: map[string]any{
				"display_name": pStr("Display name."), "bio": pStr("Bio."),
				"theme":        mcpEnum("Theme.", "system", "light", "dark"),
				"units":        mcpEnum("Units.", "metric", "imperial"),
				"email_weekly": pBool("Weekly digest email."), "email_friend_req": pBool("Friend request emails."),
				"push_enabled": pBool("Push enabled."), "friend_checkin_alerts": pBool("Friend check-in alerts."),
				"public_profile": pBool("Public profile opt-in."), "analytics_opt_out": pBool("Analytics opt-out."),
				"caffeine_bedtime":   pStr("Bedtime clock such as 21:30."),
				"default_visibility": mcpEnum("Default check-in visibility.", "public", "friends", "private"),
			},
		},
		{
			Name: "set_avatar", Description: "Upload and set the token owner's avatar (base64, max 5 MiB).",
			Method: http.MethodPost, Path: "/api/v1/me/avatar",
			Multipart: &mcpMultipartSpec{FileField: "avatar", MaxBytes: 5 << 20, FileRequired: true},
			Scope:     "write", Verified: true, Handler: (*Server).meAvatarPut,
			Required: []string{"image_base64"},
			Props: map[string]any{
				"image_base64": imageBase64(), "filename": filenameProp(), "content_type": contentTypeProp(),
			},
		},
		{
			Name: "delete_avatar", Description: "Remove the token owner's avatar.",
			Method: http.MethodDelete, Path: "/api/v1/me/avatar",
			Scope: "write", Verified: true, Handler: (*Server).meAvatarDelete,
			Props: map[string]any{},
		},
		{
			Name: "set_favourite_drink", Description: "Pin a favourite drink on the token owner's profile.",
			Method: http.MethodPut, Path: "/api/v1/me/favourite-drink", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).meFavouriteDrinkPut, Required: []string{"drink_id"},
			Props: map[string]any{"drink_id": pInt("Drink ID.")},
		},
		{
			Name: "clear_favourite_drink", Description: "Clear the pinned favourite drink.",
			Method: http.MethodDelete, Path: "/api/v1/me/favourite-drink",
			Scope: "write", Verified: true, Handler: (*Server).meFavouriteDrinkDelete,
			Props: map[string]any{},
		},
		{
			Name: "register_push_device", Description: "Register a push notification device for the token owner.",
			Method: http.MethodPost, Path: "/api/v1/me/push/devices", Body: true,
			Scope: "write", Verified: true, Strict: true, Handler: (*Server).pushDeviceRegister,
			Required: []string{"token", "platform"},
			Props:    map[string]any{"token": pStr("Device push token."), "platform": pStr("Device platform.")},
		},
		{
			Name: "unregister_push_device", Description: "Unregister a push notification device owned by the token owner.",
			Method: http.MethodDelete, Path: "/api/v1/me/push/devices", Body: true,
			Scope: "write", Verified: true, Strict: true, Handler: (*Server).pushDeviceUnregister,
			Required: []string{"token"},
			Props:    map[string]any{"token": pStr("Device push token.")},
		},
		{
			Name: "revoke_session", Description: "Revoke one browser session owned by the token owner.",
			Method: http.MethodDelete, Path: "/api/v1/me/sessions/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true,
			Handler: (*Server).meSessionsRevoke, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Session ID.")},
		},
		{
			Name: "revoke_all_sessions", Description: "Revoke all browser sessions of the token owner.",
			Method: http.MethodDelete, Path: "/api/v1/me/sessions",
			Scope: "write", Verified: true, Handler: (*Server).meSessionsRevokeAll,
			Props: map[string]any{},
		},
		{
			Name: "update_wishlist_alerts", Description: "Update wishlist alert preferences.",
			Method: http.MethodPut, Path: "/api/v1/me/wishlist/alerts", Body: true,
			Scope: "write", Verified: true, Handler: (*Server).meWishlistAlertsPut,
			Props: map[string]any{
				"friend_checkins": pBool("Alert on friend check-ins."),
				"venue_shelf":     pBool("Alert on venue shelf sightings."),
			},
		},
		{
			Name: "mark_notifications_read", Description: "Mark one notification or all notifications as read.",
			Method: http.MethodPost, Path: "/api/v1/notifications/read", Body: true,
			Scope: "write", Verified: false, Handler: (*Server).notificationsRead,
			Props: map[string]any{"id": pStr("Notification ID; omit to mark all as read.")},
		},

		// AI drafts.
		{
			Name: "create_ai_draft", Description: "Start an AI drink draft session.",
			Method: http.MethodPost, Path: "/api/v1/ai/drafts", Body: true,
			Scope: "write", Verified: true, Strict: true, Handler: (*Server).aiDraft,
			Props: map[string]any{"notes": pStr("Initial notes."), "barcode": pStr("Optional barcode."), "session_id": pStr("Optional session id.")},
		},
		{
			Name: "ai_draft_message", Description: "Append a message to an owned AI draft session.",
			Method: http.MethodPost, Path: "/api/v1/ai/drafts/{id}/messages", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Strict: true,
			Handler: (*Server).aiDraftMessage, Required: []string{"id", "content"},
			Props: map[string]any{"id": idProp(), "content": pStr("Message content.")},
		},
		{
			Name: "ai_draft_revise", Description: "Ask the AI to revise an owned draft session.",
			Method: http.MethodPost, Path: "/api/v1/ai/drafts/{id}/revise", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Strict: true,
			Handler: (*Server).aiDraftRevise, Required: []string{"id", "instruction"},
			Props: map[string]any{"id": idProp(), "instruction": pStr("Revision instruction.")},
		},
		{
			Name: "ai_draft_commit", Description: "Commit an owned AI draft as a provisional drink.",
			Method: http.MethodPost, Path: "/api/v1/ai/drafts/{id}/commit",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Strict: true,
			Handler: (*Server).aiDraftCommit, Required: []string{"id"},
			Props: map[string]any{"id": idProp()},
		},

		// AI administration (never returns raw API keys; external test calls excluded).
		{
			Name: "list_ai_endpoints", Description: "List configured AI endpoints (admin only; API keys stay masked).",
			Method: http.MethodGet, Path: "/api/v1/admin/ai-endpoints",
			Scope: "read", Verified: false, Admin: true, Handler: (*Server).adminAIEndpointsList,
			Props: map[string]any{},
		},
		{
			Name: "create_ai_endpoint", Description: "Create an AI endpoint (admin only; API key is stored encrypted and only ever returned masked).",
			Method: http.MethodPost, Path: "/api/v1/admin/ai-endpoints", Body: true,
			Scope: "write", Verified: true, Strict: true, Admin: true, Handler: (*Server).adminAIEndpointsCreate,
			Required: []string{"name", "type", "base_url", "model"},
			Props: map[string]any{
				"name": pStr("Endpoint name."), "type": pStr("Endpoint type."), "base_url": pStr("Base URL."),
				"api_key": pStr("API key (write-only; never returned)."), "clear_api_key": pBool("Clear the stored API key."),
				"model": pStr("Model name."), "tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags."},
				"enabled": pBool("Enabled."), "temperature": pNum("Sampling temperature."),
				"max_tokens": pInt("Maximum tokens."), "image_size": pStr("Image size."),
			},
		},
		{
			Name: "update_ai_endpoint", Description: "Update an AI endpoint (admin only; API key is write-only and returned masked).",
			Method: http.MethodPut, Path: "/api/v1/admin/ai-endpoints/{id}", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}},
			Scope:    "write", Verified: true, Strict: true, Admin: true, Handler: (*Server).adminAIEndpointsUpdate,
			Required: []string{"id", "name", "type", "base_url", "model"},
			Props: map[string]any{
				"id": pInt("Endpoint ID."), "name": pStr("Endpoint name."), "type": pStr("Endpoint type."),
				"base_url": pStr("Base URL."), "api_key": pStr("API key (write-only; never returned)."),
				"clear_api_key": pBool("Clear the stored API key."), "model": pStr("Model name."),
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags."},
				"enabled": pBool("Enabled."), "temperature": pNum("Sampling temperature."),
				"max_tokens": pInt("Maximum tokens."), "image_size": pStr("Image size."),
			},
		},
		{
			Name: "delete_ai_endpoint", Description: "Delete an AI endpoint (admin only).",
			Method: http.MethodDelete, Path: "/api/v1/admin/ai-endpoints/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Admin: true,
			Handler: (*Server).adminAIEndpointsDelete, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Endpoint ID.")},
		},
		{
			Name: "toggle_ai_endpoint", Description: "Toggle an AI endpoint's enabled flag (admin only).",
			Method: http.MethodPost, Path: "/api/v1/admin/ai-endpoints/{id}/toggle",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Strict: true, Admin: true,
			Handler: (*Server).adminAIEndpointsToggle, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Endpoint ID.")},
		},

		// Moderation notes.
		{
			Name: "list_report_notes", Description: "List internal notes on a report (admin only).",
			Method: http.MethodGet, Path: "/api/v1/admin/reports/{id}/notes",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "read", Verified: false, Admin: true,
			Handler: (*Server).listReportNotes, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Report ID.")},
		},
		{
			Name: "create_report_note", Description: "Append an internal moderation note to a report (admin only).",
			Method: http.MethodPost, Path: "/api/v1/admin/reports/{id}/notes", Body: true,
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Admin: true,
			Handler: (*Server).createReportNote, Required: []string{"id", "body"},
			Props: map[string]any{"id": pInt("Report ID."), "body": pStr("Note body (1-2000 characters).")},
		},
		{
			Name: "delete_admin_note", Description: "Delete an internal moderation note (admin only).",
			Method: http.MethodDelete, Path: "/api/v1/admin/notes/{id}",
			PathArgs: []mcpPathArg{{"id", "id"}}, Scope: "write", Verified: true, Admin: true,
			Handler: (*Server).deleteAdminNote, Required: []string{"id"},
			Props: map[string]any{"id": pInt("Admin note ID.")},
		},
	}
}

func (s *Server) mcpCallWriteTool(ctx context.Context, tok *auth.APIToken, name string, rawArgs json.RawMessage) (any, error) {
	spec, ok := mcpWriteSpecByName(name)
	if !ok {
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
	if !tok.HasScope(spec.Scope) {
		return nil, fmt.Errorf("insufficient scope: %s required", spec.Scope)
	}
	if spec.Verified && tok.User.EmailVerifiedAt == nil {
		return nil, errors.New("email not verified: verify your email address before writing")
	}
	if spec.Admin && !isAdmin(tok) {
		return nil, errors.New("forbidden: admin only")
	}
	if !s.mcpRateCheck(tok, spec.Strict) {
		return nil, errors.New("rate_limited: too many requests; try again shortly")
	}

	args, err := mcpDecodeArgMap(rawArgs)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for k := range spec.Props {
		allowed[k] = true
	}
	for k := range args {
		if !allowed[k] {
			return nil, fmt.Errorf("invalid tool arguments: unknown field %q", k)
		}
	}
	for _, req := range spec.Required {
		if _, ok := args[req]; !ok {
			return nil, fmt.Errorf("invalid tool arguments: %s is required", req)
		}
	}

	path := spec.Path
	for _, pa := range spec.PathArgs {
		raw, ok := args[pa.Arg]
		if !ok {
			return nil, fmt.Errorf("invalid tool arguments: %s is required", pa.Arg)
		}
		val, err := mcpPathValue(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid tool arguments: %s must be a string or integer", pa.Arg)
		}
		path = strings.Replace(path, "{"+pa.Name+"}", val, 1)
		delete(args, pa.Arg)
	}
	for k, v := range spec.Static {
		path = strings.Replace(path, "{"+k+"}", v, 1)
	}

	reqCtx := ctx
	if audit.RequestFromContext(reqCtx) == nil {
		reqCtx = audit.WithRequest(reqCtx, &audit.Request{
			ActorType: "user", ActorID: tok.User.ID, ActorUsername: tok.User.Handle,
			ActorRole: string(tok.User.Role), AuthMethod: "bearer",
		})
	}
	var (
		req  *http.Request
		body []byte
	)
	if spec.Multipart != nil {
		_, hasFile := args["image_base64"]
		if spec.Multipart.FileRequired && !hasFile {
			return nil, errors.New("invalid tool arguments: image_base64 is required")
		}
		if hasFile {
			buf, contentType, err := mcpBuildMultipart(args, spec.Multipart)
			if err != nil {
				return nil, err
			}
			body = buf.Bytes()
			req = httptest.NewRequest(spec.Method, path, bytes.NewReader(body)).WithContext(reqCtx)
			req.Header.Set("Content-Type", contentType)
			req.ContentLength = int64(len(body))
		} else {
			delete(args, "filename")
			delete(args, "content_type")
			delete(args, "image_base64")
			body, err = mcpBodyFromArgs(args, spec.Body)
			if err != nil {
				return nil, err
			}
			req = httptest.NewRequest(spec.Method, path, bytes.NewReader(body)).WithContext(reqCtx)
			req.Header.Set("Content-Type", "application/json")
			req.ContentLength = int64(len(body))
		}
	} else {
		if len(args) > 0 && !spec.Body {
			for k := range args {
				return nil, fmt.Errorf("invalid tool arguments: unknown field %q", k)
			}
		}
		body, err = mcpBodyFromArgs(args, spec.Body)
		if err != nil {
			return nil, err
		}
		req = httptest.NewRequest(spec.Method, path, bytes.NewReader(body)).WithContext(reqCtx)
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(body))
	}
	// Populate path values from the assembled path segments.
	mcpSetPathValues(req, spec)

	rec := httptest.NewRecorder()
	if err := spec.Handler(s, rec, req, tok); err != nil {
		s.mapError(rec, err)
	}
	if ar := audit.RequestFromContext(reqCtx); ar == nil || !ar.Audited {
		s.auditor().Record(reqCtx, audit.Entry{
			Action: "mcp.tool." + name, EntityType: "mcp_tool", EntityID: name,
			Summary: tok.User.Handle + " invoked MCP tool " + name,
			Outcome: audit.OutcomeForStatus(rec.Code), HTTPStatus: rec.Code,
			Metadata: map[string]any{"tool": name},
		})
	}
	return mcpWriteResult(rec)
}

func mcpSetPathValues(req *http.Request, spec mcpWriteSpec) {
	segments := strings.Split(req.URL.Path, "/")
	// Match static names first, then path args in order of appearance in path.
	for k, v := range spec.Static {
		if h := pathTemplateSegment(spec.Path, "{"+k+"}"); h >= 0 && h < len(segments) {
			req.SetPathValue(k, segments[h])
		}
		_ = v
	}
	for _, pa := range spec.PathArgs {
		if h := pathTemplateSegment(spec.Path, "{"+pa.Name+"}"); h >= 0 && h < len(segments) {
			req.SetPathValue(pa.Name, segments[h])
		}
	}
}

func pathTemplateSegment(template, placeholder string) int {
	parts := strings.Split(template, "/")
	for i, p := range parts {
		if p == placeholder {
			return i
		}
	}
	return -1
}

func mcpDecodeArgMap(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" || strings.TrimSpace(string(raw)) == "" {
		return map[string]json.RawMessage{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("invalid tool arguments: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("invalid tool arguments: unexpected trailing JSON")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("invalid tool arguments: expected a JSON object")
	}
	out := make(map[string]json.RawMessage, len(obj))
	// Re-encode each value as raw JSON so handlers see exact types.
	rawMap := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, fmt.Errorf("invalid tool arguments: %v", err)
	}
	for k := range obj {
		if r, ok := rawMap[k]; ok {
			out[k] = r
		}
	}
	return out, nil
}

func mcpPathValue(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", errors.New("empty path value")
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil || strings.TrimSpace(s) == "" {
			return "", errors.New("invalid path value")
		}
		return s, nil
	}
	if trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9') {
		return string(trimmed), nil
	}
	return "", errors.New("invalid path value")
}

func mcpBodyFromArgs(args map[string]json.RawMessage, body bool) ([]byte, error) {
	if !body {
		return nil, nil
	}
	if len(args) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(args)
}

func mcpBuildMultipart(args map[string]json.RawMessage, spec *mcpMultipartSpec) (*bytes.Buffer, string, error) {
	rawB64, ok := args["image_base64"]
	if !ok {
		return nil, "", errors.New("invalid tool arguments: image_base64 is required")
	}
	var b64 string
	if err := json.Unmarshal(rawB64, &b64); err != nil {
		return nil, "", errors.New("invalid tool arguments: image_base64 must be a string")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, "", errors.New("invalid tool arguments: image_base64 is not valid base64")
	}
	if len(data) == 0 {
		return nil, "", errors.New("invalid tool arguments: image is empty")
	}
	if len(data) > spec.MaxBytes {
		return nil, "", errors.New("invalid tool arguments: image is too large")
	}
	filename := "upload"
	if raw, ok := args["filename"]; ok {
		_ = json.Unmarshal(raw, &filename)
	}
	if strings.TrimSpace(filename) == "" {
		filename = "upload"
	}
	contentType := "application/octet-stream"
	if raw, ok := args["content_type"]; ok {
		_ = json.Unmarshal(raw, &contentType)
	}
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, spec.FileField, strings.ReplaceAll(filename, `"`, "")))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(data); err != nil {
		return nil, "", err
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	for _, k := range keys {
		if k == "image_base64" || k == "filename" || k == "content_type" {
			continue
		}
		raw := args[k]
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		if trimmed[0] == '[' {
			var items []string
			var generic []any
			if err := json.Unmarshal(trimmed, &generic); err != nil {
				continue
			}
			for _, it := range generic {
				items = append(items, mcpScalarString(it))
			}
			for _, it := range items {
				if err := mw.WriteField(k, it); err != nil {
					return nil, "", err
				}
			}
			continue
		}
		var v any
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, "", fmt.Errorf("invalid tool arguments: %s", k)
		}
		if err := mw.WriteField(k, mcpScalarString(v)); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf, mw.FormDataContentType(), nil
}

func mcpScalarString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", v)
	}
}

func mcpWriteResult(rec *httptest.ResponseRecorder) (any, error) {
	status := rec.Code
	body := rec.Body.Bytes()
	if status >= 200 && status < 300 {
		if status == http.StatusNoContent || len(bytes.TrimSpace(body)) == 0 {
			return map[string]any{"ok": true}, nil
		}
		var decoded any
		if err := json.Unmarshal(body, &decoded); err != nil {
			return map[string]any{"ok": true}, nil
		}
		return decoded, nil
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Message != "" {
		if envelope.Error.Code != "" {
			return nil, fmt.Errorf("%s: %s", envelope.Error.Code, envelope.Error.Message)
		}
		return nil, errors.New(envelope.Error.Message)
	}
	switch status {
	case http.StatusNotFound:
		return nil, errors.New("not_found: not found")
	case http.StatusForbidden:
		return nil, errors.New("forbidden: you do not have access to this resource")
	case http.StatusUnauthorized:
		return nil, errors.New("unauthorized")
	case http.StatusTooManyRequests:
		return nil, errors.New("rate_limited: too many requests; try again shortly")
	default:
		return nil, errors.New("request failed")
	}
}

// mcpRateCheck enforces the same per-token per-minute bucket as protect. It is
// a Server method so it can read Cfg and Limiter.
func (s *Server) mcpRateCheck(tok *auth.APIToken, strict bool) bool {
	if s.Limiter == nil {
		return true
	}
	key := ""
	if tok.Row != nil {
		key = tok.Row.ID
	} else {
		key = "env:" + tok.User.ID
	}
	if strict {
		key = "strict:" + key
	}
	limit := s.Cfg.RateLimitPerMin
	if limit <= 0 {
		limit = 120
	}
	if strict && limit > 30 {
		limit = 30
	}
	return s.Limiter.Allow(key, limit, time.Minute)
}
