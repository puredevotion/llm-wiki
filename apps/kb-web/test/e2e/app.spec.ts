// One walk through the app on the mock layer: sign in, read the overview, move a task with the menu
// and by dragging on the desktop, decide an approval, and check the PWA manifest is served.
import { expect, test, type Page } from "@playwright/test";

async function signIn(page: Page): Promise<void> {
  await page.goto("/");
  await page.getByLabel("Agent token").fill("human-e2e-token");
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

test("sign in, overview, move a task and decide an approval", async ({ page }) => {
  await signIn(page);
  await expect(page.getByRole("link", { name: /Pending approvals: 1/ })).toBeVisible();

  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: /Tasks/ }).click();
  const inbox = page.getByRole("region", { name: "Inbox column" });
  await expect(inbox.getByText("Triage inbox notes from the weekend")).toBeVisible();
  await page.getByLabel("Move Triage inbox notes from the weekend to").selectOption("waiting");
  await expect(
    page
      .getByRole("region", { name: "Waiting column" })
      .getByText("Triage inbox notes from the weekend"),
  ).toBeVisible();

  await page.getByRole("link", { name: "List" }).click();
  await expect(page.getByRole("list", { name: "Tasks" })).toBeVisible();

  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: /Profile/ })
    .click();
  await page.getByRole("tab", { name: "Approvals" }).click();
  await expect(page.getByRole("button", { name: "Approve gmail.send" })).toBeEnabled();
  await page.getByRole("button", { name: "Approve gmail.send" }).click();
  await expect(page.getByText("Nothing is waiting for you.")).toBeVisible();
});

test("a machine token cannot decide approvals", async ({ page }) => {
  await page.goto("/");
  await page.getByLabel("Agent token").fill("agent-e2e-bot");
  await page.getByRole("button", { name: "Connect" }).click();
  await page.goto("/#/approvals");
  await expect(page.getByRole("note")).toContainText("non-human token");
  await expect(page.getByRole("button", { name: "Approve gmail.send" })).toBeDisabled();
});

test("the token stays in memory: a reload asks again", async ({ page }) => {
  await signIn(page);
  await page.reload();
  await expect(page.getByLabel("Agent token")).toBeVisible();
});

test("serves a valid web manifest and registers icons", async ({ page, request }) => {
  const manifest = await (await request.get("/manifest.webmanifest")).json();
  expect(manifest).toMatchObject({ display: "standalone", start_url: "/", scope: "/" });
  for (const icon of manifest.icons as { src: string }[]) {
    expect((await request.get(icon.src)).ok()).toBe(true);
  }
  await page.goto("/");
  await expect(page.locator('link[rel="manifest"]')).toHaveAttribute(
    "href",
    "/manifest.webmanifest",
  );
});

test("@desktop drags a card to another column with the pointer", async ({ page }) => {
  await signIn(page);
  await page.goto("/#/tasks");
  const handle = page.getByRole("button", { name: "Drag Look into passkeys for the web UI" });
  await expect(handle).toBeVisible();
  const from = await handle.boundingBox();
  const target = await page.getByRole("region", { name: "Someday column" }).boundingBox();
  if (!from || !target) throw new Error("layout missing");
  await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
  await page.mouse.down();
  await page.mouse.move(target.x + target.width / 2, target.y + 120, { steps: 12 });
  await page.mouse.up();
  await expect(
    page
      .getByRole("region", { name: "Someday column" })
      .getByText("Look into passkeys for the web UI"),
  ).toBeVisible();
});
