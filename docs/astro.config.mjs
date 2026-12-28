// The Chronokey docs and landing page (Astro Starlight). Build: pnpm build
// in docs/; output in docs/dist. The decision records in docs/decisions are
// internal and stay out of the site.
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";

export default defineConfig({
  // The canonical URL in every page and the sitemap. DOCS_SITE overrides it
  // (for a preview on another host).
  site: process.env.DOCS_SITE || "https://chronokey.dev",
  integrations: [
    starlight({
      title: "Chronokey",
      description: "A time machine for Redis and Valkey: see what any key held at any moment, and put it back.",
      logo: { src: "./src/assets/logo.svg", replacesTitle: false },
      favicon: "/favicon.svg",
      customCss: [
        "@fontsource/instrument-sans/400.css",
        "@fontsource/instrument-sans/600.css",
        "@fontsource/jetbrains-mono/400.css",
        "./src/styles/theme.css",
      ],
      social: [{ icon: "github", label: "GitHub", href: "https://github.com/BilalSubhani/chronokey" }],
      lastUpdated: false,
      // Arrow keys in the search dialog.
      head: [{ tag: "script", attrs: { src: "/search-keys.js", defer: true } }],
      components: {
        Header: "./src/components/Header.astro",
        Hero: "./src/components/Hero.astro",
        PageTitle: "./src/components/PageTitle.astro",
        Sidebar: "./src/components/Sidebar.astro",
      },
      sidebar: [
        { label: "Start", items: ["getting-started", "how-it-works", "supported-versions", "benchmarks"] },
        {
          label: "Guides",
          items: ["guides/choosing-what-to-record", "guides/restore", "guides/security", "guides/reverse-proxy"],
        },
        { label: "Reference", items: ["reference/configuration", "reference/cli", "reference/api"] },
      ],
    }),
  ],
});
