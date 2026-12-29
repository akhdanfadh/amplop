// The app's words for Zod's own checks, e.g. a length limit, as a form
// shows them. Imported first, as the router does: Zod applies its
// settings to a schema as the schema is made.
import "@/zod-config";
import { afterEach, vi } from "vite-plus/test";
import { stopAsking } from "@/api/updating";
import { realClock } from "./clock";
import { expectAllAnswered } from "./server";

// Setup for every test, unit and browser: a test that had amplop updating
// leaves it ready to the next, one that faked the clock leaves the real one,
// and a test whose fake server got a request no route knew fails.
afterEach(() => {
  // A request the update still holds goes out as it ends. Nothing answers it
  // from here on: a fake amplop still updating would start the update again.
  vi.stubGlobal("fetch", () => new Promise(() => {}));
  stopAsking();
  realClock();
  expectAllAnswered();
});
