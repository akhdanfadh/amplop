import { http, HttpResponse } from "msw";
import { readFile } from "./respond";
import { remoteImage } from "./seed";

// Images from the web: an HTML body may show one from a made-up host on
// the reserved .example domain (RFC 2606), which the fake answers from
// files/ by its file name, as the sender's server would. Nothing on the
// real web is asked.
export const remoteHandlers = [
  http.get(remoteImage, async ({ request }) => {
    const name = new URL(request.url).pathname.slice(1);
    const file = await readFile(name, (type) => type.startsWith("image/"));
    if (!file) return new HttpResponse(null, { status: 404 });
    return new HttpResponse(file.bytes, { headers: { "Content-Type": file.type } });
  }),
];
