package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
)

const checkpointKind = "linoa.community_checkpoint.v1"

type checkpointBody struct {
	Kind        string `json:"kind"`
	CommunityID string `json:"community_id"`
	Signer      string `json:"signer"`
	KeyID       string `json:"key_id"`
	Alg         string `json:"alg"`
	Seq         uint64 `json:"seq"`
	EventID     string `json:"event_id"`
	EventHash   string `json:"event_hash"`
	CreatedAt   string `json:"created_at"`
}

type eventIntegrityBody struct {
	EventID       string `json:"event_id"`
	CommunityID   string `json:"community_id"`
	Seq           uint64 `json:"seq"`
	Type          string `json:"type"`
	Actor         string `json:"actor"`
	OriginServer  string `json:"origin_server"`
	OriginEpoch   string `json:"origin_epoch"`
	OriginSeq     uint64 `json:"origin_seq"`
	CreatedAt     string `json:"created_at"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type EquivocationProofView struct {
	ProofID         string `json:"proof_id"`
	CommunityID     string `json:"community_id"`
	Host            string `json:"host"`
	Seq             uint64 `json:"seq"`
	EventIDA        string `json:"event_id_a"`
	EventHashA      string `json:"event_hash_a"`
	EventIDB        string `json:"event_id_b"`
	EventHashB      string `json:"event_hash_b"`
	CheckpointAJSON string `json:"checkpoint_a_json"`
	CheckpointBJSON string `json:"checkpoint_b_json"`
	DetectedAt      string `json:"detected_at"`
	SourceServer    string `json:"source_server"`
}

func checkpointSigningBytes(cp *federation.CommunityCheckpoint) ([]byte, error) {
	return jcs.Canonicalize(checkpointBody{
		Kind:        cp.Kind,
		CommunityID: cp.CommunityID,
		Signer:      cp.Signer,
		KeyID:       cp.KeyID,
		Alg:         cp.Alg,
		Seq:         cp.Seq,
		EventID:     cp.EventID,
		EventHash:   cp.EventHash,
		CreatedAt:   cp.CreatedAt,
	})
}

func eventIntegrityHash(ev *event.Event) (string, error) {
	canon, err := jcs.Canonicalize(eventIntegrityBody{
		EventID:       ev.EventID,
		CommunityID:   ev.CommunityID,
		Seq:           ev.Seq,
		Type:          ev.Type,
		Actor:         ev.Actor,
		OriginServer:  ev.OriginServer,
		OriginEpoch:   ev.OriginEpoch,
		OriginSeq:     ev.OriginSeq,
		CreatedAt:     ev.CreatedAt,
		PayloadSHA256: ev.PayloadSHA256,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

func emptyLogHash(communityID string) string {
	sum := sha256.Sum256([]byte("linoa-empty-log:" + communityID))
	return hex.EncodeToString(sum[:])
}

func (s *Service) checkpointRecord(cp *federation.CommunityCheckpoint, sourceServer, observedAt string) (*store.CommunityCheckpointRecord, error) {
	canon, err := jcs.Canonicalize(cp)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canon)
	return &store.CommunityCheckpointRecord{
		Hash:           hex.EncodeToString(sum[:]),
		CommunityID:    cp.CommunityID,
		Signer:         cp.Signer,
		KeyID:          cp.KeyID,
		Seq:            cp.Seq,
		EventID:        cp.EventID,
		EventHash:      cp.EventHash,
		CreatedAt:      cp.CreatedAt,
		CheckpointJSON: string(canon),
		SourceServer:   sourceServer,
		ObservedAt:     observedAt,
	}, nil
}

func proofView(p *store.EquivocationProofRecord) EquivocationProofView {
	return EquivocationProofView{
		ProofID:         p.ProofID,
		CommunityID:     p.CommunityID,
		Host:            p.Host,
		Seq:             p.Seq,
		EventIDA:        p.EventIDA,
		EventHashA:      p.EventHashA,
		EventIDB:        p.EventIDB,
		EventHashB:      p.EventHashB,
		CheckpointAJSON: p.CheckpointAJSON,
		CheckpointBJSON: p.CheckpointBJSON,
		DetectedAt:      p.DetectedAt,
		SourceServer:    p.SourceServer,
	}
}

func proofViews(recs []*store.EquivocationProofRecord) []EquivocationProofView {
	out := make([]EquivocationProofView, 0, len(recs))
	for _, r := range recs {
		out = append(out, proofView(r))
	}
	return out
}

func (s *Service) storeCheckpointProof(ctx context.Context, communityID, host string, seq uint64, eventIDA, hashA, jsonA, eventIDB, hashB, jsonB, source string) (*store.EquivocationProofRecord, error) {
	aID, aHash, aJSON := eventIDA, hashA, jsonA
	bID, bHash, bJSON := eventIDB, hashB, jsonB
	if aID+aHash > bID+bHash {
		aID, bID = bID, aID
		aHash, bHash = bHash, aHash
		aJSON, bJSON = bJSON, aJSON
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s\x00%s\x00%s", communityID, host, seq, aID, aHash, bID, bHash)))
	rec := &store.EquivocationProofRecord{
		ProofID:         "eqv_" + hex.EncodeToString(key[:12]),
		CommunityID:     communityID,
		Host:            host,
		Seq:             seq,
		EventIDA:        aID,
		EventHashA:      aHash,
		EventIDB:        bID,
		EventHashB:      bHash,
		CheckpointAJSON: aJSON,
		CheckpointBJSON: bJSON,
		DetectedAt:      nowStamp(),
		SourceServer:    source,
	}
	if err := s.st.InsertEquivocationProof(ctx, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Service) recordCheckpoint(ctx context.Context, cp *federation.CommunityCheckpoint, sourceServer string) (*store.EquivocationProofRecord, error) {
	rec, err := s.checkpointRecord(cp, sourceServer, nowStamp())
	if err != nil {
		return nil, err
	}
	conflict, cerr := s.st.FindConflictingCheckpoint(ctx, cp.CommunityID, cp.Signer, cp.Seq, cp.EventID, cp.EventHash)
	if cerr != nil && !errors.Is(cerr, store.ErrNotFound) {
		return nil, cerr
	}
	if err := s.st.InsertCommunityCheckpoint(ctx, rec); err != nil {
		return nil, err
	}
	if conflict != nil {
		return s.storeCheckpointProof(ctx, cp.CommunityID, cp.Signer, cp.Seq,
			conflict.EventID, conflict.EventHash, conflict.CheckpointJSON,
			cp.EventID, cp.EventHash, rec.CheckpointJSON, sourceServer)
	}
	if cp.Seq > 0 {
		ev, err := s.st.GetEventBySeq(ctx, cp.CommunityID, cp.Seq)
		if err == nil {
			h, herr := eventIntegrityHash(ev)
			if herr == nil && h != cp.EventHash {
				localJSON := fmt.Sprintf(`{"source":"local_replica","event_id":%q,"event_hash":%q,"seq":%d}`, ev.EventID, h, cp.Seq)
				return s.storeCheckpointProof(ctx, cp.CommunityID, cp.Signer, cp.Seq,
					ev.EventID, h, localJSON,
					cp.EventID, cp.EventHash, rec.CheckpointJSON, sourceServer)
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	return nil, nil
}

// HostCheckpoint signs and records a checkpoint of the host's current log head.
func (s *Service) HostCheckpoint(ctx context.Context, communityID string) (*federation.CommunityCheckpoint, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if c.AuthorityHost != s.serverName {
		return nil, ErrForbidden
	}
	seq := c.LatestSeq
	eventID := ""
	hash := emptyLogHash(communityID)
	if seq > 0 {
		ev, err := s.st.GetEventBySeq(ctx, communityID, seq)
		if err == nil {
			eventID = ev.EventID
			h, herr := eventIntegrityHash(ev)
			if herr != nil {
				return nil, herr
			}
			hash = h
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	cp := &federation.CommunityCheckpoint{
		Kind:        checkpointKind,
		CommunityID: communityID,
		Signer:      s.serverName,
		KeyID:       s.keyID,
		Alg:         signing.AlgEd25519,
		Seq:         seq,
		EventID:     eventID,
		EventHash:   hash,
		CreatedAt:   nowStamp(),
	}
	canon, err := checkpointSigningBytes(cp)
	if err != nil {
		return nil, err
	}
	cp.Signature = signing.SignRaw(s.priv, canon)
	if _, err := s.recordCheckpoint(ctx, cp, s.serverName); err != nil {
		return nil, err
	}
	return cp, nil
}

func validateCheckpointShape(cp *federation.CommunityCheckpoint) error {
	if cp == nil || cp.Kind != checkpointKind || cp.CommunityID == "" || cp.Signer == "" || cp.KeyID == "" || cp.Alg != signing.AlgEd25519 || cp.Signature == "" {
		return fmt.Errorf("%w: malformed checkpoint", ErrInvalid)
	}
	signer, err := servername.Normalize(cp.Signer)
	if err != nil || signer != cp.Signer {
		return fmt.Errorf("%w: invalid checkpoint signer", ErrInvalid)
	}
	if cp.Seq == 0 {
		if cp.EventID != "" || len(cp.EventHash) != 64 {
			return fmt.Errorf("%w: invalid empty-log checkpoint", ErrInvalid)
		}
	} else if cp.EventID == "" || len(cp.EventHash) != 64 {
		return fmt.Errorf("%w: checkpoint event_id and event_hash are required", ErrInvalid)
	}
	return nil
}

// VerifyAndRecordCheckpoint verifies a host-signed checkpoint and records it,
// returning an equivocation proof when it conflicts with another observation or
// with the local replica at the same sequence position.
func (s *Service) VerifyAndRecordCheckpoint(ctx context.Context, sourceServer string, cp *federation.CommunityCheckpoint) (*EquivocationProofView, error) {
	if err := validateCheckpointShape(cp); err != nil {
		return nil, err
	}
	canon, err := checkpointSigningBytes(cp)
	if err != nil {
		return nil, err
	}
	pub, err := s.publicKeyForAcceptance(ctx, cp.Signer, cp.KeyID)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot verify checkpoint signature: %v", ErrForbidden, err)
	}
	if err := signing.VerifyRaw(pub, canon, cp.Signature); err != nil {
		return nil, fmt.Errorf("%w: checkpoint signature verification failed", ErrForbidden)
	}
	c, err := s.st.GetCommunity(ctx, cp.CommunityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if c.AuthorityHost != cp.Signer {
		return nil, fmt.Errorf("%w: checkpoint signer is not the community host", ErrForbidden)
	}
	proof, err := s.recordCheckpoint(ctx, cp, sourceServer)
	if err != nil {
		return nil, err
	}
	if proof == nil {
		return nil, nil
	}
	v := proofView(proof)
	return &v, nil
}

func (s *Service) callerIsCommunityServer(ctx context.Context, caller string, c *store.Community) bool {
	if caller == c.AuthorityHost || caller == s.serverName {
		return true
	}
	members, err := s.st.ListMembers(ctx, c.CommunityID)
	if err != nil {
		return false
	}
	for _, m := range members {
		if serverDomain(m.UserHandle) == caller {
			return true
		}
	}
	return false
}

func parseCheckpointRecord(r *store.CommunityCheckpointRecord) (*federation.CommunityCheckpoint, error) {
	var cp federation.CommunityCheckpoint
	if err := json.Unmarshal([]byte(r.CheckpointJSON), &cp); err != nil {
		return nil, err
	}
	return &cp, nil
}

// FederationCheckpoint returns the host-signed checkpoint for a peer server: a
// fresh checkpoint on the host, or the latest observed host checkpoint elsewhere.
func (s *Service) FederationCheckpoint(ctx context.Context, caller, communityID string) (*federation.CommunityCheckpoint, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !s.callerIsCommunityServer(ctx, caller, c) {
		return nil, ErrForbidden
	}
	if c.AuthorityHost == s.serverName {
		return s.HostCheckpoint(ctx, communityID)
	}
	recs, err := s.st.ListCommunityCheckpoints(ctx, communityID, 200)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if r.Signer != c.AuthorityHost {
			continue
		}
		cp, err := parseCheckpointRecord(r)
		if err == nil {
			return cp, nil
		}
	}
	return nil, ErrNotFound
}

// FederationCheckpoints returns stored checkpoints for a community to peers.
func (s *Service) FederationCheckpoints(ctx context.Context, caller, communityID string) ([]federation.CommunityCheckpoint, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if !s.callerIsCommunityServer(ctx, caller, c) {
		return nil, ErrForbidden
	}
	if c.AuthorityHost == s.serverName {
		if _, err := s.HostCheckpoint(ctx, communityID); err != nil {
			return nil, err
		}
	}
	recs, err := s.st.ListCommunityCheckpoints(ctx, communityID, 200)
	if err != nil {
		return nil, err
	}
	out := make([]federation.CommunityCheckpoint, 0, len(recs))
	for _, r := range recs {
		if cp, err := parseCheckpointRecord(r); err == nil {
			out = append(out, *cp)
		}
	}
	return out, nil
}

// CommunityCheckpointForUser returns the current host checkpoint to a community member.
func (s *Service) CommunityCheckpointForUser(ctx context.Context, actor *store.User, communityID string) (*federation.CommunityCheckpoint, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	if c.AuthorityHost == s.serverName {
		return s.HostCheckpoint(ctx, communityID)
	}
	recs, err := s.st.ListCommunityCheckpoints(ctx, communityID, 200)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if r.Signer != c.AuthorityHost {
			continue
		}
		if cp, err := parseCheckpointRecord(r); err == nil {
			return cp, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) ListAllEquivocationProofs(ctx context.Context) ([]EquivocationProofView, error) {
	recs, err := s.st.ListEquivocationProofs(ctx, "")
	if err != nil {
		return nil, err
	}
	return proofViews(recs), nil
}

func (s *Service) ListCommunityEquivocation(ctx context.Context, actor *store.User, communityID string) ([]EquivocationProofView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor); err != nil {
		return nil, err
	}
	recs, err := s.st.ListEquivocationProofs(ctx, communityID)
	if err != nil {
		return nil, err
	}
	return proofViews(recs), nil
}

// SyncCheckpointsOnce refreshes host checkpoints for all known communities and
// exchanges stored checkpoints with peer participant servers. It returns the
// number of checkpoints successfully verified or signed during the pass.
func (s *Service) SyncCheckpointsOnce(ctx context.Context) (int, error) {
	communities, err := s.st.ListAllCommunities(ctx)
	if err != nil {
		return 0, err
	}
	synced := 0
	for _, c := range communities {
		if ctx.Err() != nil {
			break
		}
		if c.AuthorityHost == s.serverName {
			if _, err := s.HostCheckpoint(ctx, c.CommunityID); err == nil {
				synced++
			}
		} else {
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			cp, err := s.fed.GetCommunityCheckpoint(callCtx, c.AuthorityHost, c.CommunityID)
			cancel()
			if err == nil && cp != nil {
				if _, err := s.VerifyAndRecordCheckpoint(ctx, c.AuthorityHost, cp); err == nil {
					synced++
				}
			}
		}
		members, err := s.st.ListMembers(ctx, c.CommunityID)
		if err != nil {
			continue
		}
		peerSet := map[string]bool{}
		for _, m := range members {
			srv := serverDomain(m.UserHandle)
			if srv != "" && srv != s.serverName && srv != c.AuthorityHost {
				peerSet[srv] = true
			}
		}
		peers := make([]string, 0, len(peerSet))
		for p := range peerSet {
			peers = append(peers, p)
		}
		sort.Strings(peers)
		if len(peers) > 5 {
			peers = peers[:5]
		}
		for _, peer := range peers {
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			cps, err := s.fed.GetCommunityCheckpoints(callCtx, peer, c.CommunityID)
			cancel()
			if err != nil {
				continue
			}
			for i := range cps {
				cp := &cps[i]
				if cp.CommunityID != c.CommunityID || cp.Signer != c.AuthorityHost {
					continue
				}
				if _, err := s.VerifyAndRecordCheckpoint(ctx, peer, cp); err == nil {
					synced++
				}
			}
		}
	}
	return synced, nil
}
