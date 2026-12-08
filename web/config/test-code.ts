import path from "node:path";
import { createFilter, type Plugin } from "vite-plus";

/**
 * The web app's folder, which the globs below are relative to.
 */
const webRoot = path.join(import.meta.dirname, "..");

/**
 * Every file named as a test, in either project. Kept under src/:
 * .vitest/attachments has folders named after tests. A test file outside
 * src/ runs in neither project, and the test rules below skip it.
 */
export const tests = ["src/**/*.{test,spec}.{ts,tsx,js,jsx,mts,cts,mjs,cjs}"];
/**
 * The browser project's tests, which run on a page; the unit project
 * takes every other test under src/, so a misnamed test fails instead of
 * never running.
 */
export const browserTests = ["src/**/*.browser.{test,spec}.{ts,tsx,js,jsx,mts,cts,mjs,cjs}"];
/**
 * Test code: the tests, the test kit (src/test), and a feature's own
 * test/ folder, its tests' helpers.
 */
export const testCode = [...tests, "src/test/**", "src/features/**/test/**"];

/**
 * testCodeOutOfBuild fails a build whose bundle holds test code, however
 * it got there, e.g. through import.meta.glob, which the import rules
 * cannot see.
 */
export function testCodeOutOfBuild(): Plugin {
  const isTestCode = createFilter(testCode, undefined, { resolve: webRoot });
  return {
    name: "amplop:test-code-out-of-build",
    apply: "build",
    generateBundle() {
      // An id may end in a query, e.g. ?raw, which names the same file.
      const found = [...this.getModuleIds()].filter((id) => isTestCode(id.split("?", 1)[0]));
      if (found.length > 0) {
        this.error(`Test code is in the build: ${found.join(", ")}. Only tests import it.`);
      }
    },
  };
}
