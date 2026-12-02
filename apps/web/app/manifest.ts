import type { MetadataRoute } from "next";

export default function manifest(): MetadataRoute.Manifest {
  return {
    id: "/",
    name: "FISCA — Keuangan pribadi yang lebih jernih",
    short_name: "FISCA",
    description:
      "Catat transaksi, pahami arus kas, dan kelola anggaran dalam satu tempat.",
    start_url: "/",
    scope: "/",
    display: "standalone",
    background_color: "#0a0e16",
    theme_color: "#0a0e16",
    icons: [
      {
        src: "/icons/fisca-192.png",
        sizes: "192x192",
        type: "image/png",
        purpose: "any",
      },
      {
        src: "/icons/fisca-512.png",
        sizes: "512x512",
        type: "image/png",
        purpose: "any",
      },
      {
        src: "/icons/fisca-maskable-512.png",
        sizes: "512x512",
        type: "image/png",
        purpose: "maskable",
      },
    ],
  };
}
