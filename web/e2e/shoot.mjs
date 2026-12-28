// Screenshots of the UI for design review (not part of CI).
// usage: node e2e/shoot.mjs <outdir> <token> [path ...]
// Each path is shot at phone (390), tablet (820) and desktop (1440)
// widths, in light and dark.
import { chromium } from "@playwright/test";

const [out, token, ...paths] = process.argv.slice(2);
const base = process.env.BASE ?? "http://127.0.0.1:5173";
const sizes = { phone: [390, 844], tablet: [820, 1180], desktop: [1440, 900] };
const only = process.env.ONLY?.split(",");
const schemes = (process.env.SCHEMES ?? "light,dark").split(",");
const browser = await chromium.launch();
// Log in once and reuse the session: the server rate-limits logins.
let storageState;
if (token) {
  const ctx = await browser.newContext();
  const page = await ctx.newPage();
  await page.goto(base + "/");
  await page.locator("input[type=password]").fill(token);
  await page.locator("input[type=password]").press("Enter");
  await page.getByRole("navigation", { name: "Views" }).waitFor();
  storageState = await ctx.storageState();
  await ctx.close();
}
for (const scheme of schemes) {
  for (const [name, [w, h]] of Object.entries(sizes)) {
    if (only && !only.includes(name)) continue;
    const ctx = await browser.newContext({ viewport: { width: w, height: h }, colorScheme: scheme, deviceScaleFactor: 1, storageState });
    const page = await ctx.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
    for (const p of paths.length ? paths : ["/"]) {
      await page.goto(base + p);
      await page.waitForTimeout(Number(process.env.WAIT ?? 1500));
      const file = `${out}/${p.replace(/[^a-z0-9]+/gi, "_") || "root"}-${name}-${scheme}.png`;
      await page.screenshot({ path: file, fullPage: process.env.FULL === "1" });
      console.log(file);
    }
    if (errors.length) console.log("errors:", errors.join(" | "));
    await ctx.close();
  }
}
await browser.close();
