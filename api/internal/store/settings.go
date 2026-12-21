package store

import (
	"context"
	"encoding/json"
	"time"
)

// Settings is the single settings row (id = 1).
type Settings struct {
	ShopName             string
	GraceMinutes         int
	NotifyBeforeMinutes  int
	StandardMinutes      int
	OTMultiplier         float64
	FTDaysPerMonth       float64
	FTHoursPerDay        float64
	BreakMinutes         int
	BreakMinShiftMinutes int
}

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var v Settings
	err := s.q.QueryRowContext(ctx, `select shop_name, grace_minutes, notify_before_minutes, standard_minutes,
		ot_multiplier, ft_days_per_month, ft_hours_per_day, break_minutes, break_min_shift_minutes
		from settings where id = 1`).Scan(&v.ShopName, &v.GraceMinutes, &v.NotifyBeforeMinutes, &v.StandardMinutes,
		&v.OTMultiplier, &v.FTDaysPerMonth, &v.FTHoursPerDay, &v.BreakMinutes, &v.BreakMinShiftMinutes)
	return v, mapErr(err)
}

// SaveSettings replaces all settings (callers merge a partial update into GetSettings first).
func (s *Store) SaveSettings(ctx context.Context, v Settings) error {
	_, err := s.q.ExecContext(ctx, `update settings set shop_name = $1, grace_minutes = $2, notify_before_minutes = $3,
		standard_minutes = $4, ot_multiplier = $5, ft_days_per_month = $6, ft_hours_per_day = $7,
		break_minutes = $8, break_min_shift_minutes = $9, updated_at = now() where id = 1`,
		v.ShopName, v.GraceMinutes, v.NotifyBeforeMinutes, v.StandardMinutes, v.OTMultiplier,
		v.FTDaysPerMonth, v.FTHoursPerDay, v.BreakMinutes, v.BreakMinShiftMinutes)
	return mapErr(err)
}

// AppState is the single app_state row: runtime state and secrets.
type AppState struct {
	APIURL          *string
	VAPIDPublic     *string
	VAPIDPrivateJWK json.RawMessage // nil when not generated
	CronSecret      string
	LastTickAt      *time.Time
	LastPushAt      *time.Time
	LastPushResult  *string
}

func (s *Store) GetAppState(ctx context.Context) (AppState, error) {
	var a AppState
	var jwk *string
	err := s.q.QueryRowContext(ctx, `select api_url, vapid_public, vapid_private_jwk::text, cron_secret,
		last_tick_at, last_push_at, last_push_result from app_state where id = 1`).
		Scan(&a.APIURL, &a.VAPIDPublic, &jwk, &a.CronSecret, &a.LastTickAt, &a.LastPushAt, &a.LastPushResult)
	if jwk != nil {
		a.VAPIDPrivateJWK = json.RawMessage(*jwk)
	}
	return a, mapErr(err)
}

// SetAPIURL stores the public API URL used by the pg_cron job.
func (s *Store) SetAPIURL(ctx context.Context, url string) error {
	_, err := s.q.ExecContext(ctx, `update app_state set api_url = $1 where id = 1 and api_url is distinct from $1`, url)
	return mapErr(err)
}

// SetVAPIDIfAbsent stores the keys only when none exist yet (safe with several instances). Reports whether it stored them.
func (s *Store) SetVAPIDIfAbsent(ctx context.Context, public string, privateJWK []byte) (bool, error) {
	n, err := rowsAffected(s.q.ExecContext(ctx,
		`update app_state set vapid_public = $1, vapid_private_jwk = $2::jsonb where id = 1 and vapid_public is null`,
		public, string(privateJWK)))
	return n > 0, err
}

func (s *Store) RecordTick(ctx context.Context, at time.Time) error {
	_, err := s.q.ExecContext(ctx, `update app_state set last_tick_at = $1 where id = 1`, at)
	return mapErr(err)
}

func (s *Store) RecordPush(ctx context.Context, at time.Time, summary string) error {
	_, err := s.q.ExecContext(ctx, `update app_state set last_push_at = $1, last_push_result = left($2, 300) where id = 1`, at, summary)
	return mapErr(err)
}
