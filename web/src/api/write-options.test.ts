import { describe, expect, it } from "vite-plus/test";
import { contract } from "@/test/contract";
import { idempotentWrites, writeOptions } from "./write-options";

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

  it.each([{ retry: 3 }, { retryDelay: 1_000 }, { networkMode: "online" }])(
    "refuses a call's own %j",
    (options) => {
      expect(() => optionsFor("createLabel", options)).toThrow(
        "createLabel: a write's retry comes from the contract's x-idempotent, not from its call.",
      );
    },
  );
});
