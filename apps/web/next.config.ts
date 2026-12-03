import type { NextConfig } from "next";

// Header keamanan statis. HSTS sudah dipasang Vercel, jadi tidak diulang.
const securityHeaders = [
  { key: "X-Content-Type-Options", value: "nosniff" },
  { key: "X-Frame-Options", value: "DENY" },
  { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
  {
    key: "Permissions-Policy",
    value: "camera=(), geolocation=(), payment=(), microphone=(self)",
  },
];

// CSP hanya di production: dev memakai eval untuk HMR. Script tetap butuh
// 'unsafe-inline' karena halaman statis Next menyisipkan bootstrap inline dan
// nonce menuntut render dinamis; sisanya tetap dikunci ke origin sendiri.
const contentSecurityPolicy = [
  "default-src 'self'",
  "base-uri 'self'",
  "form-action 'self'",
  "frame-ancestors 'none'",
  "object-src 'none'",
  "img-src 'self' data: blob:",
  "font-src 'self' data:",
  "style-src 'self' 'unsafe-inline'",
  "script-src 'self' 'unsafe-inline'",
  "connect-src 'self'",
  "media-src 'self' blob:",
  "worker-src 'self'",
  "manifest-src 'self'",
  "upgrade-insecure-requests",
].join("; ");

const nextConfig: NextConfig = {
  // Standalone hanya untuk image Docker; build lokal tetap memakai output biasa
  // agar tidak bergantung pada symlink di Windows.
  output: process.env.NEXT_STANDALONE === "1" ? "standalone" : undefined,
  cacheComponents: true,
  partialPrefetching: true,
  headers: async () => [
    {
      source: "/:path*",
      headers: [
        ...securityHeaders,
        ...(process.env.NODE_ENV === "production"
          ? [{ key: "Content-Security-Policy", value: contentSecurityPolicy }]
          : []),
      ],
    },
  ],
  // Jalur API same-origin: browser memanggil /api/v1/... di origin yang sama,
  // lalu nginx (atau Next sendiri) meneruskan ke API. Nilai di-bake saat build:
  // Docker memakai API_PROXY_TARGET=http://api:8080 (compose), build lokal/dev
  // memakai default http://localhost:8080.
  rewrites: async () => [
    {
      source: "/api/:path*",
      destination: `${process.env.API_PROXY_TARGET ?? "http://localhost:8080"}/api/:path*`,
    },
  ],
  turbopack: {
    // Repo punya dua lockfile (root + apps/web); pin workspace root agar
    // Turbopack tidak menebak dari direktori yang salah.
    root: process.cwd(),
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
};

export default nextConfig;
