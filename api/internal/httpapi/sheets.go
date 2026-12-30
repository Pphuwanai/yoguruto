package httpapi

import (
	"context"
	"strconv"
	"time"

	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/sheets"
)

// Events written to the Google Sheet (see internal/sheets).
const (
	sheetCheckIn        = "check_in"
	sheetApprove        = "approve"
	sheetApproveRequest = "approve_request"
)

var sheetEventLabel = map[string]string{
	sheetCheckIn:        "เช็คอิน",
	sheetApprove:        "อนุมัติเวลาทำงาน",
	sheetApproveRequest: "อนุมัติคำขอลืมเช็คอิน",
}

var sheetStatusLabel = map[string]string{
	"approved": "ผ่าน",
	"pending":  "รออนุมัติ",
	"rejected": "ไม่อนุมัติ",
}

// sheetAppend records the employee's attendance on date as one sheet row. Call it only after the change is
// committed. It never fails the request: lookup errors are logged and the row is skipped.
func (s *Server) sheetAppend(ctx context.Context, event string, empID int, date string) {
	if !s.sheets.Enabled() {
		return
	}
	row, err := s.sheetRow(ctx, event, empID, date)
	if err != nil {
		s.log.Warn("google sheet row lookup failed", "event", event, "employee_id", empID, "work_date", date, "err", err.Error())
		return
	}
	s.sheets.Send(row)
}

func (s *Server) sheetRow(ctx context.Context, event string, empID int, date string) (sheets.Row, error) {
	row := sheets.Row{Event: event, EventLabel: sheetEventLabel[event], WorkDate: date, EmployeeID: empID,
		At: time.Now().In(schedule.BKK).Format("2006-01-02 15:04:05")}
	emp, err := s.st.GetEmployee(ctx, empID)
	if err != nil {
		return row, err
	}
	row.Name = emp.Name
	if emp.Nickname != nil {
		row.Nickname = *emp.Nickname
	}
	att, err := s.st.FindAttendance(ctx, empID, date)
	if err != nil {
		return row, err
	}
	sh, err := s.st.FindShift(ctx, empID, date)
	if err != nil {
		return row, err
	}
	var branchID *int
	if sh != nil {
		row.ShiftStart, row.ShiftEnd = hhmm(sh.StartTime), hhmm(sh.EndTime)
		branchID = sh.BranchID
		if sh.BranchName != nil {
			row.Branch = *sh.BranchName
		}
	}
	if att != nil {
		row.CheckIn = att.CheckInAt.In(schedule.BKK).Format("15:04")
		row.Status = att.Status
		if l, ok := sheetStatusLabel[att.Status]; ok {
			row.Status = l
		}
		row.Source = att.Source
		if att.DistanceM != nil {
			row.DistanceM = strconv.Itoa(int(*att.DistanceM + 0.5))
		}
		if att.Note != nil {
			row.Note = *att.Note
		}
		if att.BranchID != nil {
			branchID = att.BranchID
			row.Branch = ""
		}
	}
	if row.Branch == "" && branchID != nil {
		bl, err := s.st.ListBranches(ctx, false)
		if err != nil {
			return row, err
		}
		for _, b := range bl {
			if b.ID == *branchID {
				row.Branch = b.Name
			}
		}
	}
	return row, nil
}

// hhmm trims "HH:MM:SS" to "HH:MM".
func hhmm(t string) string {
	if len(t) >= 5 {
		return t[:5]
	}
	return t
}
