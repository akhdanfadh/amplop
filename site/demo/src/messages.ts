import { http, HttpResponse } from "msw";
import type { ResponseMessageContent } from "@/api/generated/model";
import { api, json, messageNotFound, notFound, readFile } from "./respond";
import { findMessage, readHtml, writeHtml, type Message } from "./store";

// The Messages operations: what a message's view shows, its HTML body
// for the view's frame, and its parts, whose bytes are files in files/.

// The body's policy, as the server sends it: nothing in it runs, and it
// loads only its own CSS and amplop's images, and with remote images
// allowed, images from the web too.
const bodyPolicy =
  "sandbox allow-same-origin allow-popups allow-popups-to-escape-sandbox; " +
  "default-src 'none'; style-src 'unsafe-inline'; form-action 'none'; " +
  "base-uri 'none'; frame-ancestors 'self'";
const imagesBlocked = "; img-src 'self'";
const imagesAllowed = "; img-src 'self' http: https:";

// partNotFound returns the 404 of a part the message has not.
const partNotFound = () =>
  notFound(
    "/api/v0/problems/message-part-not-found",
    "Part not found",
    "The message has no such part to show.",
  );

// The address under which a message's content is served.
const base = (m: Message) => `${api}/messages/${m.id}`;

// isRemote reports whether an image's src loads it from the web.
const isRemote = (src: string) => /^https?:/i.test(src.trim());

// images returns the images an HTML document shows, with their src.
const images = (doc: Document) =>
  [...doc.querySelectorAll("img[src]")].map((img) => ({ img, src: img.getAttribute("src")! }));

// hasRemote reports whether an HTML body shows an image from the web.
function hasRemote(html: string): boolean {
  return images(readHtml(html)).some(({ src }) => isRemote(src));
}

// bodyPage returns a message's HTML as the body's frame loads it, a whole
// page: an image shown by cid: loads from its part's URL, as the
// sanitizer rewrites it, and an image from the web keeps its src only
// when remote is true; otherwise the sanitizer drops the src and keeps
// the rest of the img.
function bodyPage(m: Message, remote: boolean): string {
  const doc = readHtml(m.html ?? "");
  for (const { img, src } of images(doc)) {
    const part = m.parts.find((p) => p.cid && src.trim() === `cid:${p.cid}`);
    if (part) img.setAttribute("src", `${base(m)}/parts/${part.partId}`);
    else if (isRemote(src) && !remote) img.removeAttribute("src");
  }
  const charset = doc.createElement("meta");
  charset.setAttribute("charset", "utf-8");
  doc.head.prepend(charset);
  return writeHtml(doc);
}

export const messageHandlers = [
  http.get(`${api}/messages/:id/content`, ({ params }) => {
    const found = findMessage(String(params.id));
    if (!found) return messageNotFound();
    const m = found.message;
    const body =
      m.html !== undefined
        ? {
            clipped: false,
            partId: m.bodyPartId,
            remoteUrl: `${base(m)}/bodies/${m.bodyPartId}?remote=allowed`,
            text: null,
            type: "html" as const,
            url: `${base(m)}/bodies/${m.bodyPartId}`,
          }
        : {
            clipped: false,
            partId: m.bodyPartId,
            remoteUrl: null,
            text: m.text ?? "",
            type: "text" as const,
            url: `${base(m)}/parts/${m.bodyPartId}`,
          };
    return json<ResponseMessageContent>({
      data: {
        // An image the HTML shows is no download.
        attachments: m.parts
          .filter((p) => !p.cid)
          .map((p) => ({
            filename: p.filename,
            mediaType: p.mediaType,
            partId: p.partId,
            size: p.size,
            url: `${base(m)}/parts/${p.partId}`,
          })),
        bodies: [body],
        remote: m.html !== undefined && hasRemote(m.html) ? "blocked" : "none",
      },
    });
  }),

  http.get(`${api}/messages/:id/bodies/:part`, ({ request, params }) => {
    const found = findMessage(String(params.id));
    if (!found || found.message.html === undefined || params.part !== found.message.bodyPartId) {
      return messageNotFound();
    }
    const allowed = new URL(request.url).searchParams.get("remote") === "allowed";
    return new HttpResponse(bodyPage(found.message, allowed), {
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        "Content-Security-Policy": bodyPolicy + (allowed ? imagesAllowed : imagesBlocked),
        "X-Frame-Options": "SAMEORIGIN",
        "Cache-Control": "no-store",
      },
    });
  }),

  http.get(`${api}/messages/:id/parts/:part`, async ({ params }) => {
    const found = findMessage(String(params.id));
    if (!found) return messageNotFound();
    const m = found.message;
    if (params.part === m.bodyPartId && m.text !== undefined) {
      return new HttpResponse(m.text, { headers: { "Content-Type": "text/plain; charset=utf-8" } });
    }
    const part = m.parts.find((p) => p.partId === params.part);
    if (!part) return partNotFound();
    const file = await readFile(part.file, (type) => type.split(";")[0] === part.mediaType);
    if (!file) return partNotFound();
    // Images show inline; anything else downloads, and runs nothing.
    const inline = /^image\/(png|jpeg|gif|webp)$/.test(part.mediaType);
    return new HttpResponse(file.bytes, {
      headers: {
        "Content-Type": part.mediaType,
        "X-Content-Type-Options": "nosniff",
        ...(inline
          ? {}
          : {
              "Content-Disposition": `attachment; filename*=UTF-8''${encodeURIComponent(part.filename)}`,
              "Content-Security-Policy": "sandbox; default-src 'none'",
            }),
      },
    });
  }),
];
