package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/store"
)

type serverSetupResponse struct {
	ServerName                 string `json:"server_name"`
	SetupRequired              bool   `json:"setup_required"`
	DisplayName                string `json:"display_name"`
	Description                string `json:"description"`
	RegistrationMode           string `json:"registration_mode"`
	DirectoryEnabled           bool   `json:"directory_enabled"`
	PowEnabled                 bool   `json:"pow_enabled"`
	EmailVerificationRequired  bool   `json:"email_verification_required"`
	EmailVerificationAvailable bool   `json:"email_verification_available"`
}

func (s *Server) setupResponse(settings *store.ServerSettings) serverSetupResponse {
	return serverSetupResponse{
		ServerName:                 s.cfg.ServerName,
		SetupRequired:              !settings.SetupCompleted,
		DisplayName:                settings.DisplayName,
		Description:                settings.Description,
		RegistrationMode:           settings.RegistrationMode,
		DirectoryEnabled:           settings.DirectoryEnabled,
		PowEnabled:                 settings.PowEnabled,
		EmailVerificationRequired:  settings.EmailVerificationRequired,
		EmailVerificationAvailable: s.cfg.Mailer != nil,
	}
}

// GET /api/v1/server/users — server admin only. Lists local accounts oldest-first.
func (s *Server) handleListServerUsers(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	q := r.URL.Query()
	users, total, err := s.store.ListUsersForAdmin(r.Context(), q.Get("q"), parseLimit(q, 50))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		m := s.publicUserJSON(u)
		m["is_server_admin"] = u.IsAdmin
		m["dm_policy"] = u.DMPolicy
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out, "total": total})
}

// GET /api/v1/server/communities — server admin only. Lists hosted communities.
func (s *Server) handleListServerCommunities(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	q := r.URL.Query()
	communities, total, err := s.svc.AdminListCommunities(r.Context(), ai.user, q.Get("q"), parseLimit(q, 50))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"communities": communities, "total": total})
}

// GET /api/v1/server/setup — server admin only. Returns current settings and
// whether first-run setup is still required.
func (s *Server) handleGetServerSetup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	settings, err := s.store.GetServerSettings(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "server.settings.updated", s.cfg.ServerName, "")
	writeJSON(w, http.StatusOK, s.setupResponse(settings))
}

// POST /api/v1/server/setup — server admin only. Applies initial settings and
// marks the first-run setup as completed.
func (s *Server) handleCompleteServerSetup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	var in core.ServerSettingsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if in.EmailVerificationRequired != nil && *in.EmailVerificationRequired && s.cfg.Mailer == nil {
		writeError(w, http.StatusBadRequest, "email_unavailable", "email verification requires SMTP configuration (LINOA_SMTP_ADDR and LINOA_SMTP_FROM)")
		return
	}
	settings, err := s.svc.UpdateServerSettings(r.Context(), ai.user, in, true)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "server.setup.completed", s.cfg.ServerName, "")
	writeJSON(w, http.StatusOK, s.setupResponse(settings))
}

// PATCH /api/v1/server/settings — server admin only. Updates server settings.
func (s *Server) handleUpdateServerSettings(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	var in core.ServerSettingsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if in.EmailVerificationRequired != nil && *in.EmailVerificationRequired && s.cfg.Mailer == nil {
		writeError(w, http.StatusBadRequest, "email_unavailable", "email verification requires SMTP configuration (LINOA_SMTP_ADDR and LINOA_SMTP_FROM)")
		return
	}
	settings, err := s.svc.UpdateServerSettings(r.Context(), ai.user, in, false)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "server.settings.updated", s.cfg.ServerName, "")
	writeJSON(w, http.StatusOK, s.setupResponse(settings))
}
