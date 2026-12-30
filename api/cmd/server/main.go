// Command server is the Yoguruto check-in API.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/db"
	"yoguruto/api/internal/httpapi"
	"yoguruto/api/internal/migrate"
	"yoguruto/api/internal/sheets"
	"yoguruto/api/internal/store"
	"yoguruto/api/internal/webpush"
	"yoguruto/api/migrations"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("fatal", "err", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	port := getenv("PORT", "8080")
	publicURL := strings.TrimRight(firstNonEmpty(os.Getenv("PUBLIC_URL"), os.Getenv("RENDER_EXTERNAL_URL")), "/")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	pool, err := db.Open(ctx, dsn, 30*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := startup(ctx, log, pool, publicURL); err != nil {
		return err
	}

	sheetsClient := sheets.New(os.Getenv("SHEETS_WEBHOOK_URL"), os.Getenv("SHEETS_WEBHOOK_SECRET"), log)
	if sheetsClient.Enabled() {
		log.Info("google sheet export on")
	}
	defer sheetsClient.Wait() // let queued rows finish on shutdown

	srv, err := httpapi.New(httpapi.Config{
		DB:               pool,
		Log:              log,
		AllowedOrigins:   splitList(os.Getenv("ALLOWED_ORIGINS")),
		PublicURL:        publicURL,
		AllowPrivatePush: os.Getenv("ALLOW_PRIVATE_PUSH") == "1", // tests only
		Sheets:           sheetsClient,
	})
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      70 * time.Second, // /internal/tick may wait on push services
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", httpSrv.Addr, "public_url", publicURL)
		errc <- httpSrv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return httpSrv.Shutdown(sctx)
	}
}

// startup migrates the schema, then prepares runtime state: owner account, VAPID keys, public URL for pg_cron.
func startup(ctx context.Context, log *slog.Logger, pool *sql.DB, publicURL string) error {
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	if _, err := migrate.Run(c, pool, migrations.FS, log); err != nil {
		return fmt.Errorf("database migration failed: %w", err)
	}
	st := store.New(pool)

	if err := ensureOwner(c, log, st); err != nil {
		return err
	}
	if err := ensureVAPID(c, log, st); err != nil {
		return err
	}
	if publicURL != "" {
		if err := st.SetAPIURL(c, publicURL); err != nil {
			return err
		}
	} else {
		log.Warn("PUBLIC_URL / RENDER_EXTERNAL_URL not set: app_state.api_url unchanged, pg_cron will not ping this server")
	}
	return nil
}

// ensureOwner creates the first owner from OWNER_EMAIL / OWNER_PASSWORD. It also re-hashes the password of an
// owner whose stored hash is a legacy bcrypt hash, and, when OWNER_RESET_PASSWORD=1, resets the password of
// the owner with OWNER_EMAIL (all their sessions are signed out). Remove OWNER_RESET_PASSWORD afterwards.
func ensureOwner(ctx context.Context, log *slog.Logger, st *store.Store) error {
	email, pw := auth.NormalizeEmail(os.Getenv("OWNER_EMAIL")), os.Getenv("OWNER_PASSWORD")
	if email == "" || pw == "" {
		return nil
	}
	if err := auth.ValidateBootstrap(email, pw); err != nil {
		log.Warn("OWNER_EMAIL / OWNER_PASSWORD ignored: " + err.Error() + " (password needs 8+ characters)")
		return nil
	}
	n, err := st.CountOwners(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		hash, err := auth.HashPassword(pw)
		if err != nil {
			return err
		}
		created, err := st.CreateOwnerIfNone(ctx, email, hash)
		if err != nil {
			return err
		}
		if created {
			log.Info("owner account created from OWNER_EMAIL / OWNER_PASSWORD")
		}
		return nil
	}
	o, err := st.FindOwnerByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		if os.Getenv("OWNER_RESET_PASSWORD") == "1" {
			log.Warn("OWNER_RESET_PASSWORD=1 but no owner has OWNER_EMAIL: nothing reset")
		}
		return nil
	}
	if err != nil {
		return err
	}
	reset := os.Getenv("OWNER_RESET_PASSWORD") == "1"
	if !reset && !auth.IsLegacyHash(o.PasswordHash) {
		return nil
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	signOutAll := ""
	if err := st.SetOwnerPasswordHash(ctx, o.ID, hash, &signOutAll); err != nil {
		return err
	}
	if reset {
		log.Warn("owner password reset from OWNER_PASSWORD (OWNER_RESET_PASSWORD=1): remove that variable now")
	} else {
		log.Info("owner password re-hashed from OWNER_PASSWORD (legacy hash upgrade)")
	}
	return nil
}

// ensureVAPID generates the Web Push VAPID key pair on first start.
func ensureVAPID(ctx context.Context, log *slog.Logger, st *store.Store) error {
	as, err := st.GetAppState(ctx)
	if err != nil {
		return err
	}
	if as.VAPIDPublic != nil && *as.VAPIDPublic != "" {
		return nil
	}
	public, jwk, err := webpush.GenerateVAPID()
	if err != nil {
		return err
	}
	jwkJSON, _ := json.Marshal(jwk)
	// SetVAPIDIfAbsent is safe if two instances start at once.
	stored, err := st.SetVAPIDIfAbsent(ctx, public, jwkJSON)
	if err != nil {
		return err
	}
	if stored {
		log.Info("generated VAPID keys")
	}
	return nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
