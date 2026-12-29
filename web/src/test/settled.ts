/**
 * settled tells how work has ended so far: as is "pending", "done", or what it
 * threw, and value what it resolved to. A test reads it as its fake clock
 * moves, where an await would wait on.
 */
export function settled<T>(work: Promise<T>): { as: unknown; value?: T } {
  const end: { as: unknown; value?: T } = { as: "pending" };
  work.then(
    (value) => {
      end.as = "done";
      end.value = value;
    },
    (err: unknown) => (end.as = err),
  );
  return end;
}
