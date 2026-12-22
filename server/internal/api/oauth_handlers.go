package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	oauthAccessTokenTTL  = time.Hour
	oauthRefreshTokenTTL = 30 * 24 * time.Hour
	oauthCodeTTL         = 5 * time.Minute
)

var (
	oauthScopeOrder = []string{"profile", "read", "write", "gateway", "e2ee"}
	oauthScopeInfo  = map[string]string{
		"profile": "Read your basic profile and user information",
		"read":    "Read communities, channels, messages, members, search, and bookmarks",
		"write":   "Send and manage messages, reactions, read state, bookmarks, and profile changes",
		"gateway": "Connect to the real-time WebSocket gateway",
		"e2ee":    "Use end-to-end encryption keys, envelopes, attachments, and backups",
	}
	oauthCodeChallengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	oauthCodeVerifierRe  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

type oauthAuthContext struct {
	Token  *store.OAuthToken
	App    *store.OAuthApp
	Scopes map[string]bool
}

func oauthScopeSet(scope string) map[string]bool {
	out := map[string]bool{}
	for _, s := range strings.Fields(scope) {
		out[s] = true
	}
	return out
}

func normalizeOAuthScopes(requested []string) ([]string, error) {
	if len(requested) == 0 {
		requested = append([]string(nil), oauthScopeOrder...)
	}
	set := map[string]bool{}
	for _, raw := range requested {
		for _, s := range strings.Fields(raw) {
			if _, ok := oauthScopeInfo[s]; !ok {
				return nil, errors.New("unsupported scope: " + s)
			}
			set[s] = true
		}
	}
	out := make([]string, 0, len(set))
	for _, s := range oauthScopeOrder {
		if set[s] {
			out = append(out, s)
			delete(set, s)
		}
	}
	for s := range set {
		return nil, errors.New("unsupported scope: " + s)
	}
	return out, nil
}

func oauthScopesSubset(requested, allowed []string) bool {
	allowedSet := map[string]bool{}
	for _, s := range allowed {
		allowedSet[s] = true
	}
	for _, s := range requested {
		if !allowedSet[s] {
			return false
		}
	}
	return true
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func validateOAuthRedirectURI(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return errors.New("redirect_uri must be 1-2048 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return errors.New("redirect_uri must be an absolute URL")
	}
	if u.User != nil {
		return errors.New("redirect_uri must not contain user info")
	}
	if u.Fragment != "" {
		return errors.New("redirect_uri must not contain a fragment")
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return errors.New("redirect_uri must include a host")
		}
	case "http":
		if u.Host == "" || !isLoopbackHost(u.Hostname()) {
			return errors.New("http redirect_uri is only allowed for localhost loopback")
		}
	case "linoa":
		if u.Host == "" && u.Path == "" {
			return errors.New("redirect_uri must include a callback target")
		}
	default:
		return errors.New("redirect_uri scheme must be https, loopback http, or linoa")
	}
	return nil
}

func isOAuthRedirectAllowed(app *store.OAuthApp, redirectURI string) bool {
	for _, allowed := range app.RedirectURIs {
		if allowed == redirectURI {
			return true
		}
	}
	return false
}

func (s *Server) oauthAppJSON(a *store.OAuthApp, secret string) map[string]any {
	clientType := "public"
	if a.ClientSecretHash != nil {
		clientType = "confidential"
	}
	out := map[string]any{
		"app_id":        a.AppID,
		"name":          a.Name,
		"description":   a.Description,
		"client_id":     a.ClientID,
		"client_type":   clientType,
		"redirect_uris": a.RedirectURIs,
		"scopes":        a.Scopes,
		"created_at":    a.CreatedAt,
	}
	if secret != "" {
		out["client_secret"] = secret
	}
	return out
}

func (s *Server) handleOAuthListApps(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	apps, err := s.store.ListOAuthAppsByOwner(r.Context(), ai.user.UserID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(apps))
	for _, app := range apps {
		out = append(out, s.oauthAppJSON(app, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
}

func (s *Server) handleOAuthCreateApp(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Name         string   `json:"name"`
		Description  string   `json:"description"`
		RedirectURIs []string `json:"redirect_uris"`
		Scopes       []string `json:"scopes"`
		ClientType   string   `json:"client_type"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
		writeError(w, http.StatusBadRequest, "invalid_request", "name must be 1-80 characters")
		return
	}
	description := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(description) > 500 {
		writeError(w, http.StatusBadRequest, "invalid_request", "description must be at most 500 characters")
		return
	}
	redirects := make([]string, 0, len(req.RedirectURIs))
	seenRedirects := map[string]bool{}
	for _, raw := range req.RedirectURIs {
		u := strings.TrimSpace(raw)
		if u == "" || seenRedirects[u] {
			continue
		}
		if err := validateOAuthRedirectURI(u); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		seenRedirects[u] = true
		redirects = append(redirects, u)
	}
	if len(redirects) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "at least one redirect_uri is required")
		return
	}
	if len(redirects) > 5 {
		writeError(w, http.StatusBadRequest, "invalid_request", "at most 5 redirect_uris are allowed")
		return
	}
	scopes, err := normalizeOAuthScopes(req.Scopes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	clientType := strings.ToLower(strings.TrimSpace(req.ClientType))
	if clientType == "" {
		clientType = "public"
	}
	if clientType != "public" && clientType != "confidential" {
		writeError(w, http.StatusBadRequest, "invalid_request", "client_type must be public or confidential")
		return
	}
	now := formatTime(time.Now())
	app := &store.OAuthApp{
		AppID:        ulid.New("app"),
		OwnerUserID:  ai.user.UserID,
		Name:         name,
		Description:  description,
		ClientID:     ulid.New("cid"),
		RedirectURIs: redirects,
		Scopes:       scopes,
		CreatedAt:    now,
	}
	secret := ""
	if clientType == "confidential" {
		secret, err = auth.NewToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to generate client secret")
			return
		}
		secret = "csec_" + secret
		hash := auth.HashToken(secret)
		app.ClientSecretHash = &hash
	}
	if err := s.store.CreateOAuthApp(r.Context(), app); err != nil {
		s.writeCoreError(w, err)
		return
	}
	var secretValue any
	if secret != "" {
		secretValue = secret
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"app":           s.oauthAppJSON(app, secret),
		"client_secret": secretValue,
	})
}

func (s *Server) handleOAuthDeleteApp(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.store.RevokeOAuthApp(r.Context(), r.PathValue("app_id"), ai.user.UserID, formatTime(time.Now())); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "app not found")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleOAuthConnectedList(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	tokens, err := s.store.ListOAuthTokensByUser(r.Context(), ai.user.UserID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(tokens))
	for _, token := range tokens {
		if isExpired(token.RefreshExpiresAt) {
			continue
		}
		app, err := s.store.GetOAuthApp(r.Context(), token.AppID)
		if err != nil || app.RevokedAt != nil {
			continue
		}
		entry := map[string]any{
			"token_id":    token.TokenID,
			"app_id":      app.AppID,
			"name":        app.Name,
			"description": app.Description,
			"client_id":   app.ClientID,
			"scopes":      strings.Fields(token.Scope),
			"created_at":  token.CreatedAt,
			"expires_at":  token.RefreshExpiresAt,
		}
		if token.LastUsedAt != nil {
			entry["last_used_at"] = *token.LastUsedAt
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": out})
}

func (s *Server) handleOAuthConnectedRevoke(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.store.RevokeOAuthTokenForUser(r.Context(), r.PathValue("token_id"), ai.user.UserID, formatTime(time.Now())); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "connection not found")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

type oauthAuthorizeInput struct {
	ClientID            string `json:"client_id"`
	ResponseType        string `json:"response_type"`
	RedirectURI         string `json:"redirect_uri"`
	Scope               string `json:"scope"`
	State               string `json:"state"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	Decision            string `json:"decision"`
}

func (s *Server) validateOAuthAuthorize(r *http.Request, in oauthAuthorizeInput) (*store.OAuthApp, []string, error) {
	if in.ResponseType != "" && in.ResponseType != "code" {
		return nil, nil, errors.New("response_type must be code")
	}
	if strings.TrimSpace(in.ClientID) == "" {
		return nil, nil, errors.New("client_id is required")
	}
	app, err := s.store.GetOAuthAppByClientID(r.Context(), strings.TrimSpace(in.ClientID))
	if err != nil || app.RevokedAt != nil {
		return nil, nil, errors.New("unknown or revoked client_id")
	}
	if !isOAuthRedirectAllowed(app, in.RedirectURI) {
		return nil, nil, errors.New("redirect_uri is not registered for this app")
	}
	if in.CodeChallengeMethod != "S256" {
		return nil, nil, errors.New("code_challenge_method must be S256")
	}
	if !oauthCodeChallengeRe.MatchString(in.CodeChallenge) {
		return nil, nil, errors.New("code_challenge must be a base64url SHA-256 challenge")
	}
	requestedScopes := strings.Fields(in.Scope)
	if len(requestedScopes) == 0 {
		requestedScopes = app.Scopes
	}
	scopes, err := normalizeOAuthScopes(requestedScopes)
	if err != nil {
		return nil, nil, err
	}
	if !oauthScopesSubset(scopes, app.Scopes) {
		return nil, nil, errors.New("requested scope is not allowed for this app")
	}
	return app, scopes, nil
}

func (s *Server) oauthRedirectWith(redirectURI string, params map[string]string) (string, error) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *Server) handleOAuthAuthorizeInfo(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	q := r.URL.Query()
	in := oauthAuthorizeInput{
		ClientID:            q.Get("client_id"),
		ResponseType:        q.Get("response_type"),
		RedirectURI:         q.Get("redirect_uri"),
		Scope:               q.Get("scope"),
		State:               q.Get("state"),
		CodeChallenge:       q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method"),
	}
	app, scopes, err := s.validateOAuthAuthorize(r, in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ownerHandle := ""
	if owner, err := s.store.GetUserByID(r.Context(), app.OwnerUserID); err == nil && owner.DeletedAt == nil {
		ownerHandle = handle.Format(owner.Localpart, s.cfg.ServerName)
	}
	clientType := "public"
	if app.ClientSecretHash != nil {
		clientType = "confidential"
	}
	desc := map[string]string{}
	for _, scope := range scopes {
		desc[scope] = oauthScopeInfo[scope]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app": map[string]any{
			"app_id":       app.AppID,
			"name":         app.Name,
			"description":  app.Description,
			"client_id":    app.ClientID,
			"client_type":  clientType,
			"owner_handle": ownerHandle,
		},
		"redirect_uri":       in.RedirectURI,
		"scopes":             scopes,
		"scope_descriptions": desc,
		"scope":              strings.Join(scopes, " "),
		"state":              in.State,
		"requested_by":       ai.user.Localpart + "@" + s.cfg.ServerName,
	})
}

func (s *Server) handleOAuthAuthorizeDecision(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in oauthAuthorizeInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if in.ResponseType == "" {
		in.ResponseType = "code"
	}
	app, scopes, err := s.validateOAuthAuthorize(r, in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if in.Decision != "approve" && in.Decision != "deny" {
		writeError(w, http.StatusBadRequest, "invalid_request", "decision must be approve or deny")
		return
	}
	if in.Decision == "deny" {
		redirectURL, err := s.oauthRedirectWith(in.RedirectURI, map[string]string{
			"error":             "access_denied",
			"error_description": "The user denied the authorization request",
			"state":             in.State,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"redirect_url": redirectURL})
		return
	}
	code, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to generate authorization code")
		return
	}
	now := time.Now().UTC()
	rec := &store.OAuthCode{
		CodeHash:            auth.HashToken(code),
		AppID:               app.AppID,
		UserID:              ai.user.UserID,
		RedirectURI:         in.RedirectURI,
		Scope:               strings.Join(scopes, " "),
		CodeChallenge:       in.CodeChallenge,
		CodeChallengeMethod: "S256",
		ExpiresAt:           formatTime(now.Add(oauthCodeTTL)),
		CreatedAt:           formatTime(now),
	}
	if err := s.store.CreateOAuthCode(r.Context(), rec); err != nil {
		s.writeCoreError(w, err)
		return
	}
	redirectURL, err := s.oauthRedirectWith(in.RedirectURI, map[string]string{
		"code":  code,
		"state": in.State,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"redirect_url": redirectURL})
}

func parseOAuthFormOrJSON(r *http.Request) (map[string]string, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, err
		}
		for k, v := range raw {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
		return out, nil
	}
	vals, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	for k, v := range vals {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out, nil
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]any{
		"error":             code,
		"error_description": description,
	})
}

func (s *Server) oauthClientAuthenticate(r *http.Request, params map[string]string) (*store.OAuthApp, string, error) {
	clientID := strings.TrimSpace(params["client_id"])
	clientSecret := params["client_secret"]
	if user, pass, ok := r.BasicAuth(); ok {
		if clientID == "" {
			clientID = user
		}
		if clientSecret == "" {
			clientSecret = pass
		}
	}
	if clientID == "" {
		return nil, "", errors.New("client_id is required")
	}
	app, err := s.store.GetOAuthAppByClientID(r.Context(), clientID)
	if err != nil || app.RevokedAt != nil {
		return nil, "", errors.New("unknown or revoked client_id")
	}
	if app.ClientSecretHash != nil {
		if clientSecret == "" || subtle.ConstantTimeCompare([]byte(auth.HashToken(clientSecret)), []byte(*app.ClientSecretHash)) != 1 {
			return nil, "", errors.New("invalid client credentials")
		}
	}
	return app, clientID, nil
}

func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	params, err := parseOAuthFormOrJSON(r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed request body")
		return
	}
	app, _, err := s.oauthClientAuthenticate(r, params)
	if err != nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", err.Error())
		return
	}
	now := time.Now().UTC()
	nowStr := formatTime(now)
	respondTokens := func(token *store.OAuthToken, access, refresh string) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token":  access,
			"token_type":    "Bearer",
			"expires_in":    int(oauthAccessTokenTTL.Seconds()),
			"refresh_token": refresh,
			"scope":         token.Scope,
			"app_id":        app.AppID,
		})
	}
	switch params["grant_type"] {
	case "authorization_code":
		code := strings.TrimSpace(params["code"])
		redirectURI := params["redirect_uri"]
		verifier := params["code_verifier"]
		if code == "" || redirectURI == "" || verifier == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required")
			return
		}
		if !oauthCodeVerifierRe.MatchString(verifier) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid code_verifier")
			return
		}
		rec, err := s.store.TakeOAuthCode(r.Context(), auth.HashToken(code))
		if err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
			return
		}
		if rec.AppID != app.AppID || rec.RedirectURI != redirectURI || rec.CodeChallengeMethod != "S256" || isExpired(rec.ExpiresAt) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code does not match this request")
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		expected := base64.RawURLEncoding.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(expected), []byte(rec.CodeChallenge)) != 1 {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
		user, err := s.store.GetUserByID(r.Context(), rec.UserID)
		if err != nil || user.DeletedAt != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "account not found")
			return
		}
		access, err := auth.NewToken()
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
			return
		}
		refresh, err := auth.NewToken()
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
			return
		}
		dev := &store.Device{DeviceID: ulid.New("dev"), UserID: user.UserID, Name: "App: " + app.Name, CreatedAt: nowStr}
		if err := s.store.CreateDevice(r.Context(), dev); err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to create app device")
			return
		}
		token := &store.OAuthToken{
			TokenID:          ulid.New("otk"),
			AppID:            app.AppID,
			UserID:           user.UserID,
			DeviceID:         dev.DeviceID,
			AccessTokenHash:  auth.HashToken(access),
			RefreshTokenHash: auth.HashToken(refresh),
			Scope:            rec.Scope,
			AccessExpiresAt:  formatTime(now.Add(oauthAccessTokenTTL)),
			RefreshExpiresAt: formatTime(now.Add(oauthRefreshTokenTTL)),
			CreatedAt:        nowStr,
		}
		if err := s.store.CreateOAuthToken(r.Context(), token); err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to save token")
			return
		}
		respondTokens(token, access, refresh)
	case "refresh_token":
		refreshRaw := strings.TrimSpace(params["refresh_token"])
		if refreshRaw == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
			return
		}
		hash := auth.HashToken(refreshRaw)
		token, err := s.store.GetOAuthTokenByRefreshHash(r.Context(), hash)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				if tokenID, used, lookupErr := s.store.OAuthRefreshWasUsed(r.Context(), hash); lookupErr == nil && used {
					_ = s.store.RevokeOAuthToken(r.Context(), tokenID, nowStr)
				}
			}
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
			return
		}
		if token.AppID != app.AppID || token.RevokedAt != nil || isExpired(token.RefreshExpiresAt) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired refresh token")
			return
		}
		dev, err := s.store.GetDevice(r.Context(), token.DeviceID)
		if err != nil || dev.RevokedAt != nil || dev.UserID != token.UserID {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "app device was revoked")
			return
		}
		access, err := auth.NewToken()
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
			return
		}
		refresh, err := auth.NewToken()
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
			return
		}
		if err := s.store.RotateOAuthToken(r.Context(), token.TokenID, hash,
			auth.HashToken(access), formatTime(now.Add(oauthAccessTokenTTL)),
			auth.HashToken(refresh), formatTime(now.Add(oauthRefreshTokenTTL)),
			nowStr,
		); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
			return
		}
		respondTokens(token, access, refresh)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (s *Server) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	params, err := parseOAuthFormOrJSON(r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed request body")
		return
	}
	raw := strings.TrimSpace(params["token"])
	if raw == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "token is required")
		return
	}
	hash := auth.HashToken(raw)
	token, err := s.store.GetOAuthTokenByAccessHash(r.Context(), hash)
	if err != nil {
		token, err = s.store.GetOAuthTokenByRefreshHash(r.Context(), hash)
	}
	if err == nil && token != nil {
		if clientID := strings.TrimSpace(params["client_id"]); clientID != "" {
			if app, appErr := s.store.GetOAuthApp(r.Context(), token.AppID); appErr == nil && app.ClientID != clientID {
				writeOAuthError(w, http.StatusBadRequest, "invalid_client", "token was not issued to this client_id")
				return
			}
		}
		_ = s.store.RevokeOAuthToken(r.Context(), token.TokenID, formatTime(time.Now()))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// oauthAllows checks whether an OAuth access token with the given scopes may
// call a client API route. Account-security, admin, bot-management, and OAuth
// management routes require a first-party session.
func oauthAllows(method, path string, scopes map[string]bool) bool {
	if strings.HasPrefix(path, "/api/v1/auth/") ||
		strings.HasPrefix(path, "/api/v1/server/") ||
		strings.HasPrefix(path, "/api/v1/bots/") ||
		strings.HasPrefix(path, "/api/v1/oauth/") {
		return false
	}
	if method == http.MethodDelete && (path == "/api/v1/users/@me" || strings.HasPrefix(path, "/api/v1/devices/")) {
		return false
	}
	e2eePath := strings.HasPrefix(path, "/api/v1/e2ee/") ||
		strings.HasPrefix(path, "/api/v1/users/@me/identity-key") ||
		(strings.HasPrefix(path, "/api/v1/devices/") &&
			(strings.HasSuffix(path, "/key") || strings.HasSuffix(path, "/key-packages") || strings.HasSuffix(path, "/certificate")))
	if e2eePath {
		return scopes["e2ee"]
	}
	if method == http.MethodGet || method == http.MethodHead {
		if strings.HasPrefix(path, "/api/v1/users/") && !strings.HasPrefix(path, "/api/v1/users/@me/notification-prefs") {
			return scopes["profile"] || scopes["read"]
		}
		return scopes["read"]
	}
	return scopes["write"]
}
