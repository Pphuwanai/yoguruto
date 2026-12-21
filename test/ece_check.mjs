// Independent receiver for the Go webpush tests: decrypts RFC 8291 payloads with the reference
// library http_ece and verifies a VAPID Authorization header with node:crypto.
// Usage: node test/ece_check.mjs <cases.json>   (exit 0 and prints "OK <n>" when all match)
import fs from "node:fs";
import crypto from "node:crypto";
import { createRequire } from "node:module";
const ece = createRequire(import.meta.url)("http_ece");

const cases = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
let n = 0;
for (const c of cases.ece ?? []) {
  const ua = crypto.createECDH("prime256v1");
  ua.setPrivateKey(Buffer.from(c.ua_private, "base64url"));
  const plain = ece.decrypt(Buffer.from(c.body, "base64"), {
    version: "aes128gcm",
    privateKey: ua,
    authSecret: Buffer.from(c.auth, "base64url"),
  });
  if (plain.toString("utf8") !== c.plaintext) {
    console.error("plaintext mismatch", plain.toString("utf8"), "!=", c.plaintext);
    process.exit(1);
  }
  n++;
}
for (const v of cases.vapid ?? []) {
  const m = v.header.match(/^vapid t=([^,]+), k=(.+)$/);
  if (!m || m[2] !== v.public) { console.error("bad vapid header", v.header); process.exit(1); }
  const [h, p, s] = m[1].split(".");
  const claims = JSON.parse(Buffer.from(p, "base64url"));
  if (claims.aud !== v.aud || claims.sub !== v.sub || !(claims.exp > Date.now() / 1000 && claims.exp <= Date.now() / 1000 + 3600 + 5)) {
    console.error("bad claims", claims); process.exit(1);
  }
  const raw = Buffer.from(v.public, "base64url");
  const pub = crypto.createPublicKey({ key: { kty: "EC", crv: "P-256", x: raw.subarray(1, 33).toString("base64url"), y: raw.subarray(33).toString("base64url") }, format: "jwk" });
  if (!crypto.verify("sha256", Buffer.from(`${h}.${p}`), { key: pub, dsaEncoding: "ieee-p1363" }, Buffer.from(s, "base64url"))) {
    console.error("JWT signature invalid"); process.exit(1);
  }
  n++;
}
console.log("OK", n);
