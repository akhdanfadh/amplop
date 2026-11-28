// keepDownloadsInTab makes the app's download links work in the demo: a
// click on a link with a download attribute to an API address fetches
// the file through the fake and saves it from the tab.
//
// NOTE: Chromium sends a download link's request past the service worker
// to the network, where the demo's host serves nothing under /api/, so
// the download fails. A fetch from the page goes through the worker.
export function keepDownloadsInTab(): void {
  document.addEventListener(
    "click",
    (event) => {
      const link = event.target instanceof Element ? event.target.closest("a[download]") : null;
      if (!(link instanceof HTMLAnchorElement)) return;
      const url = new URL(link.href);
      if (url.origin !== location.origin || !url.pathname.startsWith("/api/")) return;
      event.preventDefault();
      event.stopPropagation();
      void save(url.href, link.download);
    },
    // Before the app's own handlers see the click.
    { capture: true },
  );
}

// save fetches url and saves it under filename, or under the name the
// response gives when filename is empty.
async function save(url: string, filename: string): Promise<void> {
  const response = await fetch(url);
  if (!response.ok) {
    console.warn("[demo] download failed", response.status, url);
    return;
  }
  const disposition = response.headers.get("Content-Disposition") ?? "";
  const given = /filename\*=UTF-8''([^;]+)/i.exec(disposition)?.[1];
  const blob = URL.createObjectURL(await response.blob());
  const link = document.createElement("a");
  link.href = blob;
  link.download = filename || (given ? decodeURIComponent(given) : "download");
  link.click();
  // Freed later, not at once: a browser may still be reading it.
  setTimeout(() => URL.revokeObjectURL(blob), 60_000);
}
