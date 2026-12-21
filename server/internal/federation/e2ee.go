package federation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// E2EEDevice is a device record returned by E2EE device listing.
type E2EEDevice struct {
	DeviceID            string          `json:"device_id"`
	Name                string          `json:"name"`
	Revoked             bool            `json:"revoked"`
	DeviceKeyID         *string         `json:"device_key_id"`
	IdentityKey         *string         `json:"identity_key"`
	IdentityCert        json.RawMessage `json:"identity_cert"`
	KeyPackageCount     int             `json:"key_package_count"`
	LastResortAvailable bool            `json:"last_resort_available"`
	CreatedAt           string          `json:"created_at,omitempty"`
}

// E2EEUserResponse is the side-effect-free device listing.
type E2EEUserResponse struct {
	User    string       `json:"user"`
	Devices []E2EEDevice `json:"devices"`
}

// ClaimKeyPackagesRequest asks a user's home server for one-time KeyPackages.
type ClaimKeyPackagesRequest struct {
	ClaimID  string `json:"claim_id"`
	DeviceID string `json:"device_id"`
	Count    int    `json:"count"`
}

// ClaimKeyPackagesResponse is the idempotent KeyPackage claim result.
type ClaimKeyPackagesResponse struct {
	ClaimID     string   `json:"claim_id"`
	DeviceID    string   `json:"device_id"`
	KeyPackages []string `json:"key_packages"`
	LastResort  bool     `json:"last_resort"`
}

// SubmitEnvelopeRequest is an encrypted envelope sent to its sequencer or
// delivered by the sequencer to a recipient home server.
type SubmitEnvelopeRequest struct {
	EnvelopeID     string   `json:"envelope_id"`
	ConversationID string   `json:"conversation_id"`
	Sequencer      string   `json:"sequencer"`
	EnvelopeSeq    int64    `json:"envelope_seq,omitempty"`
	Sender         string   `json:"sender"`
	SenderDeviceID string   `json:"sender_device_id"`
	Recipients     []string `json:"recipients"`
	Epoch          int64    `json:"epoch"`
	ContentType    string   `json:"content_type"`
	Ciphertext     string   `json:"ciphertext"`
	CreatedAt      string   `json:"created_at"`
}

// SubmitEnvelopeResponse is returned by the sequencer submission endpoint.
type SubmitEnvelopeResponse struct {
	EnvelopeSeq int64 `json:"envelope_seq"`
}

// GetE2EEUser fetches a remote user's E2EE device listing (no side effects).
func (c *Client) GetE2EEUser(ctx context.Context, server, localpart string) (*E2EEUserResponse, error) {
	var out E2EEUserResponse
	_, err := c.doJSON(ctx, server, http.MethodGet, "/users/"+url.PathEscape(localpart)+"/e2ee", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ClaimKeyPackages claims KeyPackages from a remote user's home server.
func (c *Client) ClaimKeyPackages(ctx context.Context, server, localpart string, req ClaimKeyPackagesRequest) (*ClaimKeyPackagesResponse, error) {
	var out ClaimKeyPackagesResponse
	_, err := c.doJSON(ctx, server, http.MethodPost, "/users/"+url.PathEscape(localpart)+"/e2ee/key-packages/claim", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SubmitEnvelope submits an encrypted envelope to its sequencer.
func (c *Client) SubmitEnvelope(ctx context.Context, sequencer string, req SubmitEnvelopeRequest) (*SubmitEnvelopeResponse, error) {
	var out SubmitEnvelopeResponse
	_, err := c.doJSON(ctx, sequencer, http.MethodPost, "/e2ee/envelopes", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeliverEnvelope delivers a sequenced envelope to a recipient home server.
func (c *Client) DeliverEnvelope(ctx context.Context, destination string, req SubmitEnvelopeRequest) error {
	_, err := c.doJSON(ctx, destination, http.MethodPost, "/e2ee/deliver", req, nil)
	return err
}
