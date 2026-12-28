package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sodapop/internal/audit"
	"sodapop/internal/auth"
)

const deviceApproveFailureLimit = 10

func deviceTime(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).UTC().Format("2 Jan 2006 15:04 UTC")
}

func (s *Server) renderDevice(w http.ResponseWriter, r *http.Request, status int, data map[string]any) {
	if _, ok := data["Title"]; !ok {
		data["Title"] = "Approve device sign-in"
	}
	s.render(w, r, status, "device", data)
}

// deviceApprovalPage is the signed-in browser half of the pairing flow. A
// manual code entry form is shown when no code was supplied.
func (s *Server) deviceApprovalPage(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	if u == nil {
		next := r.URL.RequestURI()
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	data := map[string]any{"Email": u.Email}
	rawCode := strings.TrimSpace(r.URL.Query().Get("code"))
	statusParam := strings.TrimSpace(r.URL.Query().Get("status"))

	if rawCode == "" {
		switch statusParam {
		case "approved":
			data["State"] = "approved"
			s.renderDevice(w, r, http.StatusOK, data)
		case "denied":
			data["State"] = "denied"
			s.renderDevice(w, r, http.StatusOK, data)
		case "expired":
			data["State"] = "expired"
			data["Message"] = "This sign-in request has expired. Start again from the device."
			s.renderDevice(w, r, http.StatusBadRequest, data)
		default:
			data["State"] = "entry"
			s.renderDevice(w, r, http.StatusOK, data)
		}
		return
	}

	code := auth.NormalizeDeviceCode(rawCode)
	if code == "" {
		data["State"] = "invalid"
		data["Code"] = truncateCode(rawCode)
		data["Message"] = "That code is not valid. Enter the 6-character code shown on your device."
		s.renderDevice(w, r, http.StatusBadRequest, data)
		return
	}
	req, err := s.Auth.GetDeviceRequest(r.Context(), code)
	if errors.Is(err, auth.ErrDeviceInvalid) {
		data["State"] = "invalid"
		data["Code"] = code
		data["Message"] = "That sign-in code is not valid. Check the code on your device and try again."
		s.renderDevice(w, r, http.StatusBadRequest, data)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data["Code"] = code
	data["DeviceName"] = req.DeviceName
	if data["DeviceName"] == "" {
		data["DeviceName"] = "Unknown device"
	}
	data["DeviceIP"] = req.IP
	data["RequestedAt"] = deviceTime(req.CreatedAt)
	switch req.State {
	case "approved":
		data["State"] = "approved"
		s.renderDevice(w, r, http.StatusOK, data)
	case "denied":
		data["State"] = "denied"
		s.renderDevice(w, r, http.StatusOK, data)
	case "expired":
		data["State"] = "expired"
		data["Message"] = "This sign-in request has expired. Start again from the device."
		s.renderDevice(w, r, http.StatusBadRequest, data)
	default:
		data["State"] = "pending"
		s.renderDevice(w, r, http.StatusOK, data)
	}
}

func truncateCode(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 12 {
		return raw[:12]
	}
	return raw
}

func (s *Server) deviceApproveFailed(w http.ResponseWriter, r *http.Request, userID string) bool {
	if s.Limiter == nil {
		return true
	}
	key := "device-approve-fail:" + userID + "|" + clientIP(r)
	if s.Limiter.Allow(key, deviceApproveFailureLimit, 15*time.Minute) {
		return true
	}
	w.Header().Set("Retry-After", "900")
	http.Error(w, "too many attempts; try again later", http.StatusTooManyRequests)
	return false
}

func (s *Server) deviceApprove(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	if u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !s.csrfOK(w, r) {
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	if err := s.Auth.ApproveDeviceAuthorization(r.Context(), u.ID, code); err != nil {
		if errors.Is(err, auth.ErrDeviceInvalid) {
			s.audit(r, audit.Entry{Action: "auth.device.approve.failure", EntityType: "device", Summary: u.Handle + " failed to approve device sign-in", Outcome: "failure", HTTPStatus: http.StatusBadRequest})
			if !s.deviceApproveFailed(w, r, u.ID) {
				return
			}
			norm := auth.NormalizeDeviceCode(code)
			if norm == "" {
				norm = truncateCode(code)
			}
			s.renderDevice(w, r, http.StatusBadRequest, map[string]any{
				"State":   "invalid",
				"Code":    norm,
				"Email":   u.Email,
				"Message": "This sign-in request is no longer valid. It may have expired, been cancelled, or already been approved by another account.",
			})
			return
		}
		s.fail(w, r, err)
		return
	}
	norm := auth.NormalizeDeviceCode(code)
	s.audit(r, audit.Entry{Action: "auth.device.approve", EntityType: "device", EntityID: norm, Summary: u.Handle + " approved device sign-in " + norm, HTTPStatus: http.StatusSeeOther})
	http.Redirect(w, r, "/auth/device?code="+url.QueryEscape(norm)+"&status=approved", http.StatusSeeOther)
}

func (s *Server) deviceDeny(w http.ResponseWriter, r *http.Request) {
	u := UserFromContext(r)
	if u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !s.csrfOK(w, r) {
		return
	}
	code := strings.TrimSpace(r.FormValue("code"))
	if err := s.Auth.DenyDeviceAuthorization(r.Context(), u.ID, code); err != nil {
		if errors.Is(err, auth.ErrDeviceInvalid) {
			s.audit(r, audit.Entry{Action: "auth.device.deny", EntityType: "device", Summary: u.Handle + " attempted to deny invalid device request", Outcome: "failure", HTTPStatus: http.StatusBadRequest})
			norm := auth.NormalizeDeviceCode(code)
			if norm == "" {
				norm = truncateCode(code)
			}
			s.renderDevice(w, r, http.StatusBadRequest, map[string]any{
				"State":   "invalid",
				"Code":    norm,
				"Email":   u.Email,
				"Message": "This sign-in request is no longer valid. It may have expired or already have been approved.",
			})
			return
		}
		s.fail(w, r, err)
		return
	}
	norm := auth.NormalizeDeviceCode(code)
	s.audit(r, audit.Entry{Action: "auth.device.deny", EntityType: "device", EntityID: norm, Summary: u.Handle + " denied device sign-in " + norm, HTTPStatus: http.StatusSeeOther})
	http.Redirect(w, r, "/auth/device?code="+url.QueryEscape(norm)+"&status=denied", http.StatusSeeOther)
}
