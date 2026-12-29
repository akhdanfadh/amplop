import { MutationObserver } from "@tanstack/react-query";
import { describe, expect, it } from "vite-plus/test";
import { fakeClock } from "@/test/clock";
import { contract } from "@/test/contract";
import { testQueryClient } from "@/test/query-client";
import { settled } from "@/test/settled";
import { ApiError } from "./transport";
import { currentReadiness, heardUpdating, shownAfterMs, waitUntilReady } from "./updating";
import { idempotentWrites, waitedWrites, writeOptions } from "./write-options";

const writeMethods = new Set(["post", "put", "patch", "delete"]);

/**
 * The contract's writes: each operation's ID and whether it is marked
 * x-idempotent.
 */
const writes = Object.values(contract.paths).flatMap((item) =>
  Object.entries(item)
    .filter(([method]) => writeMethods.has(method))
    .map(([, operation]) => ({
      operationId: operation.operationId,
      idempotent: operation["x-idempotent"] === true,
    })),
);

/**
 * optionsFor returns writeOptions' options for operationId's write, given
 * the call's options.
 */
function optionsFor(operationId: string, options = {}) {
  return writeOptions(options, { url: "" }, { operationId, operationName: operationId });
}

/**
 * refusal is amplop's `updating` answer to a write.
 */
function refusal(): ApiError {
  return new ApiError("http", {
    method: "POST",
    status: 503,
    problem: { type: "/api/v0/problems/updating" },
  });
}

/**
 * updatingUntilTheEnd has amplop update for the rest of the test.
 */
function updatingUntilTheEnd(): void {
  heardUpdating(refusal(), async () => new ApiError("network"));
}

/**
 * rereads is a callback that reads something again, which amplop holds.
 */
const rereads = () => new Promise(() => {});

describe("writeOptions", () => {
  it("lists exactly the writes the contract marks x-idempotent", () => {
    const marked = writes.filter((write) => write.idempotent).map((write) => write.operationId);
    expect(marked.length).toBeGreaterThan(0);
    expect(idempotentWrites).toEqual(new Set(marked));
  });

  it("repeats only the listed writes", () => {
    for (const { operationId, idempotent } of writes) {
      expect({ operationId, retries: optionsFor(operationId).retry !== false }).toEqual({
        operationId,
        retries: idempotent,
      });
    }
  });

  it("sends every write while the browser reports itself offline", () => {
    for (const { operationId } of writes) {
      expect(optionsFor(operationId).networkMode).toBe("always");
    }
  });

  it.each(["onSuccess", "onError", "onSettled"] as const)(
    "waits for what %s returns, but only until amplop's update shows",
    async (callback) => {
      // Given a callback that reads something again, which amplop holds.
      const clock = fakeClock();
      updatingUntilTheEnd();
      let ran = 0;
      const options = optionsFor("createLabel", {
        [callback]: () => {
          ran++;
          return new Promise(() => {});
        },
      });

      // When
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the wrapper ignores what it passes on.
      const wait = (options[callback] as () => Promise<unknown>)();
      let waiting = true;
      void wait.then(() => (waiting = false));
      await clock.advance(shownAfterMs - 1);
      expect({ ran, waiting }).toEqual({ ran: 1, waiting: true });
      await clock.advance(1);

      // Then
      expect({ ran, waiting }).toEqual({ ran: 1, waiting: false });
    },
  );

  it("leaves a Sign out's own wait as it is, and no other write's", () => {
    // When
    const left = writes
      .map((write) => write.operationId)
      .filter((id) => optionsFor(id, { onSettled: rereads }).onSettled === rereads);

    // Then
    expect(left).toEqual(["deleteCurrentSession"]);
    expect([...waitedWrites]).toEqual(left);
  });

  it.each([
    {
      what: "a lost first try's error, not a later try's refusal",
      failure: new ApiError("http", { method: "POST", status: 502 }),
      isWhat: "the first",
    },
    {
      what: "a later try's refusal after a first one that amplop refused too",
      failure: new ApiError("http", {
        method: "POST",
        status: 429,
        problem: { type: "/api/v0/problems/too-many-requests" },
      }),
      isWhat: "the later",
    },
  ])("fails with $what, also across renders", async ({ failure, isWhat }) => {
    // Given a write whose next try meets the update, as transport answers
    // it: held until it shows, then refused.
    const clock = fakeClock();
    const refused = refusal();
    const tried: object[] = [];
    const mutationFn = async (variables: object) => {
      tried.push(variables);
      if (tried.length === 1) throw failure;
      updatingUntilTheEnd();
      await waitUntilReady("until-shown", undefined, () => refused);
      return variables;
    };
    const options = () => optionsFor("sendMessage", { mutationFn });
    const observer = new MutationObserver<unknown, unknown, object>(testQueryClient(), options());

    // When a component renders between the tries, which gives new options.
    const outcome = observer.mutate({ subject: "Lunch" }).catch((err: unknown) => err);
    await clock.advance(0);
    observer.setOptions(options());
    await clock.advance(1_000);
    await clock.advance(shownAfterMs);

    // Then
    await expect(outcome).resolves.toBe(isWhat === "the first" ? failure : refused);
    expect(tried).toHaveLength(2);
  });

  it("fails with its own error when a write has no variables", async () => {
    // Given
    const lost = new ApiError("http", { method: "POST", status: 502 });
    const mutationFn = () => Promise.reject(lost);
    const { mutationFn: send } = optionsFor("sendMessage", { mutationFn });

    // When
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the wrapper passes on what it gets.
    const outcome = (send as (variables: undefined) => Promise<unknown>)(undefined);

    // Then
    await expect(outcome).rejects.toBe(lost);
  });

  it("sends an idempotent write again that was lost before the update shows", async () => {
    // Given a write lost as another request hears that amplop restarts.
    const clock = fakeClock();
    let tries = 0;
    const mutationFn = async () => {
      tries++;
      if (tries > 1) return "sent";
      updatingUntilTheEnd();
      throw new ApiError("http", { method: "POST", status: 502 });
    };

    // When
    const write = settled(
      new MutationObserver<unknown, unknown, object>(
        testQueryClient(),
        optionsFor("sendMessage", { mutationFn }),
      ).mutate({ subject: "Lunch" }),
    );
    await clock.advance(1_000);

    // Then
    expect(currentReadiness()).toBe("waiting");
    expect(write).toEqual({ as: "done", value: "sent" });
    expect(tries).toBe(2);
  });

  it("sends an idempotent write no more once the update shows", async () => {
    // Given a write whose every try is lost.
    const clock = fakeClock();
    const lost = new ApiError("http", { method: "POST", status: 502 });
    let tries = 0;
    const mutationFn = async () => {
      tries++;
      throw lost;
    };
    updatingUntilTheEnd();
    await clock.advance(shownAfterMs);

    // When
    const write = new MutationObserver<unknown, unknown, object>(
      testQueryClient(),
      optionsFor("sendMessage", { mutationFn }),
    ).mutate({ subject: "Lunch" });
    const outcome = write.catch((err: unknown) => err);
    await clock.advance(10_000);

    // Then
    await expect(outcome).resolves.toBe(lost);
    expect(tries).toBe(1);
  });

  it.each([{ retry: 3 }, { retryDelay: 1_000 }, { networkMode: "online" }])(
    "refuses a call's own %j",
    (options) => {
      expect(() => optionsFor("createLabel", options)).toThrow(
        "createLabel: a write's retry comes from the contract's x-idempotent, not from its call.",
      );
    },
  );
});
