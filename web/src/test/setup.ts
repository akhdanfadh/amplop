// The app's words for Zod's own checks, e.g. a length limit, as a form
// shows them. Imported first, as the router does: Zod applies its
// settings to a schema as the schema is made.
import "@/zod-config";
import { afterEach } from "vite-plus/test";
import { realClock } from "./clock";
import { expectAllAnswered } from "./server";

// Setup for every test, unit and browser: a test that faked the clock
// leaves the real one to the next, and a test whose fake server got a
// request no route knew fails.
afterEach(() => {
  realClock();
  expectAllAnswered();
});
