// The Chronokey docs and landing page (Astro Starlight). Build: pnpm build
// in docs/; output in docs/dist. Decision records are copied in from
// docs/decisions by scripts/sync-decisions.mjs, so they live in one place.
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";

export default defineConfig({
  site: process.env.DOCS_SITE || "https://chronokey.example",
  integrations: [
    starlight({
      title: "Chronokey",
      description: "A time machine for Redis and Valkey: see what any key held at any moment, and put it back.",
      logo: { src: "./src/assets/mark.svg", replacesTitle: false },
      customCss: [
        "@fontsource/instrument-sans/400.css",
        "@fontsource/instrument-sans/600.css",
        "@fontsource/jetbrains-mono/400.css",
        "./src/styles/theme.css",
      ],
      social: [{ icon: "github", label: "GitHub", href: "https://github.com/BilalSubhani/chronokey" }],
      editLink: { baseUrl: "https://github.com/BilalSubhani/chronokey/edit/dev/docs/" },
      lastUpdated: false,
      sidebar: [
        { label: "Start", items: ["getting-started", "how-it-works", "supported-versions", "benchmarks"] },
        {
          label: "Guides",
          items: ["guides/choosing-what-to-record", "guides/restore", "guides/security", "guides/reverse-proxy"],
        },
        { label: "Reference", items: ["reference/configuration", "reference/cli", "reference/api"] },
        { label: "Design decisions", collapsed: true, items: [{ autogenerate: { directory: "decisions" } }] },
      ],
    }),
  ],
});
