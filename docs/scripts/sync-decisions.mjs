// Copies the decision records (docs/decisions/NNNN-*.md) into the site,
// adding the frontmatter Starlight needs. The records stay plain Markdown
// that reads well on GitHub; the copies are build output (gitignored).
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const from = new URL("../decisions/", import.meta.url).pathname;
const to = new URL("../src/content/docs/decisions/", import.meta.url).pathname;
rmSync(to, { recursive: true, force: true });
mkdirSync(to, { recursive: true });

let n = 0;
for (const file of readdirSync(from).sort()) {
  const m = file.match(/^(\d{4})-.*\.md$/);
  if (!m) continue;
  const text = readFileSync(join(from, file), "utf8");
  const h1 = text.match(/^# (.+)$/m);
  if (!h1) throw new Error(`${file}: no "# title" line`);
  const title = h1[1].replace(/"/g, '\\"');
  const body = text
    .replace(/^# .+\n/m, "") // Starlight renders the title itself
    .replace(/\]\((\d{4}-[a-z0-9-]+)\.md\)/g, "](../$1/)"); // links between records
  writeFileSync(join(to, file), `---\ntitle: "${title}"\nsidebar:\n  order: ${Number(m[1])}\n---\n${body}`);
  n++;
}
console.log(`synced ${n} decision records`);
