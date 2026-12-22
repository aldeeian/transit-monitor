import type { MetadataRoute } from "next";

export default function manifest(): MetadataRoute.Manifest {
  return {
    name: "Calgary Transit Monitor",
    short_name: "Transit alerts",
    start_url: "/",
    display: "standalone",
    background_color: "#f4f5f3",
    theme_color: "#17191a",
    icons: [{ src: "/icon.svg", sizes: "any", type: "image/svg+xml", purpose: "any" }],
  };
}
