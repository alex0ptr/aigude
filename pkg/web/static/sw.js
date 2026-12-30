// A pass-through service worker: it takes over without waiting and sends every request unchanged to the network.
// It reads and writes no cache and has no offline response.
self.addEventListener("install", function () {
  self.skipWaiting();
});

self.addEventListener("activate", function (event) {
  event.waitUntil(self.clients.claim());
});

self.addEventListener("fetch", function (event) {
  event.respondWith(fetch(event.request));
});
