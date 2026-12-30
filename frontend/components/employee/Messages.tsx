"use client";
import { useCallback, useEffect, useState } from "react";
import { DeviceRevokedError, emp, errText } from "@/lib/api";
import { dmTime } from "@/lib/fmt";
import type { EmpMessage } from "@/lib/types";
import { toast } from "@/lib/ui";

const MAX = 2000;

/** Messages to the owner: "มีอะไรอยากเล่าไหม". Optional anonymous send; owner replies show below. */
export function Messages({ onSeen }: { onSeen: () => void }) {
  const [list, setList] = useState<EmpMessage[] | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [body, setBody] = useState("");
  const [anon, setAnon] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const load = useCallback(async () => {
    try {
      const r = await emp<{ messages: EmpMessage[] }>("/messages");
      setList(r.messages); setLoadErr("");
      onSeen();
    } catch (e) {
      if (!(e instanceof DeviceRevokedError)) setLoadErr(errText(e));
    }
  }, [onSeen]);

  // eslint-disable-next-line react-hooks/set-state-in-effect
  useEffect(() => { void load(); }, [load]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy || !body.trim()) return;
    setBusy(true); setErr("");
    try {
      await emp("/messages", { method: "POST", body: { body, anonymous: anon } });
      setBody("");
      toast(anon ? "ส่งแบบไม่ระบุชื่อแล้ว เจ้าของร้านจะไม่รู้ว่าใครส่ง" : "ส่งถึงเจ้าของร้านแล้ว");
      setAnon(false);
      if (!anon) await load();
    } catch (e2) {
      if (!(e2 instanceof DeviceRevokedError)) setErr(errText(e2));
    }
    setBusy(false);
  };

  return (
    <>
      <h2 className="section-title">มีอะไรอยากเล่าไหม</h2>
      <p className="muted" style={{ marginBottom: 14 }}>
        เจออะไรมา ไม่สบายใจเรื่องไหน หรือมีคนในร้านทำไม่ดีกับเรา เล่าให้เจ้าของร้านฟังได้ ข้อความนี้เห็นแค่เจ้าของร้านคนเดียว
      </p>
      <form className="stack" onSubmit={submit}>
        <label className="field">ข้อความ
          <textarea id="msgBody" maxLength={MAX} rows={5} placeholder="พิมพ์เล่าได้เลย" value={body} onChange={(e) => setBody(e.target.value)} />
        </label>
        <label className="check-row">
          <input type="checkbox" id="msgAnon" checked={anon} onChange={(e) => setAnon(e.target.checked)} />
          <span>ไม่ระบุชื่อ</span>
        </label>
        {anon && (
          <div className="notice" style={{ fontSize: 14 }}>
            ระบบจะไม่เก็บว่าใครส่ง (เก็บแค่วันที่ ไม่เก็บเวลา) เจ้าของร้านจึง<b>ตอบกลับไม่ได้</b> และข้อความนี้จะไม่แสดงในรายการด้านล่าง
            ถ้าในข้อความเล่ารายละเอียดที่มีแค่เรารู้ เจ้าของร้านอาจเดาได้
          </div>
        )}
        <button className="btn btn-block" type="submit" id="msgBtn" disabled={busy || !body.trim()}>
          {busy ? "กำลังส่ง…" : anon ? "ส่งแบบไม่ระบุชื่อ" : "ส่งถึงเจ้าของร้าน"}
        </button>
        {err && <div className="notice bad" role="alert">{err}</div>}
      </form>

      <h3 style={{ margin: "28px 0 10px", fontSize: 17 }}>ข้อความของฉัน</h3>
      {loadErr && <div className="notice bad" role="alert">{loadErr}</div>}
      {list === null ? (!loadErr && <p className="muted">กำลังโหลด…</p>) : list.length ? (
        <ul className="msg-list">
          {list.map((m) => (
            <li key={m.id} className="msg-card">
              <div className="msg-meta">{dmTime(m.created_at)}</div>
              <p className="msg-body">{m.body}</p>
              {m.reply ? (
                <div className={`msg-reply${m.new_reply ? " is-new" : ""}`}>
                  <div className="msg-meta">เจ้าของร้านตอบ {m.replied_at && dmTime(m.replied_at)}{m.new_reply && <span className="chip warn" style={{ marginLeft: 6 }}>ใหม่</span>}</div>
                  <p className="msg-body">{m.reply}</p>
                </div>
              ) : <div className="msg-meta">ยังไม่มีคำตอบ</div>}
            </li>
          ))}
        </ul>
      ) : <p className="empty">ยังไม่มีข้อความ</p>}
    </>
  );
}
