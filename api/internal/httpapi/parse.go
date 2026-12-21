package httpapi

import (
	"net/http"
	"strconv"
	"time"
)

var bangkok = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Bangkok"); err == nil {
		return l
	}
	return time.FixedZone("ICT", 7*3600)
}()

// parseDate validates YYYY-MM-DD and returns it unchanged.
func parseDate(s string) (string, error) {
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return "", errBadBody
	}
	return s, nil
}

// parseTime accepts HH:MM or HH:MM:SS.
func parseTime(s string) (string, error) {
	if _, err := time.Parse("15:04", s); err == nil {
		return s, nil
	}
	if _, err := time.Parse("15:04:05", s); err == nil {
		return s, nil
	}
	return "", errBadBody
}

// optTime is parseTime for optional values (empty = SQL NULL).
func optTime(s string) (any, error) {
	if s == "" {
		return nil, nil
	}
	return parseTime(s)
}

// parseMonth accepts YYYY-MM-DD or YYYY-MM and returns the first day of that month.
func parseMonth(s string) (string, error) {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Format("2006-01") + "-01", nil
	}
	if t, err := time.Parse("2006-01", s); err == nil {
		return t.Format("2006-01") + "-01", nil
	}
	return "", errBadBody
}

func today() string { return time.Now().In(bangkok).Format("2006-01-02") }

// queryDate reads a required (def == "") or defaulted date query parameter.
func queryDate(r *http.Request, name, def string) (string, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		if def == "" {
			return "", errBadBody
		}
		return def, nil
	}
	return parseDate(v)
}

func queryInt(r *http.Request, name string) (int, error) {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return 0, errBadBody
	}
	return n, nil
}

func pathInt(r *http.Request, name string) (int, error) {
	n, err := strconv.Atoi(r.PathValue(name))
	if err != nil {
		return 0, errBadBody
	}
	return n, nil
}
