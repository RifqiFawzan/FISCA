self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(self.clients.claim());
});

// Keep authenticated pages and financial API responses network-only.
self.addEventListener("fetch", () => {});
