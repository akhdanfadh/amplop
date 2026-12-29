import type { ReactElement } from "react";

/**
 * RequestReference shows id, the reference of a request that failed, which
 * a member gives when reporting the fault. It renders nothing without one,
 * e.g. when the API never answered.
 */
export function RequestReference({ id }: { id: string | undefined }): ReactElement | null {
  if (!id) return null;
  return (
    <p className="text-sm text-muted-foreground">
      {/* A box of its own, so the code goes whole to the next line, and breaks
          only where that is too short too. */}
      Code for reporting this problem:{" "}
      <code className="inline-block max-w-full break-all">{id}</code>
    </p>
  );
}
