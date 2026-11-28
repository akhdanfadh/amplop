import { defineConfig } from "astro/config";

// The landing page, built to plain files in dist/ that Workers static
// assets serve (wrangler.jsonc). /docs/ is kept for Starlight later, in
// this same project.
export default defineConfig({
  site: "https://amplop.akhdan.dev",
  output: "static",
  // The page's whitespace stays as written (Astro 7's default, "jsx",
  // drops whitespace that spans lines between elements).
  compressHTML: false,
  build: {
    // _headers allows styles and scripts from this origin only, so none
    // is inlined into the HTML.
    inlineStylesheets: "never",
  },
  vite: {
    build: {
      // Scripts and assets of any size stay files, for the same reason.
      assetsInlineLimit: 0,
    },
  },
  devToolbar: { enabled: false },
});
