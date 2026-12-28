// Package audit records the append-only account and operation audit trail.
//
// Writes are best-effort: an audit failure never fails the business request,
// it is logged instead. Explicit semantic records are preferred; the web
// middleware writes a generic fallback row for mutating HTTP requests that did
// not mark the request as audited, so no mutation route is silently unaudited.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"sodapop/internal/clientip"
	"sodapop/internal/db"
)

const (
	MaxUserAgentLen   = 512
	MaxSummaryLen     = 500
	MaxMetadataBytes  = 8192
	MaxActionLen      = 120
	MaxEntityIDLen    = 128
	MaxUsernameLen    = 200
	defaultQueryLimit = 50
	maxQueryLimit     = 500
)

// Entry is one audit record. Actor/request fields may be left empty by an
// explicit caller: Record fills them from the request audit context.
type Entry struct {
	CreatedAt     string
	ActorType     string
	ActorID       string
	ActorUsername string
	ActorRole     string
	AuthMethod    string
	IP            string
	UserAgent     string
	Action        string
	EntityType    string
	EntityID      string
	Summary       string
	Metadata      map[string]any
	Outcome       string
	HTTPStatus    int
}

// Record is a stored audit row as returned by queries.
type Record struct {
	ID            int             `json:"id"`
	CreatedAt     string          `json:"created_at"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id"`
	ActorUsername string          `json:"actor_username"`
	ActorRole     string          `json:"actor_role"`
	AuthMethod    string          `json:"auth_method"`
	IP            string          `json:"ip"`
	UserAgent     string          `json:"user_agent"`
	Action        string          `json:"action"`
	EntityType    string          `json:"entity_type"`
	EntityID      string          `json:"entity_id"`
	Summary       string          `json:"summary"`
	Metadata      json.RawMessage `json:"metadata"`
	Outcome       string          `json:"outcome"`
	HTTPStatus    int             `json:"http_status"`
}

// Filter narrows an audit query. Empty fields are ignored.
type Filter struct {
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	IP         string
	Outcome    string
	From       string
	To         string
	Limit      int
	Offset     int
}

// Writer stores and queries audit rows. It is safe for concurrent use.
type Writer struct {
	DB  *db.DB
	Log *slog.Logger
}

// New returns a writer backed by database.
func New(database *db.DB, log *slog.Logger) *Writer {
	return &Writer{DB: database, Log: log}
}

type requestKey struct{}

// Request carries request-scoped audit state. It is attached by the web
// middleware and enriched by API token authentication.
type Request struct {
	ActorType     string
	ActorID       string
	ActorUsername string
	ActorRole     string
	AuthMethod    string
	IP            string
	UserAgent     string
	Audited       bool
}

// NewRequest builds request audit state using the trusted-proxy-aware IP
// helper. It never reads the request body or headers other than User-Agent.
func NewRequest(r *http.Request, trusted []string) *Request {
	if r == nil {
		return &Request{ActorType: "anonymous", AuthMethod: "none", IP: "unknown"}
	}
	return &Request{
		ActorType:  "anonymous",
		AuthMethod: "none",
		IP:         clientip.FromRequest(r, trusted),
		UserAgent:  truncate(strings.TrimSpace(r.UserAgent()), MaxUserAgentLen),
	}
}

// WithRequest attaches request audit state to ctx.
func WithRequest(ctx context.Context, req *Request) context.Context {
	return context.WithValue(ctx, requestKey{}, req)
}

// RequestFromContext returns the request audit state, if any.
func RequestFromContext(ctx context.Context) *Request {
	if ctx == nil {
		return nil
	}
	req, _ := ctx.Value(requestKey{}).(*Request)
	return req
}

// MarkAudited marks the request as having an explicit audit record so the
// fallback middleware does not write a duplicate generic row.
func MarkAudited(ctx context.Context) {
	if req := RequestFromContext(ctx); req != nil {
		req.Audited = true
	}
}

// SetActor updates actor fields on the request audit state.
func SetActor(ctx context.Context, actorType, id, username, role, authMethod string) {
	if req := RequestFromContext(ctx); req != nil {
		if actorType != "" {
			req.ActorType = actorType
		}
		req.ActorID = id
		req.ActorUsername = username
		req.ActorRole = role
		if authMethod != "" {
			req.AuthMethod = authMethod
		}
	}
}

// FillRequest copies the request-scoped actor/IP/UA into entry where empty.
func FillRequest(ctx context.Context, entry *Entry) {
	req := RequestFromContext(ctx)
	if req == nil {
		if entry.ActorType == "" {
			entry.ActorType = "anonymous"
		}
		if entry.AuthMethod == "" {
			entry.AuthMethod = "none"
		}
		return
	}
	if entry.ActorType == "" {
		entry.ActorType = req.ActorType
	}
	if entry.ActorType == "" {
		entry.ActorType = "anonymous"
	}
	if entry.ActorID == "" {
		entry.ActorID = req.ActorID
	}
	if entry.ActorUsername == "" {
		entry.ActorUsername = req.ActorUsername
	}
	if entry.ActorRole == "" {
		entry.ActorRole = req.ActorRole
	}
	if entry.AuthMethod == "" {
		entry.AuthMethod = req.AuthMethod
	}
	if entry.AuthMethod == "" {
		entry.AuthMethod = "none"
	}
	if entry.IP == "" {
		entry.IP = req.IP
	}
	if entry.UserAgent == "" {
		entry.UserAgent = req.UserAgent
	}
}

// Record stores one audit row best-effort. It never returns an error: failures
// are logged and swallowed so auditing cannot break a request. The request is
// marked audited as soon as the write is attempted.
func (w *Writer) Record(ctx context.Context, entry Entry) {
	if ctx == nil {
		ctx = context.Background()
	}
	FillRequest(ctx, &entry)
	MarkAudited(ctx)
	w.insert(ctx, entry)
}

// insert persists entry. It is the single write path used by Record and the
// middleware fallback.
func (w *Writer) insert(ctx context.Context, entry Entry) {
	if w == nil || w.DB == nil || w.DB.SQL == nil {
		return
	}
	entry.CreatedAt = strings.TrimSpace(entry.CreatedAt)
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	entry.Action = truncate(strings.TrimSpace(entry.Action), MaxActionLen)
	if entry.Action == "" {
		entry.Action = "unknown"
	}
	entry.ActorType = truncate(defaultString(entry.ActorType, "anonymous"), 32)
	entry.ActorID = truncate(strings.TrimSpace(entry.ActorID), 128)
	entry.ActorUsername = truncate(strings.TrimSpace(entry.ActorUsername), MaxUsernameLen)
	entry.ActorRole = truncate(strings.TrimSpace(entry.ActorRole), 32)
	entry.AuthMethod = truncate(defaultString(entry.AuthMethod, "none"), 32)
	entry.IP = truncate(strings.TrimSpace(entry.IP), 64)
	entry.UserAgent = truncate(strings.TrimSpace(entry.UserAgent), MaxUserAgentLen)
	entry.EntityType = truncate(strings.TrimSpace(entry.EntityType), 64)
	entry.EntityID = truncate(strings.TrimSpace(entry.EntityID), MaxEntityIDLen)
	entry.Summary = truncate(strings.TrimSpace(entry.Summary), MaxSummaryLen)
	entry.Outcome = normalizeOutcome(entry.Outcome)
	meta := marshalMetadata(entry.Metadata)

	_, err := w.DB.SQL.ExecContext(ctx,
		`INSERT INTO audit_logs
		 (created_at, actor_type, actor_id, actor_username, actor_role, auth_method, ip, user_agent,
		  action, entity_type, entity_id, summary, metadata, outcome, http_status)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.CreatedAt, entry.ActorType, entry.ActorID, entry.ActorUsername, entry.ActorRole,
		entry.AuthMethod, entry.IP, entry.UserAgent, entry.Action, entry.EntityType,
		entry.EntityID, entry.Summary, meta, entry.Outcome, entry.HTTPStatus,
	)
	if err != nil && w.Log != nil {
		w.Log.Warn("audit record failed", "action", entry.Action, "err", err)
	}
}

// Query lists audit rows newest first with the supplied filters.
func (w *Writer) Query(ctx context.Context, f Filter) ([]Record, int, error) {
	if w == nil || w.DB == nil || w.DB.SQL == nil {
		return nil, 0, nil
	}
	var (
		where []string
		args  []any
	)
	add := func(clause string, value any) {
		where = append(where, clause)
		args = append(args, value)
	}
	if v := strings.TrimSpace(f.Actor); v != "" {
		add("(actor_username LIKE ? OR actor_id = ?)", "%"+v+"%")
		// LIKE is case-insensitive for ASCII in SQLite; also match exact id.
		args = append(args, v)
	}
	if v := strings.TrimSpace(f.Action); v != "" {
		if strings.HasSuffix(v, "*") {
			add("action LIKE ?", strings.TrimSuffix(v, "*")+"%")
		} else {
			add("action = ?", v)
		}
	}
	if v := strings.TrimSpace(f.EntityType); v != "" {
		add("entity_type = ?", v)
	}
	if v := strings.TrimSpace(f.EntityID); v != "" {
		add("entity_id = ?", v)
	}
	if v := strings.TrimSpace(f.IP); v != "" {
		add("ip = ?", v)
	}
	if v := strings.ToLower(strings.TrimSpace(f.Outcome)); v != "" {
		add("outcome = ?", normalizeOutcome(v))
	}
	if v := parseTimeBound(f.From, false); v != "" {
		add("created_at >= ?", v)
	}
	if v := parseTimeBound(f.To, true); v != "" {
		add("created_at <= ?", v)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := w.DB.SQL.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs`+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = defaultQueryLimit
	}
	if limit > maxQueryLimit {
		limit = maxQueryLimit
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	query := `SELECT id, created_at, actor_type, actor_id, actor_username, actor_role, auth_method,
		ip, user_agent, action, entity_type, entity_id, summary, metadata, outcome, http_status
		FROM audit_logs` + clause + ` ORDER BY id DESC LIMIT ? OFFSET ?`
	qargs := append(append([]any{}, args...), limit, offset)
	rows, err := w.DB.SQL.QueryContext(ctx, query, qargs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]Record, 0)
	for rows.Next() {
		var rec Record
		var meta string
		if err := rows.Scan(&rec.ID, &rec.CreatedAt, &rec.ActorType, &rec.ActorID, &rec.ActorUsername,
			&rec.ActorRole, &rec.AuthMethod, &rec.IP, &rec.UserAgent, &rec.Action, &rec.EntityType,
			&rec.EntityID, &rec.Summary, &meta, &rec.Outcome, &rec.HTTPStatus); err != nil {
			return nil, 0, err
		}
		if !json.Valid([]byte(meta)) {
			meta = "{}"
		}
		rec.Metadata = json.RawMessage(meta)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func parseTimeBound(value string, end bool) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	layouts := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04", "2006-01-02"}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, value); err == nil {
			t = t.UTC()
			if end && layout == "2006-01-02" {
				t = t.Add(24*time.Hour - time.Nanosecond)
			}
			return t.Format(time.RFC3339Nano)
		}
	}
	return value
}

func normalizeOutcome(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "success", "ok":
		return "success"
	case "failure", "failed", "error":
		return "failure"
	case "denied", "forbidden", "unauthorized":
		return "denied"
	default:
		return "success"
	}
}

// OutcomeForStatus maps an HTTP status to an audit outcome.
func OutcomeForStatus(status int) string {
	switch {
	case status >= 200 && status < 400:
		return "success"
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests:
		return "denied"
	default:
		return "failure"
	}
}

// IsMutatingRequest reports whether a request may change state. It covers the
// standard mutating methods plus state-changing GET routes such as the OIDC
// callback and email verification link.
func IsMutatingRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/auth/oidc/callback", "/verify":
			return true
		}
	}
	return false
}

// FallbackEntry builds a generic audit entry for a mutating request that was
// not explicitly audited. route is the ServeMux pattern (or raw path).
func FallbackEntry(r *http.Request, route string, status int) Entry {
	if route == "" {
		route = r.URL.Path
	}
	routePath := route
	if idx := strings.Index(routePath, " "); idx >= 0 {
		routePath = strings.TrimSpace(routePath[idx+1:])
	}
	action := "http." + strings.ToLower(r.Method) + "." + routePath
	entityType, entityID := routeEntity(routePath)
	return Entry{
		Action:     action,
		EntityType: entityType,
		EntityID:   entityID,
		Summary:    strings.ToUpper(r.Method) + " " + route,
		Metadata: map[string]any{
			"method":  r.Method,
			"route":   route,
			"status":  status,
			"outcome": OutcomeForStatus(status),
		},
		Outcome:    OutcomeForStatus(status),
		HTTPStatus: status,
	}
}

// routeEntity extracts the entity type from a ServeMux pattern, e.g.
// "POST /api/v1/checkins/{id}" -> ("checkins", ""). It does not invent an id.
func routeEntity(route string) (string, string) {
	parts := strings.Split(strings.Trim(route, "/"), "/")
	entity := ""
	for _, p := range parts {
		if p == "" || strings.HasPrefix(p, "{") || p == "api" || p == "v1" || p == "admin" || p == "auth" || p == "me" {
			continue
		}
		entity = strings.TrimSuffix(p, "s")
		break
	}
	return entity, ""
}

// SanitizeMetadata recursively redacts secret-looking keys and bounds values.
func SanitizeMetadata(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sensitiveKey(k) {
			out[k] = "[redacted]"
			continue
		}
		out[k] = sanitizeValue(v, 0)
	}
	return out
}

func sanitizeValue(v any, depth int) any {
	if depth > 4 {
		return "[truncated]"
	}
	switch val := v.(type) {
	case nil, bool, int, int64, float64, json.Number:
		return val
	case string:
		return truncate(val, 500)
	case []string:
		out := make([]string, 0, len(val))
		for _, s := range val {
			out = append(out, truncate(s, 200))
		}
		return out
	case []any:
		out := make([]any, 0, len(val))
		for _, item := range val {
			out = append(out, sanitizeValue(item, depth+1))
		}
		return out
	case map[string]any:
		return SanitizeMetadata(val)
	case map[string]string:
		m := make(map[string]any, len(val))
		for k, s := range val {
			if sensitiveKey(k) {
				m[k] = "[redacted]"
			} else {
				m[k] = truncate(s, 500)
			}
		}
		return m
	default:
		return "[value]"
	}
}

func sensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	needles := []string{
		"password", "passwd", "secret", "token", "cookie", "authorization",
		"api_key", "apikey", "api-key", "private_key", "privatekey",
		"service_account", "serviceaccount", "credential", "session",
		"fcm", "oidc", "bearer", "hash",
	}
	for _, n := range needles {
		if strings.Contains(k, n) {
			return true
		}
	}
	return false
}

func marshalMetadata(meta map[string]any) string {
	if len(meta) == 0 {
		return "{}"
	}
	clean := SanitizeMetadata(meta)
	raw, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	if len(raw) > MaxMetadataBytes {
		return `{"truncated":true}`
	}
	return string(raw)
}

func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	// Trim on a rune boundary so stored UTF-8 stays valid.
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
