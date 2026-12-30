/**
 * Yoguruto -> Google Sheet
 * วางโค้ดนี้ใน Extensions > Apps Script ของชีทที่ต้องการ แล้ว Deploy เป็น Web app (ดู docs/sheets/README.md)
 *
 * API ส่ง POST {secret, row} มาทุกครั้งที่ เช็คอิน / อนุมัติเวลาทำงาน / อนุมัติคำขอลืมเช็คอิน
 * สคริปต์ต่อ 1 แถวท้ายแท็บ SHEET_NAME โดยจับคู่ "ชื่อหัวตาราง" ในแถวที่ 1 กับข้อมูล
 * - แท็บยังว่าง: เขียนหัวตารางตาม COLUMNS ให้เอง
 * - มีหัวตารางอยู่แล้ว: เติมเฉพาะคอลัมน์ที่ชื่อตรงกับ COLUMNS (สลับลำดับ/ลบคอลัมน์ที่ไม่ใช้ได้ คอลัมน์อื่นปล่อยว่าง)
 */

const SECRET = 'เปลี่ยนเป็นรหัสลับเดียวกับ SHEETS_WEBHOOK_SECRET';
const SHEET_NAME = 'บันทึกเวลา';

// ชื่อหัวตาราง -> ช่องข้อมูลที่ API ส่งมา (แก้ชื่อทางซ้ายให้ตรงกับหัวตารางในชีทของคุณได้)
const COLUMNS = [
  ['เวลาบันทึก', 'at'],
  ['เหตุการณ์', 'event_label'],
  ['วันที่ทำงาน', 'work_date'],
  ['รหัสพนักงาน', 'employee_id'],
  ['ชื่อ', 'name'],
  ['ชื่อเล่น', 'nickname'],
  ['สาขา', 'branch'],
  ['เวลาเข้า', 'check_in'],
  ['กะเริ่ม', 'shift_start'],
  ['กะเลิก', 'shift_end'],
  ['สถานะ', 'status'],
  ['ระยะจากร้าน (ม.)', 'distance_m'],
  ['ที่มา', 'source'],
  ['หมายเหตุ', 'note'],
];

function doPost(e) {
  try {
    const body = JSON.parse(e.postData.contents);
    if (body.secret !== SECRET) return reply({ ok: false, error: 'bad secret' });
    const row = body.row || {};

    const lock = LockService.getScriptLock();
    lock.waitLock(20000);
    try {
      const ss = SpreadsheetApp.getActiveSpreadsheet();
      const sh = ss.getSheetByName(SHEET_NAME) || ss.insertSheet(SHEET_NAME);
      if (sh.getLastRow() === 0) {
        sh.appendRow(COLUMNS.map((c) => c[0]));
        sh.setFrozenRows(1);
      }
      const headers = sh.getRange(1, 1, 1, sh.getLastColumn()).getValues()[0];
      const byHeader = Object.fromEntries(COLUMNS);
      // ใส่ ' นำหน้าวันที่/เวลา กันชีทแปลงรูปแบบเอง
      const asText = { at: 1, work_date: 1, check_in: 1, shift_start: 1, shift_end: 1 };
      const values = headers.map((h) => {
        const key = byHeader[String(h).trim()];
        if (!key || row[key] === undefined || row[key] === null || row[key] === '') return '';
        return asText[key] ? "'" + row[key] : row[key];
      });
      sh.appendRow(values);
    } finally {
      lock.releaseLock();
    }
    return reply({ ok: true });
  } catch (err) {
    return reply({ ok: false, error: String(err) });
  }
}

// เปิด URL ของ Web app ในเบราว์เซอร์ ต้องเห็น {"ok":true,"hello":"yoguruto"}
function doGet() {
  return reply({ ok: true, hello: 'yoguruto' });
}

function reply(obj) {
  return ContentService.createTextOutput(JSON.stringify(obj)).setMimeType(ContentService.MimeType.JSON);
}
