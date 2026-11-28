// Checks that every file the seed's messages name is one in files/, so
// the demo never serves the app's shell in a file's place: a missing file
// gets the shell from the host's fallback. build.sh runs it first. It
// imports src/seed.ts, which Node runs by stripping its types.
//
// Run: node site/demo/check-seed.mjs. It exits 1 and names each problem
// when there is one.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { conversations, remoteImage } from "./src/seed.ts";

const files = path.join(path.dirname(fileURLToPath(import.meta.url)), "files");
const problems = [];

// sizeOf returns the size of name in files/, or undefined when it is none.
function sizeOf(name) {
  const file = path.join(files, name);
  return path.dirname(file) === files && fs.existsSync(file) ? fs.statSync(file).size : undefined;
}

// The src of each img in html, in any of HTML's attribute forms: double
// or single quotes, or none.
const imgSrc = /<img\b[^>]*?[\s/]src\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/gi;

// Forms the fake's DOMParser reads as an image to load but imgSrc does
// not check: a srcset, and a tag whose name ends in a slash.
const unchecked = [/[\s/]srcset\s*=/i, /<img\//i];

for (const conversation of conversations) {
  for (const message of conversation.messages) {
    const where = `"${conversation.subject}", message from ${message.from}`;
    for (const file of message.files ?? []) {
      const size = sizeOf(file.file);
      if (size === undefined) problems.push(`${where}: ${file.file} is not in files/`);
      else if (size !== file.size) problems.push(`${where}: ${file.file} is ${size} bytes, not ${file.size}`);
    }
    if (unchecked.some((form) => form.test(message.html ?? ""))) {
      problems.push(`${where}: its HTML has a srcset or an <img/, which this check cannot read`);
    }
    for (const [, double, single, bare] of (message.html ?? "").matchAll(imgSrc)) {
      const src = (double ?? single ?? bare).trim();
      if (src.startsWith("cid:")) {
        if (!(message.files ?? []).some((file) => `cid:${file.cid}` === src)) {
          problems.push(`${where}: no file has ${src}`);
        }
        continue;
      }
      // Any other address would reach the real web, which the demo never asks.
      const name = remoteImage.exec(src)?.[1];
      if (!name) problems.push(`${where}: ${src} is not of the form of seed.ts's remoteImage`);
      else if (sizeOf(name) === undefined) problems.push(`${where}: ${name} is not in files/`);
    }
  }
}

if (problems.length > 0) {
  console.error(`The seed names files the demo cannot serve:\n${problems.join("\n")}`);
  process.exit(1);
}
