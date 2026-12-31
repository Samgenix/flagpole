import type { ReactNode } from "react";
import "./globals.css";

export const metadata = {
  title: "flagpole portal",
  description: "The pods that sync configs from flagpole, its rollouts, configs and audit log, and the changes an owner can make.",
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en">
      <body>{children}</body>
    </html>
  );
}
