/* Yoguruto Check-in : service worker (push notifications only). Scope "/". */
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

self.addEventListener("push", (event) => {
  let d = {};
  try { d = event.data ? event.data.json() : {}; } catch { d = { body: event.data ? event.data.text() : "" }; }
  event.waitUntil(self.registration.showNotification(d.title || "Yoguruto", {
    body: d.body || "",
    tag: d.tag || "yoguruto",
    renotify: true,
    icon: "/icons/icon-192.png",
    badge: "/icons/badge-96.png",
    data: { url: d.url || "./" },
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const target = new URL((event.notification.data && event.notification.data.url) || "./", self.registration.scope).href;
  event.waitUntil((async () => {
    const all = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    for (const c of all) {
      const path = new URL(c.url).pathname;
      // never focus the owner back-office window
      if (c.url.startsWith(self.registration.scope) && !path.startsWith("/admin") && "focus" in c) return c.focus();
    }
    return self.clients.openWindow(target);
  })());
});
