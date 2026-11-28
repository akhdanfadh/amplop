// Sends a request whose path starts with /demo/ to the demo Worker and
// every other request to the landing Worker, as the host's routes do.
// /api/ gets the landing Worker's 404, as nothing on the host serves it.
export default {
  fetch(request, env) {
    const { pathname } = new URL(request.url);
    // The demo Worker's route is amplop.akhdan.dev/demo/*, which matches
    // only paths that start with /demo/; /demo itself is the landing
    // Worker's, whose _redirects sends it on to /demo/.
    const worker = pathname.startsWith("/demo/") ? env.DEMO : env.LANDING;
    return worker.fetch(request);
  },
};
