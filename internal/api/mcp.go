package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"sodapop/ent"
	"sodapop/ent/user"
	"sodapop/internal/audit"
	"sodapop/internal/auth"
	"sodapop/internal/catalog"
	"sodapop/internal/checkins"
	"sodapop/internal/social"
)

// The MCP endpoint is a Model Context Protocol server over Streamable HTTP.
// Requests are JSON-RPC 2.0 posted to /api/mcp; responses are always plain
// application/json. It never accepts cookies, OIDC sessions or CSRF form posts:
// only a personal bearer token (read and/or write scope) or the deployment
// fallback token in SODAPOP_MCP_TOKEN. Read tools require the read scope; each
// write tool enforces the same scope, verified-email, admin and ownership rules
// as the matching REST route by calling its handler directly.
const (
	mcpServerName     = "sodapop"
	mcpServerVersion  = "1.0.0"
	mcpLegacyProtocol = "2025-11-25"
	mcpMaxRequestBody = 4 << 20
	mcpEnvTokenName   = "SODAPOP_MCP_TOKEN"
)

var mcpSupportedProtocols = []string{
	"2024-11-05",
	"2025-03-26",
	"2025-06-18",
	"2025-11-25",
}

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

var mcpNullID = json.RawMessage("null")

func mcpWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func mcpRPCErrorResponse(w http.ResponseWriter, status, code int, message string) {
	mcpWriteJSON(w, status, mcpRPCResponse{
		JSONRPC: "2.0",
		ID:      mcpNullID,
		Error:   &mcpRPCError{Code: code, Message: message},
	})
}

// mcp handles every method on /api/mcp so non-POST gets a JSON 405 with an
// explicit Allow header instead of the mux's plain-text method response.
func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		mcpRPCErrorResponse(w, http.StatusMethodNotAllowed, -32600, "method not allowed; use POST")
		return
	}

	principal, status, message := s.mcpAuthenticate(r)
	if status != 0 {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		code := -32001
		if status == http.StatusForbidden {
			code = -32003
		}
		mcpRPCErrorResponse(w, status, code, message)
		return
	}

	audit.SetActor(r.Context(), "user", principal.User.ID, principal.User.Handle, string(principal.User.Role), "bearer")
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxRequestBody+1))
	if err != nil {
		mcpRPCErrorResponse(w, http.StatusBadRequest, -32700, "failed to read request body")
		return
	}
	if len(body) > mcpMaxRequestBody {
		mcpRPCErrorResponse(w, http.StatusRequestEntityTooLarge, -32600, "request body too large")
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		mcpRPCErrorResponse(w, http.StatusBadRequest, -32600, "JSON-RPC batch requests are not supported")
		return
	}

	var req mcpRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		mcpRPCErrorResponse(w, http.StatusBadRequest, -32700, "parse error")
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = mcpNullID
		}
		mcpWriteJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &mcpRPCError{Code: -32600, Message: "invalid JSON-RPC request"},
		})
		return
	}

	if len(req.ID) == 0 {
		w.Header().Set("MCP-Protocol-Version", mcpNegotiateProtocol(req))
		w.WriteHeader(http.StatusAccepted)
		return
	}

	w.Header().Set("MCP-Protocol-Version", mcpNegotiateProtocol(req))
	result, rpcErr := s.mcpDispatch(r.Context(), principal, req)
	if rpcErr != nil {
		mcpWriteJSON(w, http.StatusOK, mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   rpcErr,
		})
		return
	}
	mcpWriteJSON(w, http.StatusOK, mcpRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	})
}

// mcpAuthenticate resolves the bearer token into a single principal. The
// deployment token is only accepted when non-empty and is compared over
// SHA-256 digests so the check is constant-time for any input length.
func (s *Server) mcpAuthenticate(r *http.Request) (*auth.APIToken, int, string) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return nil, http.StatusUnauthorized, "unauthorized"
	}
	raw := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if raw == "" {
		return nil, http.StatusUnauthorized, "unauthorized"
	}

	if envToken := os.Getenv(mcpEnvTokenName); envToken != "" && mcpTokenEqual(raw, envToken) {
		u, err := s.mcpOperatorUser(r.Context())
		if err != nil {
			if ent.IsNotFound(err) {
				return nil, http.StatusUnauthorized, "unauthorized"
			}
			if s.Log != nil {
				s.Log.Error("mcp operator lookup failed", "err", err)
			}
			return nil, http.StatusInternalServerError, "internal error"
		}
		// The deployment token acts as the resolved operator user (oldest
		// active admin, else oldest active member). Ownership checks still use
		// that user's ID, and admin-only tools still require an admin role.
		return &auth.APIToken{
			User:   u,
			Scopes: map[string]bool{"read": true, "write": true, "feed": true},
		}, 0, ""
	}

	tok, err := s.Auth.AuthenticateToken(r.Context(), r)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || ent.IsNotFound(err) || errors.Is(err, auth.ErrAccountDisabled) {
			return nil, http.StatusUnauthorized, "unauthorized"
		}
		if s.Log != nil {
			s.Log.Error("mcp token auth failed", "err", err)
		}
		return nil, http.StatusInternalServerError, "internal error"
	}
	if !tok.HasScope("read") && !tok.HasScope("write") {
		return nil, http.StatusForbidden, "insufficient scope: read or write required"
	}
	return tok, 0, ""
}

func mcpTokenEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

// mcpOperatorUser resolves the deployment token to an explicit principal: the
// oldest active admin, or the oldest active member when no admin exists.
func (s *Server) mcpOperatorUser(ctx context.Context) (*ent.User, error) {
	active := s.Auth.Client.User.Query().
		Where(user.StatusEQ(user.StatusActive), user.DeletedAtIsNil()).
		Order(ent.Asc(user.FieldCreatedAt), ent.Asc(user.FieldID))
	u, err := active.Where(user.RoleEQ(user.RoleAdmin)).First(ctx)
	if err == nil {
		return u, nil
	}
	if !ent.IsNotFound(err) {
		return nil, err
	}
	return s.Auth.Client.User.Query().
		Where(user.StatusEQ(user.StatusActive), user.DeletedAtIsNil()).
		Order(ent.Asc(user.FieldCreatedAt), ent.Asc(user.FieldID)).
		First(ctx)
}

func mcpSupportedProtocol(version string) bool {
	for _, v := range mcpSupportedProtocols {
		if version == v {
			return true
		}
	}
	return false
}

func mcpNegotiateProtocol(req mcpRPCRequest) string {
	if req.Method == "initialize" && len(req.Params) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			return params.ProtocolVersion
		}
	}
	return mcpLegacyProtocol
}

func (s *Server) mcpDispatch(ctx context.Context, principal *auth.APIToken, req mcpRPCRequest) (any, *mcpRPCError) {
	switch req.Method {
	case "initialize":
		version := mcpLegacyProtocol
		if len(req.Params) > 0 {
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			if json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
				version = params.ProtocolVersion
			}
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    mcpServerName,
				"version": mcpServerVersion,
			},
			"instructions": "Read and write access to the Sodapop account that owns the bearer token. Read tools need the read scope; write tools need the write scope (and a verified email where the REST route requires it) and enforce the same ownership, admin and validation rules as the REST API. Payloads are scoped to the token owner and visibility rules; passwords, API tokens, other users' email addresses and raw secrets are never exposed.",
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": mcpToolDefinitions()}, nil

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return nil, &mcpRPCError{Code: -32602, Message: "tools/call requires a tool name"}
		}
		if !mcpToolExists(params.Name) {
			return nil, &mcpRPCError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
		}
		result, err := s.mcpCallTool(ctx, principal, params.Name, params.Arguments)
		if err != nil {
			return mcpToolErrorResult(err.Error()), nil
		}
		return mcpToolResult(result), nil

	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return map[string]any{}, nil
		}
		return nil, &mcpRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func mcpToolErrorResult(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func mcpToolResult(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcpToolErrorResult("failed to encode tool result")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
	}
}

func mcpInputSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func mcpReadOnlyTool(name, description string, schema map[string]any) map[string]any {
	return map[string]any{
		"name":        name,
		"description": description,
		"inputSchema": schema,
		"annotations": map[string]any{"readOnlyHint": true},
	}
}

func mcpToolDefinitions() []map[string]any {
	readTools := []map[string]any{
		mcpReadOnlyTool("get_profile",
			"Get the profile of the token owner: handle, display name, bio, avatar URL, creation date and pinned favourite drink. Never includes email addresses, tokens or sessions.",
			mcpInputSchema(map[string]any{})),
		mcpReadOnlyTool("get_stats",
			"Get a summary of the token owner's check-in history: totals, unique drinks, distinct styles and venues, badges, toasts received and streaks.",
			mcpInputSchema(map[string]any{})),
		mcpReadOnlyTool("list_checkins",
			"List the token owner's check-ins, newest first, with optional date, visibility, rating, photo and sort filters. Limits are clamped to 50.",
			mcpInputSchema(map[string]any{
				"limit": map[string]any{
					"type": "integer", "minimum": 1, "maximum": 50,
					"description": "Maximum items to return (default 20, max 50).",
				},
				"before": map[string]any{
					"type": "string", "description": "Cursor from meta.next_before to fetch the next page.",
				},
				"from": map[string]any{
					"type": "string", "description": "Earliest date (YYYY-MM-DD or RFC3339).",
				},
				"to": map[string]any{
					"type": "string", "description": "Latest date (YYYY-MM-DD, inclusive, or RFC3339).",
				},
				"visibility": map[string]any{
					"type": "string", "enum": []string{"public", "friends", "private"},
					"description": "Filter by check-in visibility.",
				},
				"rating_min": map[string]any{
					"type": "integer", "minimum": 0, "maximum": 20,
					"description": "Minimum rating in quarter-stars (0-20).",
				},
				"rating_max": map[string]any{
					"type": "integer", "minimum": 0, "maximum": 20,
					"description": "Maximum rating in quarter-stars (0-20).",
				},
				"has_photo": map[string]any{
					"type": "boolean", "description": "Only return check-ins that carry a photo.",
				},
				"sort": map[string]any{
					"type": "string", "enum": []string{"newest", "oldest", "rating_high", "rating_low", "likes"},
					"description": "Sort order (default newest).",
				},
			}),
		),
		mcpReadOnlyTool("get_checkin",
			"Get one check-in by ID. Visibility, blocks and relationship rules apply, so a private check-in the token owner cannot see is reported as not found.",
			mcpInputSchema(map[string]any{
				"id": map[string]any{"type": "string", "description": "Check-in ID."},
			}, "id")),
		mcpReadOnlyTool("get_feed",
			"Get the token owner's chronological feed (friends and followed accounts, visibility filtered), optionally scoped to the following tab. Limits are clamped to 50.",
			mcpInputSchema(map[string]any{
				"tab": map[string]any{
					"type": "string", "enum": []string{"friends", "following"},
					"description": "Feed tab: friends (default) or following.",
				},
				"limit": map[string]any{
					"type": "integer", "minimum": 1, "maximum": 50,
					"description": "Maximum items to return (default 20, max 50).",
				},
				"before": map[string]any{
					"type": "string", "description": "Created-at cursor for the next page.",
				},
			}),
		),
		mcpReadOnlyTool("search_venues",
			"Search venues by name, city or alias. Requires a query of at least two characters; results are capped at 20.",
			mcpInputSchema(map[string]any{
				"q": map[string]any{"type": "string", "description": "Venue name, city or alias (at least 2 characters)."},
				"limit": map[string]any{
					"type": "integer", "minimum": 1, "maximum": 20,
					"description": "Maximum venues to return (default 10, max 20).",
				},
			}, "q")),
	}
	return append(readTools, mcpWriteToolDefinitions()...)
}

func mcpToolExists(name string) bool {
	for _, t := range mcpToolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

func mcpDecodeArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("invalid tool arguments: unexpected trailing JSON")
	}
	return nil
}

func mcpClampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

func (s *Server) mcpCallTool(ctx context.Context, tok *auth.APIToken, name string, rawArgs json.RawMessage) (any, error) {
	if _, isWrite := mcpWriteSpecByName(name); isWrite {
		return s.mcpCallWriteTool(ctx, tok, name, rawArgs)
	}
	if !tok.HasScope("read") {
		return nil, errors.New("insufficient scope: read required")
	}
	userID := tok.User.ID
	switch name {
	case "get_profile":
		return s.mcpGetProfile(ctx, userID, rawArgs)
	case "get_stats":
		return s.mcpGetStats(ctx, userID, rawArgs)
	case "list_checkins":
		return s.mcpListCheckins(ctx, userID, rawArgs)
	case "get_checkin":
		return s.mcpGetCheckin(ctx, userID, rawArgs)
	case "get_feed":
		return s.mcpGetFeed(ctx, userID, rawArgs)
	case "search_venues":
		return s.mcpSearchVenues(ctx, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (s *Server) mcpGetProfile(ctx context.Context, userID string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	u, err := s.Auth.Client.User.Get(ctx, userID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, errors.New("profile not found")
		}
		return nil, err
	}
	favourite, err := s.favouriteDrinkCard(ctx, u.FavouriteDrinkID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"handle":          u.Handle,
		"display_name":    u.DisplayName,
		"bio":             u.Bio,
		"created_at":      u.CreatedAt,
		"avatar_url":      avatarURL(u.AvatarMediaID),
		"favourite_drink": favourite,
	}, nil
}

func (s *Server) mcpGetStats(ctx context.Context, userID string, rawArgs json.RawMessage) (any, error) {
	var args struct{}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	stats, err := s.Checkins.Stats(ctx, userID)
	if err != nil {
		return nil, err
	}
	profileStats, err := s.Checkins.ProfileStats(ctx, userID, userID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"checkins":        stats.Checkins,
		"unique_drinks":   stats.UniqueDrinks,
		"styles":          profileStats.Styles,
		"venues":          profileStats.Venues,
		"badges":          stats.Badges,
		"toasts_received": stats.Toasts,
		"avg_rating":      stats.AvgRating,
		"current_streak":  stats.CurrentStreak,
		"longest_streak":  stats.LongestStreak,
	}, nil
}

func (s *Server) mcpListCheckins(ctx context.Context, userID string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Limit      int    `json:"limit"`
		Before     string `json:"before"`
		From       string `json:"from"`
		To         string `json:"to"`
		Visibility string `json:"visibility"`
		RatingMin  *int   `json:"rating_min"`
		RatingMax  *int   `json:"rating_max"`
		HasPhoto   bool   `json:"has_photo"`
		Sort       string `json:"sort"`
	}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	from, err := parseDateBound(args.From, false)
	if err != nil {
		return nil, err
	}
	to, err := parseDateBound(args.To, true)
	if err != nil {
		return nil, err
	}
	switch args.Visibility {
	case "", "public", "friends", "private":
	default:
		return nil, errors.New("visibility must be public, friends or private")
	}
	switch args.Sort {
	case "", "newest", "oldest", "rating_high", "rating_low", "likes":
	default:
		return nil, errors.New("sort must be newest, oldest, rating_high, rating_low or likes")
	}
	for _, rating := range []*int{args.RatingMin, args.RatingMax} {
		if rating != nil && (*rating < 0 || *rating > 20) {
			return nil, errors.New("rating filters must be between 0 and 20 quarter-stars")
		}
	}
	if args.RatingMin != nil && args.RatingMax != nil && *args.RatingMin > *args.RatingMax {
		return nil, errors.New("rating_min must not exceed rating_max")
	}
	filter := checkins.ProfileCheckinsFilter{
		ViewerID:   userID,
		TargetID:   userID,
		Limit:      mcpClampLimit(args.Limit, 20, 50),
		Before:     strings.TrimSpace(args.Before),
		From:       from,
		To:         to,
		Visibility: strings.TrimSpace(args.Visibility),
		RatingMin:  args.RatingMin,
		RatingMax:  args.RatingMax,
		HasPhoto:   args.HasPhoto,
		Sort:       strings.TrimSpace(args.Sort),
	}
	res, err := s.Checkins.ProfileCheckinsPage(ctx, filter)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"items": profileItemsAsItems(res.Items),
		"meta":  checkinPageMeta(res),
	}, nil
}

func (s *Server) mcpGetCheckin(ctx context.Context, userID string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		ID string `json:"id"`
	}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return nil, errors.New("id is required")
	}
	detail, err := s.Checkins.Get(ctx, userID, id)
	if err != nil {
		if errors.Is(err, checkins.ErrNotFound) {
			return nil, errors.New("checkin not found")
		}
		return nil, err
	}
	data := map[string]any{
		"id": detail.ID,
		"user": map[string]any{
			"handle":       detail.UserHandle,
			"display_name": detail.UserName,
		},
		"drink": map[string]any{
			"slug":  detail.DrinkSlug,
			"name":  detail.DrinkName,
			"brand": detail.Brand,
			"style": detail.Style,
		},
		"rating":         detail.Rating,
		"serving":        detail.Serving,
		"prep_method":    detail.PrepMethod,
		"prep_note":      detail.PrepNote,
		"note":           detail.Note,
		"visibility":     detail.Visibility,
		"at_home":        detail.AtHome,
		"tagged_friends": taggedFriendDTOs(detail.TaggedFriends),
		"toasts":         detail.Toasts,
		"comments_count": detail.CommentsCount,
		"created_at":     detail.CreatedAt,
		"price_cents":    detail.PriceCents,
		"price_currency": detail.PriceCurrency,
	}
	if detail.EditedAt != "" {
		data["edited_at"] = detail.EditedAt
	}
	if detail.VenueID != nil {
		data["venue"] = map[string]any{"id": *detail.VenueID, "name": detail.VenueName}
	}
	if detail.MediaID != "" {
		data["photo"] = map[string]any{"id": detail.MediaID, "mime": detail.MediaMime}
	}
	return data, nil
}

func (s *Server) mcpGetFeed(ctx context.Context, userID string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Tab    string `json:"tab"`
		Limit  int    `json:"limit"`
		Before string `json:"before"`
	}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	tab := strings.TrimSpace(args.Tab)
	if tab != "" && tab != "friends" && tab != "following" {
		return nil, errors.New("tab must be friends or following")
	}
	limit := mcpClampLimit(args.Limit, 20, 50)
	var (
		items []social.FeedItem
		err   error
	)
	if tab == "following" {
		items, err = s.Social.FeedFollowing(ctx, userID, limit, strings.TrimSpace(args.Before))
	} else {
		items, err = s.Social.Feed(ctx, userID, limit, strings.TrimSpace(args.Before))
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"items": items,
		"meta":  map[string]any{"count": len(items)},
	}, nil
}

func (s *Server) mcpSearchVenues(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Q     string `json:"q"`
		Limit int    `json:"limit"`
	}
	if err := mcpDecodeArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(args.Q)
	if q == "" {
		return nil, errors.New("q is required")
	}
	rows, err := s.Venues.Search(ctx, q, mcpClampLimit(args.Limit, 10, 20))
	if err != nil {
		if errors.Is(err, catalog.ErrQueryTooShort) {
			return nil, errors.New("q must be at least 2 characters")
		}
		return nil, err
	}
	return map[string]any{
		"venues": rows,
		"meta":   map[string]any{"count": len(rows)},
	}, nil
}
