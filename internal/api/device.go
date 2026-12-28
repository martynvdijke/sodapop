package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"sodapop/internal/audit"
	"sodapop/internal/auth"
)

func writeDeviceJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if payload != nil {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func writeDeviceError(w http.ResponseWriter, status int, code, description string) {
	body := map[string]any{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	writeDeviceJSON(w, status, body)
}

func decodeDeviceJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<15)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return false
	}
	return true
}

// deviceStart handles POST /auth/device/start. It is public, takes no cookies
// or CSRF token, and returns the device/user codes once.
func (s *Server) deviceStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := s.clientIP(r)
	if s.Limiter != nil {
		if !s.Limiter.Allow("device-start-hour:"+ip, 10, time.Hour) ||
			!s.Limiter.Allow("device-start-burst:"+ip, 5, time.Minute) {
			s.auditAPI(r, nil, audit.Entry{Action: "auth.device.start.failure", EntityType: "device", AuthMethod: "device", Outcome: "denied", HTTPStatus: http.StatusTooManyRequests, Summary: "device pairing start rate limited", Metadata: map[string]any{"reason": "rate_limited"}})
			w.Header().Set("Retry-After", "60")
			writeDeviceError(w, http.StatusTooManyRequests, "rate_limited", "too many pairing attempts; try again later")
			return
		}
	}
	var in struct {
		DeviceName string `json:"device_name"`
	}
	if !decodeDeviceJSON(w, r, &in) {
		return
	}
	deviceName := strings.TrimSpace(in.DeviceName)
	if deviceName == "" {
		deviceName = strings.TrimSpace(r.UserAgent())
		if deviceName == "" {
			deviceName = "Device at " + r.Host
		}
	}
	start, err := s.Auth.StartDeviceAuthorization(r.Context(), ip, deviceName)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("device pairing start failed", "err", err)
		}
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "could not start pairing")
		return
	}
	s.auditAPI(r, nil, audit.Entry{Action: "auth.device.start", EntityType: "device", ActorUsername: deviceName, AuthMethod: "device", HTTPStatus: http.StatusOK, Summary: "device pairing started for " + deviceName, Metadata: map[string]any{"device_name": deviceName}})
	writeDeviceJSON(w, http.StatusOK, map[string]any{
		"device_code":               start.DeviceCode,
		"user_code":                 start.UserCode,
		"verification_uri":          start.VerificationURI,
		"verification_uri_complete": start.VerificationURIComplete,
		"expires_in":                start.ExpiresIn,
		"interval":                  start.Interval,
	})
}

// devicePoll handles POST /auth/device/poll. It is public and mirrors RFC 8628
// error codes. A successful poll mints a scoped personal API token.
func (s *Server) devicePoll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := s.clientIP(r)
	if s.Limiter != nil && !s.Limiter.Allow("device-poll:"+ip, 60, time.Minute) {
		w.Header().Set("Retry-After", "60")
		writeDeviceError(w, http.StatusTooManyRequests, "rate_limited", "too many pairing polls; try again later")
		return
	}
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if !decodeDeviceJSON(w, r, &in) {
		return
	}
	deviceCode := strings.TrimSpace(in.DeviceCode)
	if deviceCode == "" {
		writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "the device code is invalid or already used")
		return
	}
	tok, err := s.Auth.PollDeviceAuthorization(r.Context(), deviceCode)
	switch {
	case errors.Is(err, auth.ErrDevicePending):
		w.Header().Set("Retry-After", "2")
		writeDeviceError(w, http.StatusBadRequest, "authorization_pending", "the authorization request is still pending")
		return
	case errors.Is(err, auth.ErrDeviceSlowDown):
		w.Header().Set("Retry-After", "5")
		writeDeviceError(w, http.StatusBadRequest, "slow_down", "polling too frequently; wait before polling again")
		return
	case errors.Is(err, auth.ErrDeviceDenied), errors.Is(err, auth.ErrAccountDisabled):
		writeDeviceError(w, http.StatusBadRequest, "access_denied", "the authorization request was denied")
		return
	case errors.Is(err, auth.ErrDeviceExpired):
		writeDeviceError(w, http.StatusBadRequest, "expired_token", "the device code has expired")
		return
	case errors.Is(err, auth.ErrDeviceInvalid):
		writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "the device code is invalid or already used")
		return
	case err != nil:
		if s.Log != nil {
			s.Log.Error("device pairing poll failed", "err", err)
		}
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "could not complete pairing")
		return
	}
	s.auditAPI(r, nil, audit.Entry{Action: "auth.device.exchange", EntityType: "user", EntityID: tok.User.ID, ActorType: "user", ActorID: tok.User.ID, ActorUsername: tok.User.Handle, ActorRole: string(tok.User.Role), AuthMethod: "device", HTTPStatus: http.StatusOK, Summary: tok.User.Handle + " completed device pairing and minted a token", Metadata: map[string]any{"method": "device"}})
	s.auditAPI(r, nil, audit.Entry{Action: "auth.token.create", EntityType: "token", ActorType: "user", ActorID: tok.User.ID, ActorUsername: tok.User.Handle, ActorRole: string(tok.User.Role), AuthMethod: "device", HTTPStatus: http.StatusOK, Summary: tok.User.Handle + " created API token via device pairing", Metadata: map[string]any{"method": "device"}})
	writeDeviceJSON(w, http.StatusOK, map[string]any{
		"token":      tok.Token,
		"token_type": "Bearer",
		"expires_in": 0,
		"user": map[string]any{
			"id":       tok.User.ID,
			"name":     tok.User.DisplayName,
			"username": tok.User.Handle,
			"email":    tok.User.Email,
			"role":     string(tok.User.Role),
		},
	})
}
