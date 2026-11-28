// Puts the hashes of the app's shell's inline scripts into a _headers
// file's Content-Security-Policy, where it says {shell-script-hashes}, as
// amplop's server does for the app's own policy. build.sh runs it last,
// on the built shell, whose inline scripts change with every build.
//
// Run: node site/demo/csp.mjs <shell.html> <_headers>. It rewrites
// _headers in place, and fails when the placeholder is missing.
import crypto from "node:crypto";
import fs from "node:fs";

const [shellFile, headersFile] = process.argv.slice(2);
const placeholder = "{shell-script-hashes}";

// Each <script> without a src, with its text. TanStack Start's shell
// writes plain tags with no </script> inside a script, so a pattern reads
// them as a browser does.
const inline = /<script\b(?![^>]*\ssrc\s*=)[^>]*>([\s\S]*?)<\/script>/gi;

const shell = fs.readFileSync(shellFile, "utf8");
const hashes = [...shell.matchAll(inline)].map(([, text]) => {
  // A browser hashes the text as its parser reads it: CR LF and CR as
  // LF, and NUL, which the shell's router state holds, as U+FFFD.
  const read = text.replace(/\r\n?/g, "\n").replaceAll("\0", "\uFFFD");
  const sum = crypto.createHash("sha256").update(read, "utf8");
  return `'sha256-${sum.digest("base64")}'`;
});

const headers = fs.readFileSync(headersFile, "utf8");
if (!headers.includes(placeholder)) {
  console.error(`${headersFile} has no ${placeholder} to replace.`);
  process.exit(1);
}
fs.writeFileSync(headersFile, headers.replaceAll(placeholder, hashes.join(" ")));
console.log(`Allowed ${hashes.length} inline scripts of the shell by hash.`);
