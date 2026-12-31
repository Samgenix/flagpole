import type { ReactNode } from "react";
import "./globals.css";

export const metadata = {
  title: "flagpole status",
  description: "Read-only view of the pods that sync configs from flagpole.",
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
