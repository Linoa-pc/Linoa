package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/store"
)

const maxE2EEBackupBytes = 5 << 20 // 5 MiB ciphertext

// PutE2EEBackup validates and stores an opaque client-encrypted E2EE backup.
func (s *Service) PutE2EEBackup(ctx context.Context, user *store.User, payload []byte, sha256Hex, kdf string, iterations, formatVersion int) (*store.E2EEBackup, error) {
	if user == nil {
		return nil, ErrForbidden
	}
	if len(payload) == 0 || len(payload) > maxE2EEBackupBytes {
		return nil, fmt.Errorf("%w: backup size out of range", ErrInvalid)
	}
	if !sha256HexRe.MatchString(strings.ToLower(sha256Hex)) {
		return nil, fmt.Errorf("%w: sha256 must be 64 lowercase hex characters", ErrInvalid)
	}
	got := sha256HexBytes(payload)
	if got != strings.ToLower(sha256Hex) {
		return nil, fmt.Errorf("%w: backup content does not match sha256", ErrInvalid)
	}
	kdf = strings.TrimSpace(kdf)
	if kdf == "" || len(kdf) > 64 {
		return nil, fmt.Errorf("%w: invalid kdf", ErrInvalid)
	}
	if iterations < 10000 || iterations > 10000000 {
		return nil, fmt.Errorf("%w: invalid kdf iterations", ErrInvalid)
	}
	if formatVersion < 1 || formatVersion > 100 {
		return nil, fmt.Errorf("%w: unsupported backup format_version", ErrInvalid)
	}
	b := &store.E2EEBackup{
		UserID: user.UserID, Payload: payload, SizeBytes: int64(len(payload)),
		SHA256: got, KDF: kdf, Iterations: iterations, FormatVersion: formatVersion,
		UpdatedAt: nowStamp(),
	}
	if err := s.st.UpsertE2EEBackup(ctx, b); err != nil {
		return nil, mapStoreErr(err)
	}
	return b, nil
}

func (s *Service) GetE2EEBackupMeta(ctx context.Context, user *store.User) (*store.E2EEBackup, error) {
	if user == nil {
		return nil, ErrForbidden
	}
	m, err := s.st.GetE2EEBackupMeta(ctx, user.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return m, nil
}

func (s *Service) GetE2EEBackup(ctx context.Context, user *store.User) (*store.E2EEBackup, error) {
	if user == nil {
		return nil, ErrForbidden
	}
	b, err := s.st.GetE2EEBackup(ctx, user.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return b, nil
}

func (s *Service) DeleteE2EEBackup(ctx context.Context, user *store.User) error {
	if user == nil {
		return ErrForbidden
	}
	if err := s.st.DeleteE2EEBackup(ctx, user.UserID); err != nil {
		return mapStoreErr(err)
	}
	return nil
}
