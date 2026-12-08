import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderApp } from "../support/harness";

function rect(left: number, top: number, width: number, height: number): DOMRect {
  return {
    left,
    top,
    width,
    height,
    right: left + width,
    bottom: top + height,
    x: left,
    y: top,
    toJSON: () => ({}),
  };
}

const COLUMN_X: Record<string, number> = {
  inbox: 0,
  next: 300,
  in_progress: 600,
  waiting: 900,
  someday: 1200,
  done: 1500,
};

/** jsdom has no layout: give each column and card a box so the drop maths has something to read. */
function layout(): () => void {
  const spy = vi
    .spyOn(HTMLElement.prototype, "getBoundingClientRect")
    .mockImplementation(function (this: HTMLElement) {
      const column = this.dataset["column"];
      if (column !== undefined) return rect(COLUMN_X[column] ?? 0, 0, 280, 800);
      if (this.dataset["card"] !== undefined) {
        const parent = this.closest<HTMLElement>("[data-column]");
        const siblings = [...(parent?.querySelectorAll("[data-card]") ?? [])];
        const x = COLUMN_X[parent?.dataset["column"] ?? "inbox"] ?? 0;
        return rect(x, 100 + siblings.indexOf(this) * 100, 280, 80);
      }
      return rect(0, 0, 0, 0);
    });
  return () => spy.mockRestore();
}

afterEach(() => vi.restoreAllMocks());

describe("dragging a card by its handle", () => {
  it("drops onto another column at the pointer's position and persists the move", async () => {
    const restore = layout();
    const view = renderApp({ hash: "#/tasks" });
    const handle = await screen.findByRole("button", {
      name: "Drag Triage inbox notes from the weekend",
    });

    fireEvent.pointerDown(handle, {
      pointerId: 1,
      clientX: 10,
      clientY: 110,
      button: 0,
      buttons: 1,
    });
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: 200, clientY: 120, buttons: 1 });
    // Over the To do column, between its first (y 100-180) and second (200-280) card.
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: 400, clientY: 195, buttons: 1 });
    await waitFor(() =>
      expect(screen.getByRole("region", { name: "To do column" })).toHaveAttribute(
        "data-over",
        "true",
      ),
    );
    fireEvent.pointerUp(handle, { pointerId: 1, clientX: 400, clientY: 195 });

    await waitFor(() =>
      expect(view.backend.fixtures().tasks.find((t) => t.id === "task-1")?.status).toBe("next"),
    );
    const next = view.backend
      .fixtures()
      .tasks.filter((t) => t.status === "next")
      .toSorted((a, b) => a.position - b.position);
    expect(next.map((t) => t.id)).toEqual(["task-3", "task-1", "task-4", "task-5"]);
    expect(await screen.findByRole("status", { hidden: true })).toHaveTextContent(
      "Moved Triage inbox notes from the weekend to To do",
    );
    restore();
  });

  it("does nothing when the card is dropped where it started", async () => {
    const restore = layout();
    const view = renderApp({ hash: "#/tasks" });
    const handle = await screen.findByRole("button", {
      name: "Drag Triage inbox notes from the weekend",
    });
    fireEvent.pointerDown(handle, {
      pointerId: 2,
      clientX: 10,
      clientY: 110,
      button: 0,
      buttons: 1,
    });
    fireEvent.pointerMove(handle, { pointerId: 2, clientX: 40, clientY: 115, buttons: 1 });
    fireEvent.pointerUp(handle, { pointerId: 2, clientX: 40, clientY: 115 });
    await new Promise((r) => setTimeout(r, 50));
    const task = view.backend.fixtures().tasks.find((t) => t.id === "task-1");
    expect(task?.status).toBe("inbox");
    restore();
  });

  it("treats a plain tap on the handle as no drag", async () => {
    const restore = layout();
    const view = renderApp({ hash: "#/tasks" });
    const handle = await screen.findByRole("button", {
      name: "Drag Triage inbox notes from the weekend",
    });
    fireEvent.pointerDown(handle, {
      pointerId: 3,
      clientX: 10,
      clientY: 110,
      button: 0,
      buttons: 1,
    });
    fireEvent.pointerUp(handle, { pointerId: 3, clientX: 10, clientY: 110 });
    await new Promise((r) => setTimeout(r, 30));
    expect(view.backend.fixtures().tasks.find((t) => t.id === "task-1")?.status).toBe("inbox");
    restore();
  });
});
