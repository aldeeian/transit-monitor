import type { Metadata, Viewport } from "next";
import Link from "next/link";
import "./globals.css";
import Freshness from "@/components/Freshness";

export const metadata: Metadata = {
  metadataBase: new URL("https://transit-monitor.vercel.app"),
  title: { default: "When should I leave? Calgary Transit", template: "%s | Calgary Transit Monitor" },
  description: "Tells you when to leave for your bus or train in Calgary, and gives you a backup plan when your usual route is late, closed or cancelled.",
  openGraph: { type: "website", siteName: "Calgary Transit Monitor" },
};

export const viewport: Viewport = {
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#f4f5f3" },
    { media: "(prefers-color-scheme: dark)", color: "#131516" },
  ],
};

export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="en-CA">
      <body>
        <header>
          <Link href="/">Calgary Transit Monitor</Link>
          <Freshness />
        </header>
        {children}
        <footer>
          <p>
            Times come from Calgary Transit's live tracking when a bus is tracked, and its schedule
            when it isn't. Leave a little earlier in bad weather. All times are Calgary time.
          </p>
          <p>
            Independent project using the City of Calgary's open data, not run by Calgary Transit.{" "}
            <a href="https://github.com/aldeeian/transit-monitor">Source code</a>
          </p>
        </footer>
      </body>
    </html>
  );
}
