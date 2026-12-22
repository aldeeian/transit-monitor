import Link from "next/link";

export default function NotFound() {
  return (
    <main>
      <h1>There's no page here</h1>
      <p><Link href="/">See what's disrupted now</Link></p>
    </main>
  );
}
