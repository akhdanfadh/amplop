import { http } from "msw";
import { accountHandlers } from "./accounts";
import { adminHandlers } from "./admin";
import { labelHandlers } from "./labels";
import { mailHandlers } from "./mail";
import { messageHandlers } from "./messages";
import { outgoingHandlers } from "./outgoing";
import { remoteHandlers } from "./remote";
import { api, problem } from "./respond";
import { searchHandlers } from "./search";
import { sessionHandlers } from "./session";

// Every operation the fake answers, one module per API area. MSW takes
// the first handler that matches, so search comes before the
// conversation addresses it would otherwise match as an id.
export const handlers = [
  ...searchHandlers,
  ...mailHandlers,
  ...labelHandlers,
  ...messageHandlers,
  ...outgoingHandlers,
  ...accountHandlers,
  ...sessionHandlers,
  ...adminHandlers,
  ...remoteHandlers,

  // Anything else under the API: a 404, logged, so a gap in the fake
  // shows in the console.
  http.all(`${api}/*`, ({ request }) => {
    console.warn("[demo] no fake answer for", request.method, new URL(request.url).pathname);
    return problem(
      404,
      "/api/v0/problems/not-found",
      "Not found",
      "The demo has no answer for this.",
    );
  }),
];
