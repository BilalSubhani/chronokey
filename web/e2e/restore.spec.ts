import { expect, test } from "@playwright/test";
import { login } from "./login";

const shots = process.env.CHRONOKEY_E2E_OUT ?? "test-results";

test("restore one key to an earlier change", async ({ page }) => {
  await login(page);
  await page.getByLabel("Find keys").fill("cart:e2e");
  await page.getByRole("link", { name: /cart:e2e/ }).click();
  const tape = page.getByRole("slider", { name: "Change" });
  await tape.focus();
  await page.keyboard.press("Home");
  await expect(tape).toHaveAttribute("aria-valuetext", /Change 1 of 2/);

  await page.getByRole("button", { name: "Restore to this moment…" }).click();
  const dialog = page.getByRole("dialog", { name: "Restore cart:e2e" });
  await expect(dialog).toContainText("1 to restore");
  // Red is the value now ("items": 7), green the old one ("items": 1).
  await expect(dialog.getByText('"items": 7')).toBeVisible();
  await expect(dialog.getByText('"items": 1')).toBeVisible();
  await page.screenshot({ path: `${shots}/restore-key.png`, fullPage: true });

  // The API token is not the restore token.
  await dialog.getByLabel("Restore token").fill(process.env.CHRONOKEY_API_TOKEN ?? "");
  await dialog.getByRole("button", { name: "Write 1 key" }).click();
  await expect(dialog.getByRole("alert")).toContainText("restore token doesn't match");

  await dialog.getByLabel("Restore token").fill(process.env.CHRONOKEY_RESTORE_TOKEN ?? "");
  await dialog.getByRole("button", { name: "Write 1 key" }).click();
  await expect(dialog.getByRole("status")).toContainText("1 restored, 0 deleted");
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toBeHidden();

  // The restore is now a change of its own.
  await expect(tape).toHaveAttribute("aria-valuetext", /of 3/, { timeout: 10_000 });
  await tape.focus();
  await page.keyboard.press("End");
  await expect(tape).toHaveAttribute("aria-valuetext", /Change 3 of 3, RESTORE/);
});

test("restore keys matching a pattern to a time", async ({ page }) => {
  await login(page);
  await page.getByLabel("Find keys").fill("pat:*");
  await expect(page.getByRole("link", { name: /pat:c/ })).toBeVisible();
  // A deleted string key opens on its DEL (this view used to crash).
  await page.getByRole("link", { name: /pat:b/ }).click();
  await expect(page.getByRole("slider", { name: "Change" })).toHaveAttribute("aria-valuetext", /Change 2 of 2, DEL/);
  await expect(page.getByText("Key doesn't exist at this moment")).toBeVisible();
  await page.getByRole("button", { name: "Restore matching keys…" }).click();
  const dialog = page.getByRole("dialog", { name: "Restore keys matching pat:*" });
  await dialog.getByLabel("Back to").fill(process.env.CHRONOKEY_E2E_RESTORE_AT ?? "");
  await dialog.getByRole("button", { name: "Preview" }).click();
  await expect(dialog).toContainText("2 to restore, 1 to delete");
  const plan = dialog.getByRole("list");
  await expect(plan.getByRole("listitem").filter({ hasText: "pat:a" })).toContainText("Restore");
  await expect(plan.getByRole("listitem").filter({ hasText: "pat:b" })).toContainText("Restore");
  await expect(plan.getByRole("listitem").filter({ hasText: "pat:c" })).toContainText("Delete");
  await plan.getByText("pat:a").click(); // expand: 2 goes, 1 comes back
  await page.emulateMedia({ colorScheme: "dark" });
  await page.screenshot({ path: `${shots}/restore-pattern-dark.png`, fullPage: true });

  await dialog.getByLabel("Restore token").fill(process.env.CHRONOKEY_RESTORE_TOKEN ?? "");
  await dialog.getByRole("button", { name: "Write 3 keys" }).click();
  await expect(dialog.getByRole("status")).toContainText("2 restored, 1 deleted");
});
