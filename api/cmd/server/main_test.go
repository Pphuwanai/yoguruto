package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/db/dbtest"
	"yoguruto/api/internal/migrate"
	"yoguruto/api/internal/store"
	"yoguruto/api/migrations"
)

func TestEnsureOwner(t *testing.T) {
	ctx := context.Background()
	db := dbtest.New(t, true)
	if _, err := migrate.Run(ctx, db, migrations.FS, nil); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	log := slog.Default()
	t.Setenv("OWNER_EMAIL", "Boss@Example.com")
	t.Setenv("OWNER_PASSWORD", "first-password")

	if err := ensureOwner(ctx, log, st); err != nil {
		t.Fatal(err)
	}
	o, err := st.FindOwnerByEmail(ctx, "boss@example.com")
	if err != nil || !auth.VerifyPassword("first-password", o.PasswordHash) {
		t.Fatalf("bootstrap: %v", err)
	}
	// a changed env password does nothing without the reset flag
	t.Setenv("OWNER_PASSWORD", "second-password")
	_ = ensureOwner(ctx, log, st)
	o, _ = st.FindOwnerByEmail(ctx, "boss@example.com")
	if auth.VerifyPassword("second-password", o.PasswordHash) {
		t.Fatal("password changed without OWNER_RESET_PASSWORD")
	}
	// reset flag overwrites and signs out sessions
	_ = st.CreateSession(ctx, "sess", o.ID, auth.NewSessionExpiry(time.Now()))
	t.Setenv("OWNER_RESET_PASSWORD", "1")
	if err := ensureOwner(ctx, log, st); err != nil {
		t.Fatal(err)
	}
	o, _ = st.FindOwnerByEmail(ctx, "boss@example.com")
	if !auth.VerifyPassword("second-password", o.PasswordHash) {
		t.Fatal("reset did not apply")
	}
	if _, err := st.TouchSession(ctx, "sess", time.Now(), auth.NewSessionExpiry(time.Now())); err == nil {
		t.Fatal("session survived reset")
	}
	// legacy bcrypt hash is converted without the flag
	t.Setenv("OWNER_RESET_PASSWORD", "")
	_ = st.SetOwnerPasswordHash(ctx, o.ID, "$2a$10$legacyhashlegacyhashlegacyhashlegacyhashlegacyhash", nil)
	t.Setenv("OWNER_PASSWORD", "third-password")
	if err := ensureOwner(ctx, log, st); err != nil {
		t.Fatal(err)
	}
	o, _ = st.FindOwnerByEmail(ctx, "boss@example.com")
	if !auth.VerifyPassword("third-password", o.PasswordHash) {
		t.Fatal("legacy hash not converted")
	}
}
