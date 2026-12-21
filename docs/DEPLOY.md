# คู่มือติดตั้ง Yoguruto เช็คอิน

ใช้บริการฟรีทั้งหมด 3 ตัว ทำตามลำดับนี้ (ประมาณ 30–40 นาที)

| ส่วน | ใช้อะไร | ทำหน้าที่ |
|---|---|---|
| ฐานข้อมูล | Supabase (ฟรี, สิงคโปร์) | เก็บข้อมูล คำนวณเวลา/เงิน ตั้งเวลาแจ้งเตือนทุก 1 นาที |
| หลังบ้าน | Render (ฟรี, สิงคโปร์) | Go API + ส่งแจ้งเตือน |
| หน้าบ้าน | Cloudflare Pages (ฟรี) | แอปพนักงาน `/` และหลังร้าน `/admin/` |

ก่อนเริ่ม: โค้ดต้องอยู่ใน GitHub ของคุณแล้ว (Render และ Cloudflare ดึงจาก GitHub)

---

## 1. Supabase (ฐานข้อมูล)

1. สมัคร/เข้า https://supabase.com → **New project**
   - Region: **Southeast Asia (Singapore)**
   - Database password: ตั้งเป็น **ตัวอักษรกับตัวเลขเท่านั้น** (ไม่มีสัญลักษณ์ จะได้ไม่ต้องแปลงตอนใส่ใน URL) และจดเก็บไว้
2. รอโปรเจกต์สร้างเสร็จ → เมนู **Integrations → Cron** กดเปิดใช้งาน (Enable) และเมนู **Database → Extensions** เปิด **pg_net**
3. เมนู **SQL Editor → New query** → เปิดไฟล์ `supabase/setup.sql` คัดลอกทั้งไฟล์มาวาง → **Run**
   - ต้องเห็นผลลัพธ์ `ติดตั้งเสร็จแล้ว ✅`
   - ถ้ามีข้อความ `ยังไม่ได้เปิด pg_cron` ให้กลับไปทำข้อ 2 แล้วกด Run ซ้ำ (รันซ้ำได้ ไม่ลบข้อมูล)
4. กดปุ่ม **Connect** (ด้านบนของหน้าโปรเจกต์) → แท็บ **Connection string** → เลือก **Session pooler** → คัดลอก URI
   หน้าตาประมาณ `postgresql://postgres.abcd1234:[YOUR-PASSWORD]@aws-0-ap-southeast-1.pooler.supabase.com:5432/postgres`
   - แทน `[YOUR-PASSWORD]` ด้วยรหัสผ่านฐานข้อมูล
   - ต่อท้ายด้วย `?sslmode=require`
   - เก็บไว้ใช้ในข้อ 2 (นี่คือ **DATABASE_URL** ห้ามเผยแพร่)

> ใช้ **Session pooler** เท่านั้น (Direct connection ของแพ็กเกจฟรีใช้ IPv6 ซึ่ง Render ต่อไม่ได้)

## 2. Render (Go API)

1. สมัคร/เข้า https://render.com ด้วยบัญชี GitHub
2. **New → Blueprint** → เลือก repo นี้ → Render อ่านไฟล์ `render.yaml` แล้วสร้างบริการ `yoguruto-api` (แพ็กเกจ Free, Singapore)
3. กรอกค่าที่ถาม:
   - `DATABASE_URL` = ค่าจาก Supabase ข้อ 1.4
   - `OWNER_EMAIL` = อีเมลเจ้าของร้าน (ใช้ล็อกอินหลังร้าน)
   - `OWNER_PASSWORD` = รหัสผ่านเริ่มต้น อย่างน้อย 8 ตัว (เปลี่ยนได้ในแอปทีหลัง)
   - `ALLOWED_ORIGINS` = เว้นว่างไว้ก่อน (จะกลับมาใส่ในข้อ 3.4)
4. กด **Apply** แล้วรอ deploy เสร็จ (ครั้งแรก 3–5 นาที)
5. คัดลอก URL ของบริการ เช่น `https://yoguruto-api.onrender.com` แล้วเปิด `https://yoguruto-api.onrender.com/healthz` ต้องเห็น `{"ok":true}`

> แพ็กเกจฟรีของ Render จะหลับถ้าไม่มีคนเรียก 15 นาที ระบบนี้ให้ Supabase เรียกทุก 1 นาทีอยู่แล้ว (เพื่อส่งแจ้งเตือน) เซิร์ฟเวอร์จึงไม่หลับ
> ชั่วโมงฟรี 750 ชม./เดือน พอสำหรับเปิดทั้งเดือน 1 บริการ (อย่าสร้างบริการฟรีอื่นในบัญชีเดียวกัน)

## 3. Cloudflare Pages (หน้าเว็บ)

1. สมัคร/เข้า https://dash.cloudflare.com → **Workers & Pages → Create → Pages → Connect to Git** → เลือก repo นี้
2. ตั้งค่า build:
   - Framework preset: **Next.js (Static HTML Export)**
   - Root directory: `frontend`
   - Build command: `npm run build`
   - Build output directory: `out`
   - Environment variables:
     - `NEXT_PUBLIC_API_URL` = URL ของ Render จากข้อ 2.5 (ไม่มี `/` ท้าย)
     - `NODE_VERSION` = `22`
3. กด **Save and Deploy** → ได้ URL เช่น `https://yoguruto.pages.dev`
4. กลับไป Render → บริการ `yoguruto-api` → **Environment** → ใส่ `ALLOWED_ORIGINS` = `https://yoguruto.pages.dev` → Save (Render deploy ใหม่ให้เอง)

## 4. ตั้งค่าร้านครั้งแรก (เจ้าของ)

1. เปิด `https://yoguruto.pages.dev/admin/` → ล็อกอินด้วย OWNER_EMAIL / OWNER_PASSWORD
2. **ตั้งค่า**
   - เปลี่ยนรหัสผ่าน
   - **สาขา**: แก้ชื่อ "สาขา 1" ให้ถูก ตรวจพิกัดด้วยปุ่ม "ดูบนแผนที่" ถ้าไปยืนที่ร้านได้ กด "ใช้ตำแหน่งที่ฉันยืนอยู่" แล้ว "บันทึกสาขา" จะแม่นที่สุด
   - **กติกา**: ผ่อนผันมาสาย (นาที) และค่าอื่นตามต้องการ
   - **สถานะระบบ**: รอ 1–2 นาที ต้องขึ้น "ตัวตั้งเวลา: ทำงานปกติ"
3. **พนักงาน** → เพิ่มทีละคน (ประเภท, ค่าแรง/เงินเดือน, หักสายบาทต่อนาที) → ระบบออก PIN ให้ → กด "คัดลอกข้อความ" ส่งให้พนักงาน
4. **ตารางกะ** → กดช่องเพื่อลงกะล่วงหน้า สัปดาห์ถัดไปใช้ "คัดลอกกะจากสัปดาห์ก่อน"

## 5. พนักงานติดตั้งแอป

1. เปิดลิงก์ `https://yoguruto.pages.dev` ในมือถือ
2. **iPhone**: Safari → ปุ่มแชร์ → "เพิ่มไปยังหน้าจอโฮม" → เปิดแอปจากไอคอน (ต้องทำก่อนใส่ PIN, iOS 16.4 ขึ้นไป)
   **Android**: Chrome → เมนู ⋮ → "ติดตั้งแอป" หรือ "เพิ่มลงในหน้าจอหลัก"
3. ใส่ PIN 6 หลัก (ใช้ได้ครั้งเดียว)
4. อนุญาตตำแหน่ง → กด "เปิดแจ้งเตือน" → กด "ทดสอบ" แจ้งเตือนต้องเด้งภายใน 1–2 นาที

## แก้ปัญหา

| อาการ | วิธีแก้ |
|---|---|
| หน้าเว็บขึ้น "กำลังเชื่อมต่อเซิร์ฟเวอร์" นาน | เซิร์ฟเวอร์ Render กำลังตื่น (มักเกิดหลัง deploy ใหม่) รอได้ถึง 1 นาที |
| หลังร้านขึ้น "ระบบแจ้งเตือนอัตโนมัติยังไม่ทำงาน" | ตรวจว่าเปิด Cron และ pg_net ใน Supabase แล้วรัน `setup.sql` ซ้ำ และ Render ทำงานอยู่ (`/healthz`) |
| พนักงานเช็คอินไม่ได้ "อยู่นอกพื้นที่ร้าน" ทั้งที่อยู่ร้าน | ไปที่ร้านแล้วกด "ใช้ตำแหน่งที่ฉันยืนอยู่" ในหน้าสาขา หรือเพิ่มรัศมี (เช่น 200 ม.) ระหว่างนั้นให้พนักงานส่งคำขอ "ลืมเช็คอิน" |
| iPhone ไม่มีปุ่มเปิดแจ้งเตือน | ต้องเปิดจากไอคอนบนหน้าจอโฮม ไม่ใช่จาก Safari และ iOS ต้อง 16.4 ขึ้นไป |
| พนักงานเปลี่ยนมือถือ/ลืม PIN | หลังร้าน → พนักงาน → "ออก PIN ใหม่" (เครื่องเก่าใช้ไม่ได้ทันที) |
| ลืมรหัสผ่านเจ้าของ | Supabase → SQL Editor รัน `update public.owners set password_hash = extensions.crypt('รหัสใหม่', extensions.gen_salt('bf', 10)) where email = lower('อีเมล');` |
| Supabase ส่งอีเมลเตือนว่าจะพักโปรเจกต์ | เกิดเมื่อไม่มีการใช้งาน 7 วัน (เช่นร้านปิดยาว) เข้า Dashboard กด Restore ได้ |

## สำหรับนักพัฒนา

- สัญญา API: `docs/API.md` · กติกาคำนวณ: `docs/RULES.md`
- รัน API ในเครื่อง: `api/README.md` · ทดสอบ: `python3 test/test_db.py`, `python3 test/test_api.py`, `cd api && go test -mod=vendor ./...`
- แก้สูตรเวลา/เงิน: ที่ view `v_day_calc` ใน `supabase/setup.sql` แล้วรันไฟล์ซ้ำใน Supabase
