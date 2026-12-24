package api

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"sodapop/internal/auth"
	"sodapop/internal/media"
)

// castLinkTTL bounds how long a stream URL handed to a Chromecast stays valid.
// The receiver fetches the URL without the user's bearer token, so a short
// window keeps a leaked link from being useful for long.
const castLinkTTL = 10 * time.Minute

type castLink struct {
	MediaID   string
	OwnerID   string
	ExpiresAt time.Time
}

// castLinkStore is a single-instance, in-memory map of opaque stream tokens.
// Links do not survive a restart and are never shared between servers.
type castLinkStore struct {
	mu    sync.Mutex
	links map[string]castLink
	ttl   time.Duration
	now   func() time.Time
}

func newCastLinkStore() *castLinkStore {
	return &castLinkStore{
		links: map[string]castLink{},
		ttl:   castLinkTTL,
		now:   time.Now,
	}
}

func (s *castLinkStore) issue(mediaID, ownerID string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := s.now().Add(s.ttl)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, link := range s.links {
		if !link.ExpiresAt.After(now) {
			delete(s.links, key)
		}
	}
	s.links[token] = castLink{MediaID: mediaID, OwnerID: ownerID, ExpiresAt: expires}
	return token, expires, nil
}

func (s *castLinkStore) resolve(token string) (castLink, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	link, ok := s.links[token]
	if !ok {
		return castLink{}, false
	}
	if !link.ExpiresAt.After(s.now()) {
		delete(s.links, token)
		return castLink{}, false
	}
	return link, true
}

// createCastLink issues a short-lived stream URL for media the caller can see.
func (s *Server) createCastLink(w http.ResponseWriter, r *http.Request, tok *auth.APIToken) error {
	var in struct {
		MediaID string `json:"media_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&in); err != nil || in.MediaID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "media_id is required")
		return nil
	}
	ok, err := s.Media.CanView(r.Context(), tok.User.ID, in.MediaID)
	if err != nil {
		if errors.Is(err, media.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "not found")
			return nil
		}
		return err
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return nil
	}
	token, expires, err := s.castStore().issue(in.MediaID, tok.User.ID)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"token":      token,
			"path":       "/api/v1/cast/media/" + token,
			"expires_at": expires.UTC().Format(time.RFC3339),
		},
	})
	return nil
}

// castMedia serves a tokenized cast stream. The token is not a capability:
// view permission is re-checked for the issuing account on every request, so
// a takedown, unfriend or block revokes the stream immediately.
func (s *Server) castMedia(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, ok := s.castStore().resolve(token)
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	ok, err := s.Media.CanView(r.Context(), link.OwnerID, link.MediaID)
	if err != nil || !ok {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	rc, row, err := s.Media.Open(r.Context(), link.MediaID)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	defer rc.Close()

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if row.Mime != "" {
		w.Header().Set("Content-Type", row.Mime)
	}

	seeker, ok := rc.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(rc)
		if err != nil {
			http.Error(w, "could not read media", http.StatusInternalServerError)
			return
		}
		seeker = bytes.NewReader(data)
	}
	var modtime time.Time
	if file, ok := rc.(*os.File); ok {
		if info, err := file.Stat(); err == nil {
			modtime = info.ModTime()
		}
	}
	http.ServeContent(w, r, "", modtime, seeker)
}

func (s *Server) castStore() *castLinkStore {
	if s.castLinks == nil {
		s.castLinks = newCastLinkStore()
	}
	return s.castLinks
}
