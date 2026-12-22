import type { Metadata, Viewport } from "next";
import Link from "next/link";
import "./globals.css";
import Freshness from "@/components/Freshness";

export const metadata: Metadata = {
  metadataBase: new URL("https://transit-monitor.vercel.app"),
  title: { default: "Is my Calgary Transit route okay?", template: "%s | Calgary Transit Monitor" },
  description: "See detours, delays and closures on the Calgary Transit routes you ride, and get an email when something changes.",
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
            Shows alerts Calgary Transit has posted. A bus can still run late without one. All
            times are Calgary time.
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
