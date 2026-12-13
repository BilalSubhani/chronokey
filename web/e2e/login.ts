import { expect, type Page } from "@playwright/test";

export async function login(page: Page) {
  await page.goto("/");
  await page.getByLabel("API token").fill(process.env.CHRONOKEY_API_TOKEN ?? "");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("navigation", { name: "Views" })).toBeVisible();
}
