// Command server is the Yoguruto check-in API.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"yoguruto/api/internal/db"
	"yoguruto/api/internal/httpapi"
	"yoguruto/api/internal/webpush"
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

	srv, err := httpapi.New(httpapi.Config{
		DB:               pool,
		Log:              log,
		AllowedOrigins:   splitList(os.Getenv("ALLOWED_ORIGINS")),
		PublicURL:        publicURL,
		AllowPrivatePush: os.Getenv("ALLOW_PRIVATE_PUSH") == "1", // tests only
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

// startup prepares the database: owner bootstrap, VAPID keys, public URL for pg_cron.
func startup(ctx context.Context, log *slog.Logger, pool *sql.DB, publicURL string) error {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var one int
	if err := pool.QueryRowContext(c, `select 1 from owners limit 1`).Scan(&one); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("database schema is missing or outdated: run supabase/setup.sql first (" + err.Error() + ")")
	}

	if email, pw := os.Getenv("OWNER_EMAIL"), os.Getenv("OWNER_PASSWORD"); email != "" && pw != "" {
		var created bool
		if err := pool.QueryRowContext(c, `select owner_bootstrap($1, $2)`, email, pw).Scan(&created); err != nil {
			return err
		}
		if created {
			log.Info("owner account created from OWNER_EMAIL / OWNER_PASSWORD")
		}
	}

	if err := ensureVAPID(c, log, pool); err != nil {
		return err
	}

	if publicURL != "" {
		if _, err := pool.ExecContext(c, `update settings set api_url = $1 where id = 1 and api_url is distinct from $1`, publicURL); err != nil {
			return err
		}
	} else {
		log.Warn("PUBLIC_URL / RENDER_EXTERNAL_URL not set: settings.api_url unchanged, pg_cron will not ping this server")
	}
	return nil
}

// ensureVAPID generates the Web Push VAPID key pair on first start.
func ensureVAPID(ctx context.Context, log *slog.Logger, pool *sql.DB) error {
	var pub sql.NullString
	if err := pool.QueryRowContext(ctx, `select vapid_public from app_secrets where id = 1`).Scan(&pub); err != nil {
		return err
	}
	if pub.Valid && pub.String != "" {
		return nil
	}
	public, jwk, err := webpush.GenerateVAPID()
	if err != nil {
		return err
	}
	jwkJSON, _ := json.Marshal(jwk)
	// "and vapid_public is null" makes this safe if two instances start at once.
	if _, err := pool.ExecContext(ctx,
		`update app_secrets set vapid_public = $1, vapid_private_jwk = $2::jsonb where id = 1 and vapid_public is null`,
		public, string(jwkJSON)); err != nil {
		return err
	}
	log.Info("generated VAPID keys")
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
