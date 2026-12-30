// Registers the pass-through service worker at the root path, so the app meets the install criteria.
// A browser without service workers or a refused registration keeps a normal website.
(function () {
  "use strict";

  if (!("serviceWorker" in navigator)) {
    return;
  }
  navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(function () {});
})();
