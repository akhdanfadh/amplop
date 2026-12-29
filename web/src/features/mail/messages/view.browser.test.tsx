import { useRef, type ReactElement } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { page, userEvent } from "vite-plus/test/browser/context";
import { render } from "vitest-browser-react";
import { ApiError } from "@/api/transport";
import { usePageShortcut } from "@/hooks/use-page-shortcut";
import { useFocusHome } from "@/lib/focus-home";
import { boxOf } from "@/test/layout";
import { bodySandbox, messagePath } from "@/test/message-server";
import { renderWithQueries } from "@/test/render-with-queries";
import { doubleTextSize } from "@/test/text-size";
import { phoneSize } from "@/test/viewport";
import { Attachments, type Attachment } from "./attachments";
import { HtmlBody } from "./html-body";
import { MessageContentView, type MessageContent } from "./view";

/**
 * loaded is content that has loaded with the bodies and attachments given.
 */
function loaded(content: Partial<Extract<MessageContent, { status: "success" }>>): MessageContent {
  return { status: "success", bodies: [], remote: "none", attachments: [], ...content };
}

/**
 * frames returns the message's body frames.
 */
function frames(): HTMLIFrameElement[] {
  return [...document.querySelectorAll("iframe")];
}

/**
 * Reader is a page with a button, an empty part, and a section, its heading its
 * home, which shows an HTML body while open.
 */
function Reader({ open }: { open: boolean }): ReactElement {
  const section = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useFocusHome(section, () => heading.current);
  return (
    <>
      <button type="button">Elsewhere</button>
      <p>Nothing here</p>
      <section ref={section}>
        <h2 ref={heading} tabIndex={-1}>
          Lunch
        </h2>
        {open && <HtmlBody url={`${messagePath}fluid`} title="Message" />}
      </section>
    </>
  );
}

describe("MessageContentView", () => {
  // DESIGN.md "States": a quick load shows nothing.
  it("says that a message loads only after a moment, and holds its room from the start", async () => {
    // When
    await render(<MessageContentView content={{ status: "pending" }} />);

    // Then: rewound to the moment it was drawn, so a slow machine reads the
    // same (pending-delay in `src/styles.css`).
    const loading = page.getByRole("status");
    await expect.element(loading).toHaveTextContent("Loading message...");
    const [delay] = loading.element().getAnimations();
    if (!delay) throw new Error("no delay");
    delay.pause();
    delay.currentTime = 0;
    await expect.element(loading).toHaveStyle("opacity: 0");
    const { height } = boxOf(loading);
    delay.finish();
    await expect.element(loading).toHaveStyle("opacity: 1");
    expect(boxOf(loading).height).toBe(height);
  });

  it("shows images from the web only once the member asks", async () => {
    await renderWithQueries(
      <MessageContentView
        content={loaded({
          remote: "blocked",
          bodies: [
            {
              partId: "0",
              type: "html",
              url: `${messagePath}fluid?remote=blocked`,
              remoteUrl: `${messagePath}fluid?remote=allowed`,
            },
          ],
        })}
      />,
    );
    await expect.element(page.getByText(/amplop hides images from the web/)).toBeVisible();
    expect(frames().map((frame) => frame.src)).toEqual([expect.stringContaining("remote=blocked")]);

    await userEvent.click(page.getByRole("button", { name: "Show images" }));

    // The notice says so and takes focus, as its button went away.
    const notice = page.getByRole("note");
    await expect
      .element(notice.getByText("Showing images from the web for this message."))
      .toBeVisible();
    await expect.element(notice).toHaveFocus();
    expect(frames().map((frame) => frame.src)).toEqual([expect.stringContaining("remote=allowed")]);
  });

  it("offers attachments as downloads with their names and sizes", async () => {
    await render(
      <MessageContentView
        content={loaded({
          attachments: [
            {
              partId: "0.1",
              filename: "Budget 2027.xlsx",
              mediaType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
              size: 52_000,
              url: "/api/v0/messages/m/parts/0.1",
            },
            {
              partId: "0.2",
              filename: "",
              mediaType: "application/octet-stream",
              size: 300,
              url: "/api/v0/messages/m/parts/0.2",
            },
          ],
        })}
      />,
    );
    const list = page.getByRole("list", { name: "Attachments" });
    const named = list.getByRole("link", { name: "Budget 2027.xlsx 51 KB" });
    const unnamed = list.getByRole("link", { name: "Unnamed file 300 bytes" });

    await expect.element(named).toHaveAttribute("href", "/api/v0/messages/m/parts/0.1");
    await expect.element(named).toHaveAttribute("download", "Budget 2027.xlsx");
    // An empty download attribute takes the server's name for the file.
    await expect.element(unnamed).toHaveAttribute("download", "");
  });

  it("offers the whole of a long text body as a download", async () => {
    await render(
      <MessageContentView
        content={loaded({
          bodies: [{ partId: "0", type: "text", text: "The start", wholeUrl: "/whole" }],
        })}
      />,
    );
    const link = page.getByRole("link", { name: "Download the whole text" });

    await expect.element(page.getByText(/amplop shows only its start/)).toBeVisible();
    await expect.element(link).toHaveAttribute("href", "/whole");
    await expect.element(link).toHaveAttribute("download", "message.txt");
  });

  it("says when content failed to load, and tries again", async () => {
    const retry = vi.fn<() => void>();
    await render(
      <MessageContentView
        content={{
          status: "error",
          error: new ApiError("http", { method: "GET", status: 502 }),
          retrying: false,
          retry,
        }}
      />,
    );

    await expect
      .element(page.getByRole("alert").getByText(/^Could not load this message\./))
      .toBeVisible();
    await userEvent.click(page.getByRole("button", { name: "Try again" }));
    expect(retry).toHaveBeenCalledOnce();
  });

  it("fits a phone's width without scrolling the page sideways", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    await renderWithQueries(
      <MessageContentView
        content={loaded({
          bodies: [
            {
              partId: "0",
              type: "html",
              url: `${messagePath}wide600`,
              remoteUrl: `${messagePath}wide600`,
            },
          ],
          attachments: [
            {
              partId: "0.1",
              filename: `${"long-name-".repeat(12)}.pdf`,
              mediaType: "application/pdf",
              size: 1,
              url: "/api/v0/messages/m/parts/0.1",
            },
          ],
        })}
      />,
    );
    // The body is shown, scaled to the frame.
    await expect
      .poll(() => frames()[0]?.contentDocument?.documentElement.style.getPropertyValue("zoom"))
      .not.toBe("");

    await expect.element(document.documentElement).not.toScrollSideways();
  });
});

/**
 * part is attachment i, a PDF named filename, offered at an API path.
 */
function part(i: number, filename: string): Attachment {
  return {
    partId: `0.${i}`,
    filename,
    mediaType: "application/pdf",
    size: 52_000,
    url: `/api/v0/messages/m/parts/0.${i}`,
  };
}

describe("Attachments", () => {
  it("cuts long names in the middle, so similar files stay apart", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    await render(
      <Attachments
        attachments={[
          part(1, "Q3-report-northwind-industries-holdings-final-v11.pdf"),
          part(2, "Q3-report-northwind-industries-holdings-final-v12.pdf"),
        ]}
      />,
    );
    const v11 = page.getByRole("link", { name: /final-v11\.pdf/ });
    const v12 = page.getByRole("link", { name: /final-v12\.pdf/ });

    // Each link's name is whole.
    await expect
      .element(v11)
      .toHaveAccessibleName("Q3-report-northwind-industries-holdings-final-v11.pdf 51 KB");
    // The shown text ends differently, while its start is cut.
    expect(v11.element().textContent).not.toBe(v12.element().textContent);
    const start = v11.element().querySelector("bdi span");
    expect(start).toBeCutOff();
  });

  it("shows a cut name whole in a tooltip, and a short one never", async () => {
    await render(
      <Attachments
        attachments={[
          part(1, "Consolidated Financial Statements of Example Holdings, Third Quarter 2026.pdf"),
          part(2, "a.pdf"),
        ]}
      />,
    );

    await userEvent.keyboard("{Tab}");
    await expect
      .element(page.getByRole("tooltip"))
      .toHaveTextContent(
        "Consolidated Financial Statements of Example Holdings, Third Quarter 2026.pdf",
      );
    await userEvent.keyboard("{Tab}");
    await expect.element(page.getByRole("link", { name: /^a\.pdf/ })).toHaveFocus();
    await expect.element(page.getByRole("tooltip")).not.toBeInTheDocument();
  });
});

/**
 * isCutAnywhere reports whether a part of link's shown name is cut.
 */
function isCutAnywhere(link: Element): boolean {
  const pieces = Array.from(link.querySelector("bdi")?.children ?? []);
  return pieces.some((piece) => piece.scrollWidth > piece.clientWidth);
}

describe("Attachments at their limits", () => {
  it("keeps every extension whole at twice the text size", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    // Rem sizes, as a member's larger default text sets them.
    doubleTextSize();
    await render(
      <Attachments
        attachments={[
          part(1, "Q3-report-northwind-industries-holdings-final-v11.xlsx"),
          part(2, "تقرير الربع الثالث النهائي للشركة القابضة.pdf"),
        ]}
      />,
    );

    for (const [link, extension] of [
      [page.getByRole("link", { name: /v11/ }), ".xlsx"],
      [page.getByRole("link", { name: /تقرير/ }), ".pdf"],
    ] as const) {
      const shown = link.element().querySelector("bdi")?.lastElementChild;
      expect(shown?.textContent).toBe(extension);
      expect(shown).not.toBeCutOff();
      // The parts before it give way instead.
      expect(isCutAnywhere(link.element())).toBe(true);
    }
  });

  it("wraps a cut name with no break points inside its tooltip", async () => {
    await page.viewport(phoneSize.width, phoneSize.height);
    const name = `IMG_${"20261113_101530123_".repeat(8)}HDR.jpg`;
    await render(<Attachments attachments={[part(1, name)]} />);

    await userEvent.keyboard("{Tab}");
    const tooltip = page.getByRole("tooltip");
    await expect.element(tooltip).toBeVisible();

    // The tooltip is placed after it first shows, so the look is retried.
    await expect
      .poll(() => tooltip.element().getBoundingClientRect().right)
      .toBeLessThanOrEqual(phoneSize.width);
    // The text stays inside the tooltip's own box.
    await expect.element(tooltip.element()).not.toBeCutOff();
  });

  it("keeps a wide name's end inside the chip, clear of its size", async () => {
    await render(<Attachments attachments={[part(1, `report-${"W".repeat(30)}.WWWWWWWWW`)]} />);
    const link = page.getByRole("link").element();
    const size = link.lastElementChild;
    const end = link.querySelector("bdi")?.lastElementChild;
    if (!size || !end) throw new Error("the chip has no size or name end");

    expect(end).toBeLeftOf(size);
    expect(size).toBeInside(link);
  });
});

describe("Bodies", () => {
  it("lays a text body out in its own direction", async () => {
    await render(
      <MessageContentView
        content={loaded({
          bodies: [{ partId: "0", type: "text", text: "مرحبا، هذا تقرير الربع الثالث." }],
        })}
      />,
    );

    const body = page.getByText("مرحبا، هذا تقرير الربع الثالث.");
    await expect.element(body).toHaveAttribute("dir", "auto");
  });

  it("says when a message has no text", async () => {
    await render(
      <MessageContentView
        content={loaded({ bodies: [{ partId: "0", type: "text", text: "  \n" }] })}
      />,
    );

    await expect.element(page.getByText("This message has no text.")).toBeVisible();
  });
});

/**
 * BodyPage shows an HTML body on a page with a shortcut on Z.
 */
function BodyPage({ run }: { run: () => void }): ReactElement {
  usePageShortcut("Z", run);
  return <HtmlBody url={`${messagePath}fluid`} title="Message body" />;
}

describe("HtmlBody", () => {
  it("runs a page shortcut pressed in the body, once while held", async () => {
    // Given
    const run = vi.fn<() => void>();
    await renderWithQueries(<BodyPage run={run} />);
    const body = page.getByTitle("Message body");
    await expect.element(body).toBeVisible();
    await userEvent.click(body);
    await expect.element(body).toHaveFocus();

    // When
    await userEvent.keyboard("{ControlOrMeta>}{z>3}{/z}{/ControlOrMeta}");

    // Then
    expect(run).toHaveBeenCalledOnce();
  });

  it("shows a body that loads on Try again, and gives it focus", async () => {
    await renderWithQueries(
      <HtmlBody url={`${messagePath}flaky?key=${crypto.randomUUID()}`} title="Message body" />,
    );
    const retry = page.getByRole("button", { name: "Try again" });
    await expect
      .element(page.getByRole("alert").getByText("Could not show this part of the message."))
      .toBeVisible();

    await userEvent.click(retry);

    // The button went away; focus goes to the body that replaced it.
    await expect.element(page.getByTitle("Message body")).toHaveFocus();
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps focus on Try again while the body loads again, and says so", async () => {
    // Given
    await renderWithQueries(
      <HtmlBody
        url={`${messagePath}flaky-stall?key=${crypto.randomUUID()}`}
        title="Message body"
      />,
    );
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();

    // When
    await userEvent.click(retry);

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toHaveFocus();
  });

  it("moves nothing below it while the body loads again, as wide as it will show", async () => {
    // Given
    await renderWithQueries(
      <div style={{ width: "10rem" }}>
        <HtmlBody
          url={`${messagePath}flaky-stall?key=${crypto.randomUUID()}`}
          title="Message body"
        />
        <p>Reply</p>
      </div>,
    );
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();
    const below = page.getByText("Reply").element();
    const { top, width } = below.getBoundingClientRect();

    // When
    await userEvent.click(retry);

    // Then
    await expect.element(page.getByRole("button", { name: "Trying again..." })).toBeVisible();
    expect(below.getBoundingClientRect().top).toBe(top);
    const body = page.getByTitle("Message body").element();
    expect(body.getBoundingClientRect().width).toBe(width);
  });

  it("shows a body that loads on Try again as one that loads at once, clear of what is below", async () => {
    // Given
    await renderWithQueries(
      <div style={{ width: "10rem" }}>
        <HtmlBody url={`${messagePath}fluid`} title="At once" />
        <HtmlBody url={`${messagePath}flaky?key=${crypto.randomUUID()}`} title="On Try again" />
        <p>Reply</p>
      </div>,
    );
    const once = page.getByTitle("At once");
    await expect.poll(() => once.element().clientHeight).toBeGreaterThan(0);

    // When
    await userEvent.click(page.getByRole("button", { name: "Try again" }));

    // Then
    await expect.element(page.getByRole("alert")).not.toBeInTheDocument();
    const { width, height } = once.element().getBoundingClientRect();
    const again = page.getByTitle("On Try again").element().getBoundingClientRect();
    expect(again.width).toBe(width);
    expect(again.height).toBe(height);
    const below = page.getByText("Reply").element().getBoundingClientRect();
    expect(below).toBeBelow(again);
  });

  it("keeps focus on Try again when the body fails again", async () => {
    await renderWithQueries(<HtmlBody url={`${messagePath}error`} title="Message body" />);
    const retry = page.getByRole("button", { name: "Try again" });
    await expect.element(retry).toBeVisible();

    await userEvent.click(retry);

    await expect.element(page.getByRole("alert")).toBeVisible();
    await expect.element(page.getByRole("button", { name: "Try again" })).toHaveFocus();
  });

  it("gives focus to its region's home when it goes with focus in it, wherever focus was before", async () => {
    // Given
    const { rerender } = await renderWithQueries(<Reader open />);
    const frame = page.getByTitle("Message");
    // The body is shown once the frame, first 0 px tall, is as tall as it.
    await expect.poll(() => frame.element().clientHeight).toBeGreaterThan(0);
    page.getByRole("button", { name: "Elsewhere" }).element().focus();
    await userEvent.click(frame);
    await expect.poll(() => document.activeElement).toBe(frame.element());

    // When
    await rerender(<Reader open={false} />);

    // Then
    await expect.element(page.getByRole("heading", { name: "Lunch" })).toHaveFocus();
  });

  it.each(["left", "right", "middle"] as const)(
    "leaves focus alone when it goes after the member left it by a press of the %s button on nothing",
    async (mouseButton) => {
      // Given
      const { rerender } = await renderWithQueries(<Reader open />);
      const frame = page.getByTitle("Message");
      await expect.poll(() => frame.element().clientHeight).toBeGreaterThan(0);
      await userEvent.click(frame);
      await expect.poll(() => document.activeElement).toBe(frame.element());
      await userEvent.click(page.getByText("Nothing here"), { button: mouseButton });

      // When
      await rerender(<Reader open={false} />);

      // Then
      await expect.element(frame).not.toBeInTheDocument();
      expect(document.activeElement).toBe(document.body);
    },
  );

  // A change to the frame's or the fake server's sandbox fails here by
  // name, rather than as a body that never shows.
  it("repeats the body's own sandbox on its frame", async () => {
    await renderWithQueries(<HtmlBody url={`${messagePath}fluid`} title="Message body" />);

    await expect.element(page.getByTitle("Message body")).toHaveAttribute("sandbox", bodySandbox);
  });
});
