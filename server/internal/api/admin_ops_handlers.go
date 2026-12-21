package api

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
)

func (s *Server) requireServerAdmin(w http.ResponseWriter, ai *authInfo) bool {
	if ai == nil || ai.user == nil || !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator required")
		return false
	}
	return true
}

func (s *Server) audit(ctx context.Context, ai *authInfo, action, target, detail string) {
	if s.store == nil || ai == nil || ai.user == nil {
		return
	}
	_ = s.store.AddAuditLog(ctx, &store.AuditLog{
		ActorUserID: ai.user.UserID,
		ActorHandle: s.fullHandle(ai.user.Localpart),
		Action:      action,
		Target:      target,
		Detail:      detail,
		CreatedAt:   formatTime(time.Now()),
	})
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !s.requireServerAdmin(w, ai) {
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	logs, err := s.store.ListAuditLogs(r.Context(), limit, r.URL.Query().Get("action"), r.URL.Query().Get("actor"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleGetServerMetrics(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !s.requireServerAdmin(w, ai) {
		return
	}
	m, err := s.store.GetServerMetrics(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_name":    s.cfg.ServerName,
		"uptime_seconds": int64(time.Since(s.startedAt).Seconds()),
		"metrics":        m,
	})
}

func (s *Server) handleGetServerBackup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !s.requireServerAdmin(w, ai) {
		return
	}
	tmpDir, err := os.MkdirTemp("", "linoa-backup-*")
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)
	dbSnap := filepath.Join(tmpDir, "linoa.db")
	if err := s.store.BackupDatabase(r.Context(), dbSnap); err != nil {
		s.log.Error("backup snapshot failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to snapshot database")
		return
	}
	filename := "linoa-backup-" + time.Now().UTC().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	defer zw.Close()

	manifest := map[string]any{
		"format":     "linoa-server-backup/1",
		"server":     s.cfg.ServerName,
		"created_at": formatTime(time.Now()),
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")
	if err := addBytesToZip(zw, "manifest.json", manifestBytes); err != nil {
		return
	}
	if err := addFileToZip(zw, dbSnap, "linoa.db"); err != nil {
		return
	}
	if s.cfg.DataDir != "" {
		for _, name := range []string{"server-identity.json", "server-keys.json", "vapid.json"} {
			p := filepath.Join(s.cfg.DataDir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				if err := addFileToZip(zw, p, name); err != nil {
					return
				}
			}
		}
	}
	mediaDir := s.svc.MediaDir()
	if mediaDir != "" {
		_ = filepath.WalkDir(mediaDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(d.Name(), ".tmp") {
				return nil
			}
			_ = addFileToZip(zw, path, "media/"+d.Name())
			return nil
		})
	}
	s.audit(r.Context(), ai, "server.backup.downloaded", filename, "")
}

func addBytesToZip(zw *zip.Writer, name string, data []byte) error {
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

func addFileToZip(zw *zip.Writer, path, name string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	return err
}
