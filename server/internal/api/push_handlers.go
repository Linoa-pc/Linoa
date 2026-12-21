package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
	"github.com/studio-nosa/linoa/server/internal/webpush"
)

func (s *Server) handlePushKey(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	writeJSON(w, http.StatusOK, map[string]any{"public_key": s.cfg.VAPIDPublicKey})
}

func (s *Server) handleListPushSubscriptions(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	subs, err := s.store.ListPushSubscriptionsByUser(r.Context(), ai.user.UserID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		out = append(out, map[string]any{
			"subscription_id": sub.SubscriptionID,
			"provider":        sub.Provider,
			"device_id":       sub.DeviceID,
			"endpoint":        sub.Endpoint,
			"created_at":      sub.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": out})
}

func (s *Server) handleCreatePushSubscription(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		DeviceID string `json:"device_id"`
		Provider string `json:"provider"`
		Endpoint string `json:"endpoint"`
		Token    string `json:"token"`
		Keys     *struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	req.Provider = strings.TrimSpace(req.Provider)
	if req.DeviceID == "" || req.Provider == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_id and provider are required")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), req.DeviceID)
	if err != nil || dev.UserID != ai.user.UserID || dev.RevokedAt != nil {
		writeError(w, http.StatusForbidden, "forbidden", "device does not belong to this account")
		return
	}
	p256dh, auth := "", ""
	if req.Keys != nil {
		p256dh = strings.TrimSpace(req.Keys.P256dh)
		auth = strings.TrimSpace(req.Keys.Auth)
	}
	switch req.Provider {
	case "webpush":
		if strings.TrimSpace(req.Endpoint) == "" || p256dh == "" || auth == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "webpush requires endpoint, keys.p256dh, and keys.auth")
			return
		}
	case "unifiedpush":
		if err := webpush.ValidateUnifiedPushEndpoint(strings.TrimSpace(req.Endpoint)); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "unifiedpush requires a valid https endpoint URL")
			return
		}
	case "apns", "fcm":
		if strings.TrimSpace(req.Token) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "apns/fcm require a device token")
			return
		}
	}
	now := formatTime(time.Now())
	sub := &store.PushSubscription{
		SubscriptionID: ulid.New("psh"),
		UserID:         ai.user.UserID,
		DeviceID:       req.DeviceID,
		Provider:       req.Provider,
		Endpoint:       strings.TrimSpace(req.Endpoint),
		P256dh:         p256dh,
		Auth:           auth,
		Token:          strings.TrimSpace(req.Token),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	saved, err := s.store.UpsertPushSubscription(r.Context(), sub)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"subscription": map[string]any{
			"subscription_id": saved.SubscriptionID,
			"provider":        saved.Provider,
			"device_id":       saved.DeviceID,
			"created_at":      saved.CreatedAt,
		},
	})
}

func (s *Server) handleDeletePushSubscription(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.store.DeletePushSubscription(r.Context(), ai.user.UserID, r.PathValue("subscription_id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "push subscription not found")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
