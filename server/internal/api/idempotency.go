package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

type captureWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *captureWriter) Header() http.Header {
	if c.header == nil {
		c.header = make(http.Header)
	}
	return c.header
}

func (c *captureWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}

func (c *captureWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(p)
}

// idempotent wraps an authenticated event-producing handler with
// Linoa-Idempotency-Key deduplication per actor.
func (s *Server) idempotent(next authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, ai *authInfo) {
		key := strings.TrimSpace(r.Header.Get("Linoa-Idempotency-Key"))
		if key == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Linoa-Idempotency-Key header is required")
			return
		}
		if !idempotencyKeyRe.MatchString(key) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Linoa-Idempotency-Key must be 16-64 characters of [A-Za-z0-9_-]")
			return
		}
		var body []byte
		if r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
				return
			}
			if len(b) > maxJSONBody {
				writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body too large")
				return
			}
			body = b
		}
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		h := sha256.New()
		h.Write([]byte(r.Method + "\n" + path + "\n"))
		h.Write(body)
		requestHash := hex.EncodeToString(h.Sum(nil))
		actor := ai.user.Localpart + "@" + s.cfg.ServerName

		rec, created, err := s.store.TryBeginIdempotency(r.Context(), actor, key, r.Method, path, requestHash, formatTime(time.Now()))
		if err != nil {
			s.writeCoreError(w, err)
			return
		}
		if !created {
			if rec.Method != r.Method || rec.Path != path || rec.RequestHash != requestHash {
				writeError(w, http.StatusConflict, "conflict", "idempotency key was reused with a different request")
				return
			}
			if rec.Status == 0 {
				writeError(w, http.StatusConflict, "conflict", "a request with this idempotency key is already in progress; retry")
				return
			}
			if rec.ResponseJSON != "" {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
			}
			w.WriteHeader(rec.Status)
			if rec.ResponseJSON != "" {
				_, _ = io.WriteString(w, rec.ResponseJSON)
			}
			return
		}

		r.Body = io.NopCloser(bytes.NewReader(body))
		cw := &captureWriter{}
		next(cw, r, ai)
		status := cw.status
		if status == 0 {
			status = http.StatusOK
		}
		for k, vals := range cw.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(status)
		if cw.body.Len() > 0 {
			_, _ = w.Write(cw.body.Bytes())
		}
		if status >= 500 {
			// Do not remember server errors so clients can retry.
			_ = s.store.DeleteIdempotency(r.Context(), actor, key)
			return
		}
		_ = s.store.CompleteIdempotency(r.Context(), actor, key, status, cw.body.String())
	}
}
