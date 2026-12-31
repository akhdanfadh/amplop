import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { getGetReadyQueryOptions } from "@/api/generated/amplop";
import { onReady, useReadiness } from "@/api/updating";
import { LoadingLine } from "@/components/loading-line";
import { RetryButton } from "@/components/retry-button";
import { cn } from "@/lib/cn";
import { useFocusHome } from "@/lib/focus-home";
import { watch, type FrameState } from "./frame";
import { bodyFailed, loadingMessage } from "./text";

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
  const loadAgain = useCallback(() => {
    setState("loading");
    setAttempt((n) => n + 1);
  }, []);
  // Whether the body has loaded again by itself since the last press, because
  // amplop answered that it is ready.
  const [triedItself, setTriedItself] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const client = useQueryClient();
  // The attempt whose frame was started: none starts while amplop updates or
  // maintenance keeps the member out, whose refusal the frame would show as a
  // failure, and one started stays.
  const waiting = useReadiness() !== "ready";
  const [started, setStarted] = useState(waiting ? undefined : attempt);
  if (!waiting && started !== attempt) setStarted(attempt);
  const hasFrame = started === attempt;

  useEffect(() => {
    const current = frame.current;
    // No frame has started yet; the effect runs again once one has.
    if (!current || !hasFrame) return undefined;
    return watch(current, setState);
  }, [attempt, hasFrame]);

  // The browser loads the frame itself, so transport neither holds it nor
  // hears its answer: a failed body reads "ready" once, which tells transport
  // of an update, and loads again once amplop is ready after one. Through
  // Query, which tries again after a failure that may pass, e.g. the 502 the
  // body itself may have met as the old copy stopped.
  useEffect(() => {
    if (state !== "failed") return undefined;
    let over = false;
    const stop = onReady(loadAgain);
    const answered = () => {
      // "ready" may come from the copy that refused the body a moment before,
      // as it started. One more load then shows it, and only one until the
      // next press, or a body that always fails would load without end.
      if (over || triedItself) return;
      setTriedItself(true);
      loadAgain();
    };
    // A failed read changes nothing here.
    void client.query(getGetReadyQueryOptions()).then(answered, () => undefined);
    return () => {
      over = true;
      stop();
    };
  }, [client, state, loadAgain, triedItself]);

  useFocusHome(box, () => frame.current);
  // The failure stays, its Try again waiting, until the new frame answers. A
  // load that started by itself and may start no frame, e.g. during
  // maintenance, says only that it is loading: nothing is tried meanwhile.
  const retrying = state === "loading" && attempt > 0 && (hasFrame || !triedItself);

  function retry(): void {
    setTriedItself(false);
    loadAgain();
  }

  return (
    <div ref={box} className="relative flex flex-col gap-3">
      {state === "loading" && !retrying && <LoadingLine>{loadingMessage}</LoadingLine>}
      {(state === "failed" || retrying) && (
        <div className="flex flex-col items-start gap-3" role="alert">
          <p>{bodyFailed}</p>
          <RetryButton retrying={retrying && "running"} onRetry={retry} />
        </div>
      )}
      {hasFrame && (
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
      )}
    </div>
  );
}
