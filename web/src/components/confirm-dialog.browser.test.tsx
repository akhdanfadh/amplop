import { useRef, useState } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { useFocusHome } from "@/lib/focus-home";
import { holdClosing } from "@/test/hold-closing";
import { held } from "@/test/server";
import type { Failure } from "@/api/problem";
import { ConfirmDialog } from "./confirm-dialog";

/**
 * Change is a page's use of ConfirmDialog: a button that opens the dialog,
 * which holds the change save makes until it settles, closes once it is
 * saved, and shows why it failed, the error's message, when save rejects.
 * With opener "goes" the saved change takes the opening button away, as
 * closing a paused registration does, and focus falls back to the link.
 */
function Change({
  save,
  opener = "stays",
}: {
  save: () => Promise<void>;
  opener?: "stays" | "goes";
}) {
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<Failure>();
  const [saved, setSaved] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const link = useRef<HTMLAnchorElement>(null);
  useFocusHome(box, () => link.current);

  function confirm(): void {
    setPending(true);
    setFailure(undefined);
    save().then(
      () => {
        setPending(false);
        setSaved(true);
        setOpen(false);
      },
      (err: Error) => {
        setPending(false);
        setFailure({ errors: [{ message: err.message }], requestId: "req-7" });
      },
    );
  }

  return (
    <div ref={box}>
      {!(saved && opener === "goes") && (
        <button type="button" onClick={() => setOpen(true)}>
          Close registration
        </button>
      )}
      <a ref={link} href="#system-email">
        Go to System email
      </a>
      <ConfirmDialog
        question={
          open
            ? {
                title: "Close registration?",
                description: "Sign-up links that haven't been used stop working.",
                action: "Close registration",
                working: "Closing...",
                failure,
                onConfirm: confirm,
              }
            : undefined
        }
        pending={pending}
        onClose={() => setOpen(false)}
      />
    </div>
  );
}

const dialog = () => page.getByRole("alertdialog");
const opener = () => page.getByRole("button", { name: "Close registration" });
const closing = () => dialog().element().closest("[data-exiting]");

describe("ConfirmDialog", () => {
  it("holds the change until it is saved, then returns focus to its button", async () => {
    const answer = held();
    await render(<Change save={() => answer.promise} />);

    await userEvent.click(opener());
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));
    await expect.element(dialog().getByRole("button", { name: "Closing..." })).toBeVisible();
    await expect.element(dialog().getByRole("button", { name: "Cancel" })).toBeDisabled();
    // A change already sent can't be called back.
    await userEvent.keyboard("{Escape}");
    await expect.element(dialog()).toBeVisible();

    answer.resolve();
    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(opener()).toHaveFocus();
  });

  it("has focus on its button once the change starts by itself", async () => {
    // Given
    const question = {
      title: "Close registration?",
      description: "Sign-up links that haven't been used stop working.",
      action: "Close registration",
      working: "Closing...",
      onConfirm: () => undefined,
    };
    const asks = (pending: boolean) => (
      <ConfirmDialog question={question} pending={pending} onClose={() => undefined} />
    );
    const { rerender } = await render(asks(false));
    await expect.element(dialog().getByRole("button", { name: "Cancel" })).toHaveFocus();

    // When
    await rerender(asks(true));

    // Then
    await expect.element(dialog().getByRole("button", { name: "Closing..." })).toHaveFocus();
  });

  it("shows a failure inside, with its reference, where pressing again retries", async () => {
    const save = vi
      .fn<() => Promise<void>>()
      .mockRejectedValueOnce(new Error("Couldn't close registration."))
      .mockResolvedValue(undefined);
    await render(<Change save={save} />);

    await userEvent.click(opener());
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));
    await expect
      .element(dialog().getByRole("alert"))
      .toHaveTextContent("Couldn't close registration.");
    await expect
      .element(dialog().getByText("Code for reporting this problem: req-7"))
      .toBeVisible();
    // The dialog stays, with focus still on the button that failed.
    await expect
      .element(dialog().getByRole("button", { name: "Close registration" }))
      .toHaveFocus();

    await userEvent.keyboard("{Enter}");
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(save).toHaveBeenCalledTimes(2);
  });

  it("can be cancelled once a change failed", async () => {
    const save = vi
      .fn<() => Promise<void>>()
      .mockRejectedValue(new Error("Couldn't close registration."));
    await render(<Change save={save} />);

    await userEvent.click(opener());
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    await userEvent.keyboard("{Escape}");

    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(opener()).toHaveFocus();
    expect(save).toHaveBeenCalledTimes(1);
  });

  it("keeps its question and why the change failed while it fades", async () => {
    // Given
    const save = vi
      .fn<() => Promise<void>>()
      .mockRejectedValue(new Error("Couldn't close registration."));
    await render(<Change save={save} />);
    await userEvent.click(opener());
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));
    await expect.element(dialog().getByRole("alert")).toBeVisible();
    const words = dialog().element().textContent;
    const letGo = holdClosing();

    // When
    await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));

    // Then
    await expect.poll(closing).not.toBeNull();
    expect(dialog().element().textContent).toBe(words);
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
  });

  it("starts nothing when its button is pressed while it fades", async () => {
    // Given
    const save = vi.fn<() => Promise<void>>().mockResolvedValue(undefined);
    await render(<Change save={save} />);
    await userEvent.click(opener());
    const letGo = holdClosing();
    await userEvent.click(dialog().getByRole("button", { name: "Cancel" }));
    await expect.poll(closing).not.toBeNull();

    // When: forced, since a click waits for a button that no longer moves.
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }), {
      force: true,
    });

    // Then
    letGo();
    await expect.element(dialog()).not.toBeInTheDocument();
    expect(save).not.toHaveBeenCalled();
  });

  it("gives focus to its section's home when the change took its button away", async () => {
    await render(<Change save={() => Promise.resolve()} opener="goes" />);

    await userEvent.click(opener());
    await userEvent.click(dialog().getByRole("button", { name: "Close registration" }));

    await expect.element(dialog()).not.toBeInTheDocument();
    await expect.element(page.getByRole("link", { name: "Go to System email" })).toHaveFocus();
  });
});
