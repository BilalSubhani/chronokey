import { expect, test } from "@playwright/test";
import { login } from "./login";

const shots = process.env.CHRONOKEY_E2E_OUT ?? "test-results";

test("a wrong token is refused", async ({ page }) => {
  await page.goto("/");
  await page.getByLabel("API token").fill("not-the-token");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("alert")).toContainText("doesn't match");
});

test("with no key open, the busiest keys are a click away", async ({ page }) => {
  await login(page);
  const busiest = page.getByRole("list", { name: "Busiest in the last hour" });
  await expect(busiest.getByRole("link").first()).toBeVisible();
  await busiest.getByRole("link").first().click();
  await expect(page.getByRole("slider", { name: "Change" })).toBeVisible();
});

test("scrub a hash through its changes", async ({ page }) => {
  await login(page);
  await page.getByLabel("Find keys").fill("session:*");
  await page.getByRole("link", { name: /session:8812/ }).click();

  const tape = page.getByRole("slider", { name: "Change" });
  // Opens on the newest change: the PEXPIRE.
  await expect(tape).toHaveAttribute("aria-valuetext", /Change 5 of 5, PEXPIRE/);
  await expect(page.getByText(/^Expiry set: /)).toBeVisible();
  const table = page.getByRole("table");
  await expect(table.getByRole("row", { name: /theme\s+dark\s*light/ })).toHaveCount(0);
  await page.screenshot({ path: `${shots}/key-light.png`, fullPage: true });

  // Keyboard: Home goes to the first change, then step forward.
  await tape.focus();
  await page.keyboard.press("Home");
  await expect(tape).toHaveAttribute("aria-valuetext", /Change 1 of 5, HSET/);
  await expect(table.getByRole("row", { name: /\+\s*user\s+ada/ })).toBeVisible();
  await page.keyboard.press("ArrowRight");
  await expect(tape).toHaveAttribute("aria-valuetext", /Change 2 of 5, HINCRBY/);
  // cart went 3 -> 4: shown as a changed row with the old value.
  await expect(table.getByRole("row", { name: /~\s*cart\s+3\s*4/ })).toBeVisible();
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("ArrowRight");
  await expect(tape).toHaveAttribute("aria-valuetext", /HDEL/);
  await expect(table.getByRole("row", { name: /−\s*cart/ })).toBeVisible();

  // The position is in the URL, so a reload lands on the same change.
  await page.reload();
  await expect(page.getByRole("slider", { name: "Change" })).toHaveAttribute("aria-valuetext", /Change 4 of 5/);

  await page.emulateMedia({ colorScheme: "dark" });
  await page.screenshot({ path: `${shots}/key-dark.png`, fullPage: true });
});

test("JSON strings diff by line", async ({ page }) => {
  await login(page);
  await page.getByLabel("Find keys").fill("user:42:*");
  await page.getByRole("link", { name: /user:42:profile/ }).click();
  const value = page.locator(".value pre");
  await expect(value.locator(".d-removed")).toContainText(['"plan": "free"', '"seats": 1']);
  await expect(value.locator(".d-added")).toContainText(['"plan": "team"', '"seats": 5']);
  await page.screenshot({ path: `${shots}/json.png`, fullPage: true });
});

test("on a phone, a key opens full screen and the tab bar stays", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await login(page);
  await page.getByLabel("Find keys").fill("leaderboard");
  await page.getByRole("link", { name: /leaderboard/ }).click();
  await expect(page.getByRole("slider", { name: "Change" })).toBeVisible();
  await expect(page.getByLabel("Find keys")).toBeHidden();
  await expect(page.getByRole("navigation", { name: "Views" })).toBeInViewport();
  await page.screenshot({ path: `${shots}/mobile.png`, fullPage: true });
  await page.getByRole("link", { name: "All keys" }).click();
  await expect(page.getByLabel("Find keys")).toBeVisible();
});
