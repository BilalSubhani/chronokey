import { expect, test } from "@playwright/test";
import { login } from "./login";

const shots = process.env.CHRONOKEY_E2E_OUT ?? "test-results";

test("the change feed links to a key at that moment", async ({ page }) => {
  await login(page);
  await page.getByRole("navigation", { name: "Views" }).getByRole("link", { name: "Changes" }).click();
  await page.getByLabel("Keys").fill("user:42:*");
  const rows = page.locator(".feed li");
  await expect(rows).toHaveCount(2);
  await expect(rows.first()).toContainText("SET");
  await page.screenshot({ path: `${shots}/changes.png`, fullPage: true });

  // The older change (second row) opens the key on that change.
  await rows.nth(1).getByRole("link", { name: "user:42:profile" }).click();
  await expect(page.getByRole("slider", { name: "Change" })).toHaveAttribute("aria-valuetext", /Change 1 of 2, SET/);
  await expect(page.locator(".value pre")).toContainText('"plan": "free"');
});

test("live shows changes as they happen", async ({ page }) => {
  await login(page);
  await page.getByRole("navigation", { name: "Views" }).getByRole("link", { name: "Live" }).click();
  await page.getByLabel("Keys").fill("live:*");
  await expect(page.getByRole("status")).toContainText("Following new changes");
  // e2e/run.sh writes live:tick every 300 ms.
  const rows = page.locator(".feed li");
  await expect(rows.first()).toContainText("live:tick", { timeout: 5000 });
  const before = await rows.count();
  await expect.poll(() => rows.count(), { timeout: 5000 }).toBeGreaterThan(before);

  // Pausing stops the list from moving.
  await page.getByRole("button", { name: "Pause" }).click();
  const paused = await rows.count();
  await page.waitForTimeout(1200);
  expect(await rows.count()).toBe(paused);
  await expect(page.getByRole("button", { name: /Resume/ })).toBeVisible();
  await page.screenshot({ path: `${shots}/live.png`, fullPage: true });
});
