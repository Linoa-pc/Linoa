package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/studio-nosa/linoa/server/internal/api"
	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/email"
	"github.com/studio-nosa/linoa/server/internal/gateway"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/webpush"
)

type storedIdentity struct {
	Server    string `json:"server"`
	CreatedAt string `json:"created_at"`
}

// loadOrCreateServerIdentity pins the server name on first boot. The server
// name is the server's permanent identity (handles, signatures, descriptors and
// federation peers all depend on it), so a later boot with a different -server
// value is refused.
func loadOrCreateServerIdentity(dir, requested string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create data dir: %w", err)
	}
	path := filepath.Join(dir, "server-identity.json")
	if raw, err := os.ReadFile(path); err == nil {
		var id storedIdentity
		if err := json.Unmarshal(raw, &id); err != nil {
			return "", fmt.Errorf("parse %s: %w", path, err)
		}
		if id.Server == "" {
			return "", fmt.Errorf("%s is missing server name", path)
		}
		saved, err := servername.Normalize(id.Server)
		if err != nil {
			return "", fmt.Errorf("invalid server identity in %s: %w", path, err)
		}
		if strings.TrimSpace(requested) != "" {
			norm, nerr := servername.Normalize(requested)
			if nerr != nil {
				return "", fmt.Errorf("invalid -server value: %w", nerr)
			}
			if norm != saved {
				return "", fmt.Errorf("server identity is permanently pinned to %q (created %s); refusing to start with -server %q. The server name cannot be changed after first boot because handles, signatures, and federation peers depend on it. To run a server under a new name, use a new data directory", saved, id.CreatedAt, norm)
			}
		}
		return saved, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	candidate := strings.TrimSpace(requested)
	if candidate == "" {
		candidate = "localhost:8080"
	}
	norm, err := servername.Normalize(candidate)
	if err != nil {
		return "", fmt.Errorf("invalid -server value: %w", err)
	}
	id := storedIdentity{Server: norm, CreatedAt: time.Now().UTC().Format("2006-01-02T15:04:05.000Z")}
	raw, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return norm, nil
}

// spaHandler serves static files from dir with an index.html fallback for
// client-side routes.
func spaHandler(dir string) http.Handler {
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if clean != "" && clean != "." {
			fpath := filepath.Join(dir, filepath.FromSlash(clean))
			if st, err := os.Stat(fpath); err == nil && !st.IsDir() {
				switch clean {
				case "manifest.webmanifest":
					w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
					w.Header().Set("Cache-Control", "no-cache")
				case "sw.js":
					w.Header().Set("Cache-Control", "no-cache")
					w.Header().Set("Service-Worker-Allowed", "/")
				case "index.html":
					w.Header().Set("Cache-Control", "no-cache")
				}
				http.ServeFile(w, r, fpath)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
	})
}

type config struct {
	listen           string
	server           string
	dataDir          string
	displayName      string
	registrationMode string
	corsOrigin       string
	clientDir        string
	turnURLs         string
	turnSecret       string
	turnTTL          int
}

func main() {
	cfg := &config{}
	flag.StringVar(&cfg.listen, "listen", "127.0.0.1:8080", "HTTP listen address")
	flag.StringVar(&cfg.server, "server", "", "immutable server name / public host[:port] (e.g. linoa-test.studio-nosa.live); pinned on first boot, must match on later boots")
	flag.StringVar(&cfg.dataDir, "data-dir", "./data", "data directory (keys, database)")
	flag.StringVar(&cfg.displayName, "display-name", "Linoa Dev Server", "initial server display name (used only on first boot; changeable from the admin setup screen)")
	flag.StringVar(&cfg.registrationMode, "registration", "open", "initial registration mode (open, invite, closed); used only on first boot, then managed in server settings")
	flag.StringVar(&cfg.corsOrigin, "cors-origin", "*", "comma-separated allowed browser origins for the client API (* for development)")
	flag.StringVar(&cfg.clientDir, "client-dir", "", "optional directory of the built web client (e.g. ../client/dist) to serve on the same origin as the API")
	flag.StringVar(&cfg.turnURLs, "turn-urls", "", "comma-separated STUN/TURN URLs returned to clients (e.g. turn:turn.example.com:3478?transport=udp)")
	flag.StringVar(&cfg.turnSecret, "turn-secret", "", "shared secret for time-limited coturn REST credentials (HMAC-SHA1)")
	flag.IntVar(&cfg.turnTTL, "turn-ttl", 3600, "lifetime in seconds for issued TURN credentials")
	rotateKeyFlag := flag.Bool("rotate-key", false, "rotate the server signing key (retire the active key, add a rotation proof for a new key), then exit")
	revokeKeyFlag := flag.Bool("revoke-key", false, "revoke the active signing key (compromised or lost), generate a new root key without a rotation proof, then exit")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	// Environment fallbacks make container and service deployments easier.
	// Explicit CLI flags always take precedence over environment variables.
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})
	applyEnv := func(flagName, envName string, target *string) {
		if setFlags[flagName] {
			return
		}
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			*target = v
		}
	}
	applyEnv("listen", "LINOA_LISTEN", &cfg.listen)
	applyEnv("data-dir", "LINOA_DATA_DIR", &cfg.dataDir)
	applyEnv("display-name", "LINOA_DISPLAY_NAME", &cfg.displayName)
	applyEnv("registration", "LINOA_REGISTRATION_MODE", &cfg.registrationMode)
	if cfg.registrationMode == "open" && !setFlags["registration"] {
		if v := strings.TrimSpace(os.Getenv("LINOA_REGISTRATION")); v != "" {
			cfg.registrationMode = v
		}
	}
	applyEnv("cors-origin", "LINOA_CORS_ORIGIN", &cfg.corsOrigin)
	applyEnv("client-dir", "LINOA_CLIENT_DIR", &cfg.clientDir)
	applyEnv("turn-urls", "LINOA_TURN_URLS", &cfg.turnURLs)
	applyEnv("turn-secret", "LINOA_TURN_SECRET", &cfg.turnSecret)
	if !setFlags["server"] {
		if v := strings.TrimSpace(os.Getenv("LINOA_SERVER_NAME")); v != "" {
			cfg.server = v
		} else if v := strings.TrimSpace(os.Getenv("LINOA_SERVER")); v != "" {
			cfg.server = v
		}
	}
	if !setFlags["turn-ttl"] {
		if v := strings.TrimSpace(os.Getenv("LINOA_TURN_TTL")); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				cfg.turnTTL = n
			}
		}
	}
	if cfg.turnTTL < 60 || cfg.turnTTL > 86400 {
		logger.Error("invalid -turn-ttl value (must be 60-86400 seconds)", "value", cfg.turnTTL)
		os.Exit(2)
	}
	turnURLs := []string{}
	for _, u := range strings.Split(cfg.turnURLs, ",") {
		if u = strings.TrimSpace(u); u != "" {
			turnURLs = append(turnURLs, u)
		}
	}

	corsOrigins := make([]string, 0, 2)
	for _, o := range strings.Split(cfg.corsOrigin, ",") {
		if o = strings.TrimSpace(o); o != "" {
			corsOrigins = append(corsOrigins, o)
		}
	}
	if len(corsOrigins) == 0 {
		corsOrigins = []string{"*"}
	}

	switch cfg.registrationMode {
	case "open", "invite", "closed":
	default:
		logger.Error("invalid -registration value", "value", cfg.registrationMode)
		os.Exit(2)
	}

	serverName, err := loadOrCreateServerIdentity(cfg.dataDir, cfg.server)
	if err != nil {
		logger.Error("server identity error", "err", err)
		os.Exit(1)
	}

	ring, err := loadOrCreateKeyRing(cfg.dataDir)
	if err != nil {
		logger.Error("failed to load server key history", "err", err)
		os.Exit(1)
	}
	if *rotateKeyFlag && *revokeKeyFlag {
		logger.Error("-rotate-key and -revoke-key cannot be used together")
		os.Exit(2)
	}
	if *rotateKeyFlag {
		newKey, err := ring.rotate(time.Now().UTC())
		if err != nil {
			logger.Error("failed to rotate server key", "err", err)
			os.Exit(1)
		}
		if err := saveKeyRing(cfg.dataDir, ring); err != nil {
			logger.Error("failed to save server key history", "err", err)
			os.Exit(1)
		}
		logger.Info("server key rotated", "new_key_id", newKey.KeyID, "keys", len(ring.Keys))
		fmt.Printf("rotated server signing key to %s; restart the server to use it\n", newKey.KeyID)
		return
	}
	if *revokeKeyFlag {
		newKey, err := ring.revokeActive(time.Now().UTC())
		if err != nil {
			logger.Error("failed to revoke server key", "err", err)
			os.Exit(1)
		}
		if err := saveKeyRing(cfg.dataDir, ring); err != nil {
			logger.Error("failed to save server key history", "err", err)
			os.Exit(1)
		}
		logger.Info("server key revoked; new root key created", "new_key_id", newKey.KeyID, "keys", len(ring.Keys))
		fmt.Printf("revoked active server signing key; new root key is %s (no rotation proof; federation peers must re-trust it manually); restart the server to use it\n", newKey.KeyID)
		return
	}
	key, err := ring.active()
	if err != nil {
		logger.Error("failed to load active server key", "err", err)
		os.Exit(1)
	}
	priv, err := key.privateKey()
	if err != nil {
		logger.Error("failed to load server private key", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(filepath.Join(cfg.dataDir, "linoa.db"))
	if err != nil {
		logger.Error("failed to open database", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.EnsureServerSettings(ctx, cfg.displayName, "", cfg.registrationMode, true); err != nil {
		logger.Error("failed to initialize server settings", "err", err)
		os.Exit(1)
	}
	settings, err := st.GetServerSettings(ctx)
	if err != nil {
		logger.Error("failed to load server settings", "err", err)
		os.Exit(1)
	}

	svc, err := core.New(st, serverName, key.KeyID, priv, key.CreatedAt, filepath.Join(cfg.dataDir, "media"))
	if err != nil {
		logger.Error("failed to create core service", "err", err)
		os.Exit(1)
	}
	svc.SetKeyHistory(ring.records())
	vapidKeys, err := webpush.LoadOrCreateKeys(filepath.Join(cfg.dataDir, "vapid.json"), "mailto:admin@"+serverName)
	if err != nil {
		logger.Error("failed to load VAPID keys", "err", err)
		os.Exit(1)
	}
	var mailer func(to, subject, body string) error
	if emailSender, err := email.NewFromEnv(); err != nil {
		logger.Error("invalid SMTP configuration", "err", err)
	} else if emailSender != nil {
		mailer = emailSender.Send
		logger.Info("email verification sender enabled", "addr", emailSender.Addr, "from", emailSender.From)
	}
	apiServer := api.New(api.Config{
		ServerName:     serverName,
		CORSOrigins:    corsOrigins,
		VAPIDPublicKey: vapidKeys.PublicKey,
		TurnURLs:       turnURLs,
		TurnSecret:     cfg.turnSecret,
		TurnTTL:        cfg.turnTTL,
		DataDir:        cfg.dataDir,
		Mailer:         mailer,
	}, svc, logger)
	gw := gateway.New(svc, logger)
	notifier := webpush.NewNotifier(st, vapidKeys, logger)
	if v := strings.TrimSpace(os.Getenv("LINOA_PUSH_ALLOW_PRIVATE")); v == "1" || strings.EqualFold(v, "true") {
		notifier.SetAllowPrivateEndpoints(true)
	}
	if relayURL := strings.TrimSpace(os.Getenv("LINOA_PUSH_RELAY_URL")); relayURL != "" {
		if err := notifier.SetPushRelay(relayURL, os.Getenv("LINOA_PUSH_RELAY_SECRET")); err != nil {
			logger.Error("invalid LINOA_PUSH_RELAY_URL", "err", err)
		} else {
			logger.Info("mobile push relay enabled", "url", relayURL)
		}
	}
	gw.SetPushNotifier(notifier)
	svc.SetPushWake(notifier.WakeUsers)
	svc.SetPublisher(gw)
	root := http.NewServeMux()
	root.Handle("GET /gateway/v1", gw)
	if cfg.clientDir != "" {
		if st, err := os.Stat(filepath.Join(cfg.clientDir, "index.html")); err != nil || st.IsDir() {
			logger.Error("-client-dir does not contain index.html", "dir", cfg.clientDir, "err", err)
			os.Exit(1)
		}
		apiHandler := apiServer.Handler()
		spa := spaHandler(cfg.clientDir)
		root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			if p == "/healthz" || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/federation/") || p == "/.well-known/linoa" || p == "/.well-known/webfinger" {
				apiHandler.ServeHTTP(w, r)
				return
			}
			spa.ServeHTTP(w, r)
		})
	} else {
		root.Handle("/", apiServer.Handler())
	}

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           root,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go svc.RunFederationWorker(sigCtx, 500*time.Millisecond)
	go func() {
		<-sigCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	logger.Info("linoa-server starting",
		"listen", cfg.listen,
		"server", serverName,
		"key_id", key.KeyID,
		"registration", settings.RegistrationMode,
		"setup_required", !settings.SetupCompleted,
	)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server error", "err", err)
		os.Exit(1)
	}
	logger.Info("linoa-server stopped")
}
