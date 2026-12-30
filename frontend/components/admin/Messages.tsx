"use client";
import { useEffect, useRef, useState } from "react";
import { admGet, admPost } from "@/lib/api";
import { dayLong, dmTime, ymd } from "@/lib/fmt";
import type { OwnerMessage } from "@/lib/types";
import { ErrorBox, toast, useLoad } from "@/lib/ui";
import { empName, useAction, useAdmin } from "./ctx";

export function ViewMessages() {
  const ctx = useAdmin();
  const q = useLoad("messages", () => admGet<OwnerMessage[]>("/messages"));
  const list = q.data;
  return (
    <>
      <div className="page-head"><h1>ข้อความจากพนักงาน</h1></div>
      <p className="muted" style={{ marginTop: -8, marginBottom: 16, fontSize: 14 }}>
        เห็นเฉพาะเจ้าของร้าน ข้อความ &quot;ไม่ระบุชื่อ&quot; ระบบไม่ได้เก็บว่าใครส่งและเก็บแค่วันที่ จึงตอบกลับไม่ได้
      </p>
      {q.error && <ErrorBox message={q.error} onRetry={q.reload} />}
      {list ? (list.length ? (
        <div className="list-card">{list.map((m) => <MsgItem key={m.id} m={m} done={() => { q.reload(); void ctx.refreshStatus(); }} />)}</div>
      ) : <p className="muted">ยังไม่มีข้อความ</p>) : !q.error && <p className="muted">กำลังโหลด…</p>}
    </>
  );
}

function MsgItem({ m, done }: { m: OwnerMessage; done: () => void }) {
  const ctx = useAdmin();
  const [open, setOpen] = useState(false);
  const [reply, setReply] = useState(m.reply || "");
  const { busy, run } = useAction();
  const marked = useRef(false);

  // opening the list marks unread messages as read (once per item)
  useEffect(() => {
    if (m.read_at || marked.current) return;
    marked.current = true;
    void admPost(`/messages/${m.id}/read`).then(() => ctx.refreshStatus()).catch(() => { /* retried on next visit */ });
  }, [m.id, m.read_at, ctx]);

  const who = m.anonymous ? "ไม่ระบุชื่อ" : m.name ? empName({ name: m.name, nickname: m.nickname }) : "พนักงานที่ถูกลบแล้ว";
  const when = m.date_only ? dayLong(ymd(new Date(m.created_at))) : dmTime(m.created_at);
  return (
    <div className="item" data-msg={m.id}>
      <div className="item-head">
        <b>{who}{!m.read_at && <span className="chip warn" style={{ marginLeft: 8 }}>ใหม่</span>}</b>
        <span className="muted">{when}</span>
      </div>
      <p className="msg-text">{m.body}</p>
      {m.reply && !open && (
        <div className="msg-reply"><div className="muted" style={{ fontSize: 13 }}>คุณตอบ {m.replied_at && dmTime(m.replied_at)}</div><p className="msg-text">{m.reply}</p></div>
      )}
      {m.can_reply && (open ? (
        <form className="msg-form" onSubmit={async (e) => {
          e.preventDefault();
          if (!reply.trim()) return;
          if ((await run(() => admPost(`/messages/${m.id}/reply`, { reply }))) !== undefined) {
            toast("ส่งคำตอบแล้ว พนักงานจะได้รับแจ้งเตือน (ถ้าเปิดแจ้งเตือนไว้)"); setOpen(false); done();
          }
        }}>
          <label className="field">คำตอบ<textarea maxLength={2000} rows={3} value={reply} onChange={(e) => setReply(e.target.value)} autoFocus /></label>
          <div style={{ display: "flex", gap: 10 }}>
            <button className="btn" type="submit" disabled={busy || !reply.trim()}>{busy ? "กำลังส่ง…" : "ส่งคำตอบ"}</button>
            <button className="btn btn-ghost" type="button" onClick={() => { setOpen(false); setReply(m.reply || ""); }}>ยกเลิก</button>
          </div>
        </form>
      ) : (
        <div><button className="btn btn-sm" onClick={() => setOpen(true)}>{m.reply ? "แก้คำตอบ" : "ตอบกลับ"}</button></div>
      ))}
    </div>
  );
}
