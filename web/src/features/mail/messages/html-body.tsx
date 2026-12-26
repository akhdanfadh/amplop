import { useEffect, useRef, useState, type ReactElement } from "react";
import { RetryButton } from "@/components/retry-button";
import { cn } from "@/lib/cn";
import { useFocusHome } from "@/lib/focus-home";
import { watch, type FrameState } from "./frame";
import { MessageLoading } from "./loading";
import { bodyFailed } from "./text";

/**
 * HtmlBody shows the HTML body at url, which the server sends sanitized
 * with its own Content-Security-Policy, in a sandboxed frame as tall as
 * the body. Give it a key per URL, so a new body starts loading afresh.
 */
export function HtmlBody({ url, title }: { url: string; title: string }): ReactElement {
  const frame = useRef<HTMLIFrameElement>(null);
  const [state, setState] = useState<FrameState>("loading");
  // A retry mounts a new frame, which loads the URL again.
  const [attempt, setAttempt] = useState(0);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const current = frame.current;
    // Effects run after the frame is rendered, so this never happens.
    if (!current) return undefined;
    return watch(current, setState);
  }, [attempt]);

  useFocusHome(box, () => frame.current);
  // The failure stays, its Try again waiting, until the new frame answers.
  const retrying = state === "loading" && attempt > 0;

  function retry(): void {
    setState("loading");
    setAttempt((n) => n + 1);
  }

  return (
    <div ref={box} className="relative flex flex-col gap-3">
      {state === "loading" && !retrying && <MessageLoading />}
      {(state === "failed" || retrying) && (
        <div className="flex flex-col items-start gap-3" role="alert">
          <p>{bodyFailed}</p>
          <RetryButton retrying={retrying && "running"} onRetry={retry} />
        </div>
      )}
      <iframe
        key={attempt}
        ref={frame}
        src={url}
        title={title}
        // The body's own Content-Security-Policy repeats this sandbox.
        // Without allow-scripts nothing in the body runs; allow-same-origin
        // lets its inline images load with the session cookie and lets this
        // page read its height and hear its keys and clicks; links open in a
        // new tab, outside the sandbox.
        // NOTE: a plain string attribute, since lint reads only that form
        // when it refuses allow-scripts with allow-same-origin, with which
        // a body could remove its own sandbox.
        sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"
        referrerPolicy="no-referrer"
        className={cn(
          // Mail is written for a white page, whatever the app's theme.
          state === "failed" ? "hidden" : "block h-0 w-full rounded-xl bg-sheet scheme-light",
          // Out of the column, whose gap would move what is below, but not
          // hidden: the body is measured at the frame's width.
          retrying && "absolute top-0",
        )}
      />
    </div>
  );
}
