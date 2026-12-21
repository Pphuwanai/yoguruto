import type { Metadata, Viewport } from "next";

export const metadata: Metadata = {
  title: "Yoguruto หลังร้าน",
  manifest: "/admin.webmanifest",
  icons: { icon: "/icons/admin-192.png", apple: "/icons/admin-apple-touch-icon.png" },
  appleWebApp: { capable: true, title: "หลังร้าน", statusBarStyle: "default" },
};

export const viewport: Viewport = { themeColor: "#1e2347" };

export default function AdminLayout({ children }: { children: React.ReactNode }) {
  return children;
}
