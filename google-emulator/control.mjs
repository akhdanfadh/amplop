// The control server amplop's Go tests run in this image instead of its
// default entrypoint: one container per test program, one emulate
// instance per test, each with the test's own seed. It only starts and
// stops instances and passes each request to the instance it names;
// backend/internal/mail/provider/google/googleemulator drives it and
// holds replies itself.
//
//   POST /instances {"seed": {...}, "baseUrl": "http://127.0.0.1:41234"}
//     starts an instance and answers 201 {"id": "..."}. The seed has the
//     shape of emulate.config.mjs; baseUrl is the address clients reach the
//     instance at, its ID tokens' issuer and the base of every address it
//     hands out.
//   DELETE /instances/<id> stops one and answers 204.
//   GET /health answers 200 once the server listens.
//   Any request with an Emulator-Instance header goes to that instance,
//   with its path and body unchanged.

import http from "node:http";
import { createEmulator } from "emulate";

const port = 4000;
const instanceHeader = "emulator-instance";

// NOTE: each instance listens on its own port inside the container, on
// loopback only: emulate's createEmulator offers no way to answer a
// request other than its own listener, nor tells which port it chose for
// port 0. No other process in the container listens, so a port no
// instance holds is free.
const firstInstancePort = 4001;
const lastInstancePort = 65535;
let nextInstancePort = firstInstancePort;

// The running instances by ID: { emulator, port }.
const instances = new Map();
let nextID = 1;

// takePort returns a port no running instance holds.
function takePort() {
  const held = new Set([...instances.values()].map((instance) => instance.port));
  for (let tried = firstInstancePort; tried <= lastInstancePort; tried++) {
    const candidate = nextInstancePort;
    nextInstancePort = candidate === lastInstancePort ? firstInstancePort : candidate + 1;
    if (!held.has(candidate)) return candidate;
  }
  throw new Error("no port left for another instance");
}

// readJSON returns the request's body parsed as JSON.
async function readJSON(request) {
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  return JSON.parse(Buffer.concat(chunks).toString("utf8"));
}

// answer ends response with status and body as JSON, or no body.
function answer(response, status, body) {
  response.writeHead(status, { "content-type": "application/json" });
  response.end(body === undefined ? undefined : JSON.stringify(body));
}

// start starts an instance from the request's seed and base URL and
// answers with its ID. Every failure is an answer: an uncaught one would
// end the process, and every instance with it.
async function start(request, response) {
  let input;
  try {
    input = await readJSON(request);
  } catch (error) {
    return answer(response, 400, { error: `read the request: ${error.message}` });
  }
  if (typeof input?.baseUrl !== "string" || input.baseUrl === "") {
    return answer(response, 400, { error: "baseUrl is required" });
  }
  let instancePort;
  try {
    instancePort = takePort();
  } catch (error) {
    return answer(response, 503, { error: error.message });
  }
  const id = String(nextID++);
  // Held before the instance listens, so a second start cannot take it.
  instances.set(id, { emulator: undefined, port: instancePort });
  try {
    const emulator = await createEmulator({
      service: "google",
      hostname: "127.0.0.1",
      port: instancePort,
      seed: input.seed,
      baseUrl: input.baseUrl,
    });
    instances.set(id, { emulator, port: instancePort });
  } catch (error) {
    instances.delete(id);
    return answer(response, 400, { error: `start an instance: ${error.message}` });
  }
  answer(response, 201, { id });
}

// stop stops the instance with id and answers 204, or 404 if none runs.
async function stop(response, id) {
  const instance = instances.get(id);
  if (!instance?.emulator) return answer(response, 404, { error: `no instance ${id}` });
  instances.delete(id);
  try {
    await instance.emulator.close();
  } catch (error) {
    return answer(response, 500, { error: `stop instance ${id}: ${error.message}` });
  }
  answer(response, 204);
}

// Hop-by-hop fields describe one connection, not the message (RFC 9110
// section 7.6.1), so neither side's are passed on.
const hopByHop = new Set([
  "connection",
  "keep-alive",
  "proxy-connection",
  "transfer-encoding",
  "te",
  "trailer",
  "upgrade",
]);

// endToEnd returns headers without the hop-by-hop fields.
function endToEnd(headers) {
  return Object.fromEntries(Object.entries(headers).filter(([name]) => !hopByHop.has(name)));
}

// forward passes request to the instance on instancePort and its answer
// back. A failure before the answer starts is a 502; one after it ends the
// connection, so the client never takes a cut answer as whole.
function forward(request, response, instancePort) {
  const headers = endToEnd(request.headers);
  delete headers[instanceHeader];
  const upstream = http.request(
    { host: "127.0.0.1", port: instancePort, method: request.method, path: request.url, headers },
    (answered) => {
      response.writeHead(answered.statusCode, answered.statusMessage, endToEnd(answered.headers));
      answered.pipe(response);
      answered.on("error", () => response.destroy());
    },
  );
  upstream.on("error", (error) => {
    if (response.headersSent) return response.destroy();
    answer(response, 502, { error: `reach the instance: ${error.message}` });
  });
  response.on("close", () => {
    if (!response.writableFinished) upstream.destroy();
  });
  request.pipe(upstream);
}

const server = http.createServer((request, response) => {
  const id = request.headers[instanceHeader];
  if (id !== undefined) {
    const instance = instances.get(id);
    if (!instance?.emulator) return answer(response, 404, { error: `no instance ${id}` });
    return forward(request, response, instance.port);
  }
  // URL throws on a malformed request target; uncaught, it would end the
  // process.
  let path;
  try {
    path = new URL(request.url, "http://control").pathname;
  } catch {
    return answer(response, 400, { error: "malformed request target" });
  }
  if (request.method === "GET" && path === "/health") return answer(response, 200, { ok: true });
  if (request.method === "POST" && path === "/instances") return void start(request, response);
  const prefix = "/instances/";
  const stopping = path.startsWith(prefix) ? path.slice(prefix.length) : "";
  if (request.method === "DELETE" && stopping !== "" && !stopping.includes("/")) {
    return void stop(response, stopping);
  }
  answer(response, 404, { error: `no control route ${request.method} ${path}` });
});

// 0.0.0.0 so a published port reaches it.
server.listen(port, "0.0.0.0", () => {
  console.log(`emulate control server listening on port ${port}`);
});

for (const signal of ["SIGINT", "SIGTERM"]) {
  process.once(signal, () => process.exit(0));
}
