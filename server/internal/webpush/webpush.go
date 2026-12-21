// Package webpush implements RFC 8030 Web Push delivery with RFC 8291
// aes128gcm payload encryption and RFC 8292 VAPID authentication.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
	"golang.org/x/crypto/hkdf"
)

type storedKeys struct {
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	Subject    string `json:"subject"`
}

// Keys holds the server's VAPID signing key pair.
type Keys struct {
	PublicKey  string
	PrivateKey string
	Subject    string
	priv       *ecdsa.PrivateKey
	pubBytes   []byte
}

func encodeB64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeB64URL(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty base64url value")
	}
	if b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return nil, errors.New("invalid base64url value")
}

func keysFromStored(stored storedKeys, fallbackSubject string) (*Keys, error) {
	privBytes, err := decodeB64URL(stored.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("webpush: decode private key: %w", err)
	}
	pubBytes, err := decodeB64URL(stored.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("webpush: decode public key: %w", err)
	}
	d := new(big.Int).SetBytes(privBytes)
	x, y := elliptic.Unmarshal(elliptic.P256(), pubBytes)
	if x == nil || y == nil {
		return nil, errors.New("webpush: invalid VAPID public key")
	}
	subject := stored.Subject
	if subject == "" {
		subject = fallbackSubject
	}
	return &Keys{
		PublicKey:  encodeB64URL(pubBytes),
		PrivateKey: stored.PrivateKey,
		Subject:    subject,
		priv:       &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, D: d},
		pubBytes:   pubBytes,
	}, nil
}

// LoadOrCreateKeys loads the VAPID key file or generates a new P-256 key pair.
func LoadOrCreateKeys(path, subject string) (*Keys, error) {
	if raw, err := os.ReadFile(path); err == nil {
		var stored storedKeys
		if err := json.Unmarshal(raw, &stored); err != nil {
			return nil, fmt.Errorf("webpush: parse VAPID keys: %w", err)
		}
		return keysFromStored(stored, subject)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("webpush: read VAPID keys: %w", err)
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("webpush: generate VAPID key: %w", err)
	}
	pubBytes := elliptic.Marshal(elliptic.P256(), priv.X, priv.Y)
	dBytes := make([]byte, 32)
	priv.D.FillBytes(dBytes)
	stored := storedKeys{
		PublicKey:  encodeB64URL(pubBytes),
		PrivateKey: encodeB64URL(dBytes),
		Subject:    subject,
	}
	raw, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, fmt.Errorf("webpush: write VAPID keys: %w", err)
	}
	return keysFromStored(stored, subject)
}

func (k *Keys) vapidJWT(audience string) (string, error) {
	header := encodeB64URL([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claimsRaw, err := json.Marshal(map[string]any{
		"aud": audience,
		"exp": time.Now().Add(12 * time.Hour).Unix(),
		"sub": k.Subject,
	})
	if err != nil {
		return "", err
	}
	claims := encodeB64URL(claimsRaw)
	signingInput := header + "." + claims
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + encodeB64URL(sig), nil
}

func hkdfExpand(secret, salt, info []byte, n int) ([]byte, error) {
	prk := hkdf.Extract(sha256.New, secret, salt)
	out := make([]byte, n)
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prk, info), out); err != nil {
		return nil, err
	}
	return out, nil
}

func encryptPayload(payload []byte, p256dh, authSecret string) ([]byte, error) {
	uaBytes, err := decodeB64URL(p256dh)
	if err != nil {
		return nil, fmt.Errorf("bad p256dh: %w", err)
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaBytes)
	if err != nil {
		return nil, fmt.Errorf("bad p256dh key: %w", err)
	}
	authBytes, err := decodeB64URL(authSecret)
	if err != nil {
		return nil, fmt.Errorf("bad auth secret: %w", err)
	}
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	asBytes := eph.PublicKey().Bytes()
	shared, err := eph.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	keyInfo := make([]byte, 0, len("WebPush: info\x00")+len(uaBytes)+len(asBytes))
	keyInfo = append(keyInfo, []byte("WebPush: info\x00")...)
	keyInfo = append(keyInfo, uaBytes...)
	keyInfo = append(keyInfo, asBytes...)
	ikm, err := hkdfExpand(shared, authBytes, keyInfo, 32)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	cek, err := hkdfExpand(ikm, salt, []byte("Content-Encoding: aes128gcm\x00"), 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdfExpand(ikm, salt, []byte("Content-Encoding: nonce\x00"), 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	record := make([]byte, 0, len(payload)+1)
	record = append(record, payload...)
	record = append(record, 0x02)
	ciphertext := gcm.Seal(nil, nonce, record, nil)

	header := make([]byte, 0, 16+4+1+len(asBytes))
	header = append(header, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], 4096)
	header = append(header, rs[:]...)
	header = append(header, byte(len(asBytes)))
	header = append(header, asBytes...)
	return append(header, ciphertext...), nil
}

// Notifier sends content-free wake-up pushes to registered subscriptions.
type Notifier struct {
	st           *store.Store
	keys         *Keys
	log          *slog.Logger
	client       *http.Client
	relayClient  *http.Client
	relayURL     string
	relaySecret  string
	cooldown     time.Duration
	allowPrivate bool

	mu   sync.Mutex
	last map[string]time.Time
}

func isDisallowedPushIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return true // carrier-grade NAT
	}
	return false
}

func pushHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			if allowPrivate {
				return nil
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || isDisallowedPushIP(ip) {
				return fmt.Errorf("push: destination address %s is not allowed", host)
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 6 * time.Second,
		},
	}
}

func NewNotifier(st *store.Store, keys *Keys, log *slog.Logger) *Notifier {
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{
		st:          st,
		keys:        keys,
		log:         log,
		client:      pushHTTPClient(false),
		relayClient: &http.Client{Timeout: 8 * time.Second},
		cooldown:    3 * time.Second,
		last:        map[string]time.Time{},
	}
}

// SetPushRelay configures the HTTP bridge used to deliver content-free wake
// payloads for apns/fcm subscriptions. The URL is operator-configured; https
// is required except for loopback development endpoints.
func (n *Notifier) SetPushRelay(rawURL, secret string) error {
	if n == nil {
		return errors.New("push: nil notifier")
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		n.relayURL = ""
		n.relaySecret = ""
		return nil
	}
	u, err := validateEndpoint(rawURL, true)
	if err != nil {
		return err
	}
	n.relayURL = u.String()
	n.relaySecret = secret
	return nil
}

// SetAllowPrivateEndpoints permits push endpoints on loopback/private networks.
// It is intended only for local development or explicitly trusted self-hosted
// push distributors.
func (n *Notifier) SetAllowPrivateEndpoints(allow bool) {
	if n == nil {
		return
	}
	n.allowPrivate = allow
	n.client = pushHTTPClient(allow)
}

func (n *Notifier) PublicKey() string {
	if n == nil || n.keys == nil {
		return ""
	}
	return n.keys.PublicKey
}

// WakeUsers sends a generic wake payload to every Web Push subscription of the users.
func (n *Notifier) WakeUsers(ctx context.Context, userIDs []string) {
	if n == nil || len(userIDs) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, userID := range userIDs {
		if userID == "" || seen[userID] {
			continue
		}
		seen[userID] = true
		subs, err := n.st.ListPushSubscriptionsByUser(ctx, userID)
		if err != nil {
			continue
		}
		for _, sub := range subs {
			if !n.supported(sub) {
				continue
			}
			now := time.Now()
			n.mu.Lock()
			if last, ok := n.last[sub.SubscriptionID]; ok && now.Sub(last) < n.cooldown {
				n.mu.Unlock()
				continue
			}
			n.last[sub.SubscriptionID] = now
			n.mu.Unlock()
			if err := n.sendWake(ctx, sub); err != nil {
				n.log.Debug("push wake failed", "subscription_id", sub.SubscriptionID, "provider", sub.Provider, "err", err)
			}
		}
	}
}

func (n *Notifier) supported(sub *store.PushSubscription) bool {
	if sub == nil {
		return false
	}
	switch sub.Provider {
	case "apns", "fcm":
		return sub.Token != "" && n.relayURL != ""
	}
	if sub.Endpoint == "" {
		return false
	}
	switch sub.Provider {
	case "webpush":
		return n.keys != nil && sub.P256dh != "" && sub.Auth != ""
	case "unifiedpush":
		return true
	default:
		return false
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(host)
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "[::1]" {
		return true
	}
	return false
}

func validateEndpoint(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("push: invalid endpoint URL")
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if allowLoopbackHTTP && u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return u, nil
	}
	return nil, errors.New("push: endpoint must be an https URL")
}

// ValidateUnifiedPushEndpoint reports whether raw is an acceptable UnifiedPush
// endpoint URL. Plain HTTP is only accepted for loopback development servers.
func ValidateUnifiedPushEndpoint(raw string) error {
	_, err := validateEndpoint(raw, true)
	return err
}

func (n *Notifier) sendWake(ctx context.Context, sub *store.PushSubscription) error {
	if sub.Provider == "unifiedpush" {
		return n.sendUnifiedPush(ctx, sub)
	}
	if sub.Provider == "apns" || sub.Provider == "fcm" {
		return n.sendRelayWake(ctx, sub)
	}
	u, err := validateEndpoint(sub.Endpoint, false)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"push_id": ulid.New("psh"), "type": "wake"})
	if err != nil {
		return err
	}
	body, err := encryptPayload(payload, sub.P256dh, sub.Auth)
	if err != nil {
		return err
	}
	jwt, err := n.keys.vapidJWT(u.Scheme + "://" + u.Host)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", jwt, n.keys.PublicKey))
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "60")
	req.Header.Set("Urgency", "normal")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		_ = n.st.DeletePushSubscription(ctx, sub.UserID, sub.SubscriptionID)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webpush: endpoint returned %d", resp.StatusCode)
	}
	return nil
}

// sendUnifiedPush delivers a content-free wake notification to a UnifiedPush
// distributor endpoint. Distributor apps (ntfy, NextPush, etc.) forward the
// message to the user's push-capable app.
func (n *Notifier) sendUnifiedPush(ctx context.Context, sub *store.PushSubscription) error {
	u, err := validateEndpoint(sub.Endpoint, true)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"push_id": ulid.New("psh"), "type": "wake"})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("TTL", "60")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		_ = n.st.DeletePushSubscription(ctx, sub.UserID, sub.SubscriptionID)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unifiedpush: endpoint returned %d", resp.StatusCode)
	}
	return nil
}

// sendRelayWake sends a content-free wake payload to the operator-configured
// mobile push relay, which forwards it through APNs or FCM to the device token.
func (n *Notifier) sendRelayWake(ctx context.Context, sub *store.PushSubscription) error {
	if n.relayURL == "" {
		return errors.New("push: relay not configured")
	}
	payload, err := json.Marshal(map[string]any{
		"provider": sub.Provider,
		"token":    sub.Token,
		"push_id":  ulid.New("psh"),
		"type":     "wake",
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.relayURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Linoa-Provider", sub.Provider)
	if n.relaySecret != "" {
		mac := hmac.New(sha256.New, []byte(n.relaySecret))
		_, _ = mac.Write(payload)
		req.Header.Set("X-Linoa-Relay-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := n.relayClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		_ = n.st.DeletePushSubscription(ctx, sub.UserID, sub.SubscriptionID)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("push relay: endpoint returned %d", resp.StatusCode)
	}
	return nil
}
