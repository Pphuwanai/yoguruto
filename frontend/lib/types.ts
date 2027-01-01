/* Shapes returned by the Go API (produced by Postgres json functions). Only fields the UI uses are typed. */
export type EmpType = "part_time" | "full_time";

export interface Settings {
  shop_name: string; grace_minutes: number; notify_before_minutes: number; standard_minutes: number;
  ot_multiplier: number; ft_days_per_month: number; ft_hours_per_day: number; break_minutes: number; break_min_shift_minutes: number;
}
export interface MeShiftToday { work_date: string; start_time: string; end_time: string; branch_name: string | null }
export interface MeAttendance {
  id: number; check_in_at: string; status: "approved" | "pending" | "rejected"; source: "gps" | "request" | "admin";
  branch_name: string | null; late_min: number; expected_end: string; has_shift: boolean;
}
export interface MeRequest { id: number; work_date: string; requested_time: string; reason: string | null; status: "pending" | "approved" | "rejected"; created_at: string }
export interface Me {
  now: string; today: string;
  employee: { id: number; name: string; nickname: string | null; emp_type: EmpType };
  settings: Pick<Settings, "grace_minutes" | "notify_before_minutes" | "standard_minutes" | "shop_name">;
  branches: { id: number; name: string; lat: number; lng: number; radius_m: number }[];
  shift_today: MeShiftToday | null;
  attendance_today: MeAttendance | null;
  upcoming: { work_date: string; start_time: string; end_time: string; branch_name: string | null }[];
  requests: MeRequest[];
  push_enabled: boolean;
  unseen_replies: number;
  /** today and the next 2 days. team is null unless the caller works that day; leave is null unless they are off */
  days: MeDay[];
}
export interface MyLeave { kind: LeaveKind; note: string | null }
export interface MeDay { date: string; team: TeamShift[] | null; leave: MyLeave | null }
/** a coworker's shift as staff see it (the caller's own row has me: true) */
export interface TeamShift { name: string; start_time: string; end_time: string; branch_name: string | null; me: boolean }
export interface EmpMonth {
  month: string;
  summary: { days_worked: number; days_absent: number; days_pending: number; worked_min: number; reg_min: number; ot_min: number; late_days: number; late_min: number };
  days: { work_date: string; start_time: string | null; end_time: string | null; check_in_at: string | null; status: string; state: string;
          branch_name: string | null; break_min: number; late_min: number; worked_min: number; ot_min: number }[];
}
export interface OutOfRange { error: string; branch_name: string; distance_m: number; radius_m: number; shift_branch?: boolean }

export interface EmpMessage { id: number; body: string; created_at: string; reply: string | null; replied_at: string | null; new_reply: boolean }

/* ---- owner ---- */
export interface AdminStatus {
  api_url: string | null; last_cron_at: string | null; last_push_at: string | null; last_push_result: string | null;
  has_vapid: boolean; now: string; today: string; pending_attendance: number; pending_requests: number; unread_messages: number;
}
export interface Branch { id: number | null; name: string; lat: number | string | null; lng: number | string | null; radius_m: number; active: boolean }
export interface Employee {
  id: number; name: string; nickname: string | null; emp_type: EmpType; hourly_rate: number; monthly_salary: number;
  late_rate_per_min: number; home_branch_id: number | null; active: boolean; pin_pending: boolean; pin_issued_at: string | null;
  device: { created_at: string; last_seen_at: string | null; user_agent: string | null } | null; push: boolean;
}
export interface DayRow {
  employee_id: number; name: string; nickname: string | null; emp_type: EmpType; shift_id: number | null; start_time: string | null; end_time: string | null;
  shift_branch: string | null; attendance_id: number | null; check_in_at: string | null; status: string | null; source: string | null;
  checkin_branch: string | null; late_min: number | null; expected_end: string | null; distance_m: number | null; accuracy_m: number | null; state: string;
}
export interface ShiftRow { id: number; employee_id: number; work_date: string; start_time: string; end_time: string; branch_id: number | null; note: string | null; attendance: string | null; check_in_at: string | null; holiday: boolean }
export interface PendingAtt { id: number; employee_id: number; name: string; nickname: string | null; work_date: string; check_in_at: string; branch_id: number | null; branch_name: string | null; distance_m: number | null; shift_start: string | null; shift_end: string | null }
export interface PendingReq { id: number; employee_id: number; name: string; nickname: string | null; work_date: string; requested_time: string; reason: string | null; created_at: string; shift_start: string | null; shift_end: string | null; branch_id: number | null }
export interface Pending { attendance: PendingAtt[]; requests: PendingReq[] }
export interface SummaryRow {
  employee_id: number; name: string; nickname: string | null; emp_type: EmpType; hourly_rate: number; monthly_salary: number; late_rate_per_min: number;
  days_worked: number; days_absent: number; days_pending: number; worked_min: number; reg_min: number; ot_min: number; late_days: number; late_min: number;
  pay_regular: number; pay_ot: number; late_deduct: number; pay_holiday: number; holiday_days: number; net_pay: number; leave_days: number;
}
export interface DetailRow {
  employee_id: number; name: string; emp_type: EmpType; work_date: string; branch_name: string | null; start_time: string | null; end_time: string | null;
  check_in_at: string | null; state: string; source: string | null; late_min: number; break_min: number; worked_min: number; ot_min: number;
  pay_regular: number; pay_ot: number; late_deduct: number; pay_holiday: number; holiday: boolean;
}
export interface OwnerMessage {
  id: number; employee_id: number | null; name: string | null; nickname: string | null; anonymous: boolean; body: string;
  created_at: string; date_only: boolean; read_at: string | null; reply: string | null; replied_at: string | null; can_reply: boolean;
}

/** a day off / leave the owner recorded (counted only) */
export type LeaveKind = "weekly" | "sick" | "vacation" | "other";
export interface Leave { employee_id: number; work_date: string; kind: LeaveKind; note: string | null }
