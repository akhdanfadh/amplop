import { MutationObserver } from "@tanstack/react-query";
import { describe, expect, it } from "vite-plus/test";
import { fakeClock, seconds } from "@/test/clock";
import { contract } from "@/test/contract";
import { testQueryClient } from "@/test/query-client";
import { held } from "@/test/server";
import { settled } from "@/test/settled";
import { clearTabAccountData } from "./account-data";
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
      variables: { subject: "Lunch" },
      failure: new ApiError("http", { method: "POST", status: 502 }),
      isWhat: "the first",
    },
    {
      what: "a lost first try's error when the write has no variables",
      variables: undefined,
      failure: new ApiError("http", { method: "POST", status: 502 }),
      isWhat: "the first",
    },
    {
      what: "a later try's refusal after a first one that amplop refused too",
      variables: { subject: "Lunch" },
      failure: new ApiError("http", {
        method: "POST",
        status: 429,
        problem: { type: "/api/v0/problems/too-many-requests" },
      }),
      isWhat: "the later",
    },
  ])("fails with $what, also across renders", async ({ variables, failure, isWhat }) => {
    // Given a write whose next try meets the update, as transport answers
    // it: held until it shows, then refused.
    const clock = fakeClock();
    const refused = refusal();
    let tries = 0;
    const mutationFn = async () => {
      tries++;
      if (tries === 1) throw failure;
      updatingUntilTheEnd();
      await waitUntilReady("until-shown", undefined, () => refused);
    };
    const options = () => optionsFor("sendMessage", { mutationFn });
    const observer = new MutationObserver<unknown, unknown, object | undefined>(
      testQueryClient(),
      options(),
    );

    // When a component renders between the tries, which gives new options.
    const outcome = observer.mutate(variables).catch((err: unknown) => err);
    await clock.advance(0);
    observer.setOptions(options());
    await clock.advance(1_000);
    await clock.advance(shownAfterMs);

    // Then
    await expect(outcome).resolves.toBe(isWhat === "the first" ? failure : refused);
    expect(tries).toBe(2);
  });

  it("fails with a lost first try's error, not the refusal of a session on hold after it", async () => {
    // Given a write that maintenance refuses after its first try.
    const clock = fakeClock();
    const lost = new ApiError("http", { method: "POST", status: 502 });
    let tries = 0;
    const mutationFn = async () => {
      tries++;
      throw tries === 1
        ? lost
        : new ApiError("http", {
            method: "POST",
            status: 403,
            problem: { type: "/api/v0/problems/session-on-hold" },
          });
    };

    // When
    const outcome = new MutationObserver<unknown, unknown, object>(
      testQueryClient(),
      optionsFor("sendMessage", { mutationFn }),
    )
      .mutate({ subject: "Lunch" })
      .catch((err: unknown) => err);
    await clock.advance(5_000);

    // Then
    await expect(outcome).resolves.toBe(lost);
  });

  it("starts a second press without the try the first one lost", async () => {
    // Given a write without variables whose first press lost every try.
    const clock = fakeClock();
    const refused = refusal();
    const lost = new ApiError("http", { method: "POST", status: 502 });
    let press = 1;
    const mutationFn = async () => {
      if (press === 1) throw lost;
      updatingUntilTheEnd();
      await waitUntilReady("until-shown", undefined, () => refused);
    };
    const observer = new MutationObserver<unknown, unknown, undefined>(
      testQueryClient(),
      optionsFor("stopTOTPOffer", { mutationFn }),
    );
    const first = observer.mutate(undefined).catch((err: unknown) => err);
    await clock.advance(60_000);
    await expect(first).resolves.toBe(lost);

    // When it is pressed again, and that press meets the update.
    press = 2;
    const second = observer.mutate(undefined).catch((err: unknown) => err);
    await clock.advance(shownAfterMs);

    // Then it fails with its own refusal.
    await expect(second).resolves.toBe(refused);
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

  it.each([
    { when: "while its first try runs", waiting: false },
    { when: "during the wait before its retry", waiting: true },
  ])(
    "sends an idempotent write no more once the account's data was cleared $when",
    async ({ waiting }) => {
      // Given a first try that is lost.
      const clock = fakeClock();
      const client = testQueryClient();
      const lost = new ApiError("network", { method: "POST" });
      const answer = held();
      let tries = 0;
      const mutationFn = async () => {
        tries++;
        await answer.promise;
        throw lost;
      };
      const outcome = new MutationObserver<unknown, unknown, undefined>(
        client,
        optionsFor("stopTOTPOffer", { mutationFn }),
      )
        .mutate(undefined)
        .catch((err: unknown) => err);
      if (waiting) answer.resolve();
      await clock.advance(0);

      // When
      clearTabAccountData(client);
      answer.resolve();
      await seconds(clock, 4);

      // Then
      await expect(outcome).resolves.toBe(lost);
      expect(tries).toBe(1);
    },
  );

  it("fails with the lost try's error, not a later refusal's, when the account's data was cleared after both", async () => {
    // Given a first try that is lost, and a second one refused for an update.
    const clock = fakeClock();
    const client = testQueryClient();
    const lost = new ApiError("network", { method: "POST" });
    const failures = [lost, refusal()];
    let tries = 0;
    const outcome = new MutationObserver<unknown, unknown, undefined>(
      client,
      optionsFor("stopTOTPOffer", {
        mutationFn: () => Promise.reject(failures[tries++] ?? new Error("a third try")),
      }),
    )
      .mutate(undefined)
      .catch((err: unknown) => err);
    await clock.advance(0);
    await seconds(clock, 1);
    expect(tries).toBe(2);

    // When
    clearTabAccountData(client);
    await seconds(clock, 4);

    // Then
    await expect(outcome).resolves.toBe(lost);
    expect(tries).toBe(2);
  });

  it("sends an idempotent write again that was pressed after the account's data was cleared", async () => {
    // Given
    const clock = fakeClock();
    const client = testQueryClient();
    clearTabAccountData(client);
    let tries = 0;
    const mutationFn = async () => {
      tries++;
      if (tries === 1) throw new ApiError("network", { method: "POST" });
      return "sent";
    };

    // When
    const write = settled(
      new MutationObserver<unknown, unknown, undefined>(
        client,
        optionsFor("stopTOTPOffer", { mutationFn }),
      ).mutate(undefined),
    );
    await seconds(clock, 4);

    // Then
    expect(write).toEqual({ as: "done", value: "sent" });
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
