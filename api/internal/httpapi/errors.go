package httpapi

import (
	"context"
	"errors"

	"github.com/lib/pq"

	"yoguruto/api/internal/store"
)

const (
	msgInvalid  = "ข้อมูลไม่ถูกต้อง"
	msgInternal = "เกิดข้อผิดพลาดในระบบ ลองใหม่อีกครั้ง"
)

// apiError is an error that maps directly to an HTTP status and a user-facing message.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return e.Msg }

var errBadBody = &apiError{Status: 400, Msg: msgInvalid}

// classify turns any handler error into (status, message, internal). internal
// errors must be logged by the caller; the message is always safe to show.
func classify(err error) (status int, msg string, internal bool) {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status, ae.Msg, false
	}
	switch {
	case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrConflict):
		return 400, msgInvalid, false
	}
	var pe *pq.Error
	if errors.As(err, &pe) {
		switch {
		case pe.Code == "P0001": // RAISE EXCEPTION in our SQL: business rule, message is Thai text
			return 400, pe.Message, false
		case pe.Code.Class() == "23", pe.Code.Class() == "22": // constraint / data exception
			return 400, msgInvalid, false
		}
	}
	if errors.Is(err, context.Canceled) {
		return 499, msgInternal, false
	}
	return 500, msgInternal, true
}
