package httpapi

import (
	"context"

	"yoguruto/api/internal/notify"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

// queueDecisionPush tells the employee that the owner approved or rejected
// their check-in or forgot-check-in request. The row is picked up by the next
// /internal/tick like every other push. It is best effort: the decision is
// already saved, so a failure is logged and never fails the request.
func (s *Server) queueDecisionPush(ctx context.Context, empID int, title, body string) {
	if _, err := s.st.InsertNotification(ctx, store.Notification{EmployeeID: empID, Kind: notify.KindDecision, Title: title, Body: body}); err != nil {
		s.log.Error("decision push", "employee", empID, "err", err)
	}
}

// pushAttendanceDecision queues the push for a GPS check-in the owner just decided.
func (s *Server) pushAttendanceDecision(ctx context.Context, a store.Attendance, approved bool) {
	var start, end string
	if approved {
		sh, err := s.st.FindShift(ctx, a.EmployeeID, a.WorkDate)
		if err != nil || sh == nil {
			s.log.Error("decision push: shift", "employee", a.EmployeeID, "date", a.WorkDate, "err", err)
			return
		}
		start, end = sh.StartTime, sh.EndTime
	}
	title, body := notify.AttendanceDecision(approved, a.WorkDate, start, end)
	s.queueDecisionPush(ctx, a.EmployeeID, title, body)
}

// pushRequestDecision queues the push for a forgot-check-in request the owner just decided.
func (s *Server) pushRequestDecision(ctx context.Context, r store.CheckinRequest, approved bool) {
	var checkIn string
	if approved {
		a, err := s.st.FindAttendance(ctx, r.EmployeeID, r.WorkDate)
		if err != nil || a == nil {
			s.log.Error("decision push: attendance", "employee", r.EmployeeID, "date", r.WorkDate, "err", err)
			return
		}
		checkIn = a.CheckInAt.In(schedule.BKK).Format("15:04")
	}
	title, body := notify.RequestDecision(approved, r.WorkDate, checkIn)
	s.queueDecisionPush(ctx, r.EmployeeID, title, body)
}

// pushShiftChanged tells the employee their shift moved and their earlier check-in was cancelled.
func (s *Server) pushShiftChanged(ctx context.Context, empID int, date, start, end string) {
	title, body := notify.ShiftChangedRecheck(date, start, end)
	s.queueDecisionPush(ctx, empID, title, body)
}
