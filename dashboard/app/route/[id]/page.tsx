import type { Metadata } from "next";
import { notFound } from "next/navigation";
import RouteView from "@/components/RouteView";
import { routeName } from "@/lib/routes";

type Props = { params: Promise<{ id: string }> };

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { id } = await params;
  const name = routeName(id);
  return {
    title: `Route ${id}${name ? ` ${name}` : ""} alerts`,
    description: `Detours, delays and stop closures on Calgary Transit route ${id}, with its recent history.`,
  };
}

export default async function RoutePage({ params }: Props) {
  const { id } = await params;
  if (!/^[0-9A-Za-z-]{1,10}$/.test(id)) notFound();
  return <RouteView route={id} />;
}
