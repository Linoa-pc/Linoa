package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/core"
)

const maxE2EEBackupBody = 5 << 20 // 5 MiB

func (s *Server) handleGetE2EEBackupInfo(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	meta, err := s.svc.GetE2EEBackupMeta(r.Context(), ai.user)
	if err != nil {
		if errors.Is(err, core.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"exists": false})
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":         true,
		"size_bytes":     meta.SizeBytes,
		"sha256":         meta.SHA256,
		"kdf":            meta.KDF,
		"iterations":     meta.Iterations,
		"format_version": meta.FormatVersion,
		"updated_at":     meta.UpdatedAt,
	})
}

func (s *Server) handlePutE2EEBackup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if r.ContentLength > maxE2EEBackupBody {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "backup exceeds maximum size")
		return
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, maxE2EEBackupBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "failed to read backup body")
		return
	}
	if len(payload) > maxE2EEBackupBody {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "backup exceeds maximum size")
		return
	}
	version := 1
	if raw := strings.TrimSpace(r.Header.Get("X-Linoa-Backup-Version")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			version = n
		}
	}
	iterations := 600000
	if raw := strings.TrimSpace(r.Header.Get("X-Linoa-Backup-Iterations")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			iterations = n
		}
	}
	kdf := strings.TrimSpace(r.Header.Get("X-Linoa-Backup-Kdf"))
	if kdf == "" {
		kdf = "pbkdf2-sha256"
	}
	sha := strings.TrimSpace(r.Header.Get("X-Linoa-Backup-Sha256"))
	b, err := s.svc.PutE2EEBackup(r.Context(), ai.user, payload, sha, kdf, iterations, version)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"size_bytes":     b.SizeBytes,
		"sha256":         b.SHA256,
		"kdf":            b.KDF,
		"iterations":     b.Iterations,
		"format_version": b.FormatVersion,
		"updated_at":     b.UpdatedAt,
	})
}

func (s *Server) handleGetE2EEBackup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	b, err := s.svc.GetE2EEBackup(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(b.Payload)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Linoa-Backup-Sha256", b.SHA256)
	w.Header().Set("X-Linoa-Backup-Kdf", b.KDF)
	w.Header().Set("X-Linoa-Backup-Iterations", strconv.Itoa(b.Iterations))
	w.Header().Set("X-Linoa-Backup-Version", strconv.Itoa(b.FormatVersion))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b.Payload)
}

func (s *Server) handleDeleteE2EEBackup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.DeleteE2EEBackup(r.Context(), ai.user); err != nil {
		if errors.Is(err, core.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "backup not found")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
