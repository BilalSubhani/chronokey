// The Chronokey docs and landing page (Astro Starlight). Build: pnpm build
// in docs/; output in docs/dist. The decision records in docs/decisions are
// internal and stay out of the site.
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";

// The app's colours (web/src/styles.css) for code blocks, per theme.
const tone = (dark, light) => ({ theme }) => (theme.type === "dark" ? dark : light);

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
      lastUpdated: false,
      // Code blocks as flat panels in the app's colours: no window dots.
      expressiveCode: {
        themes: ["github-dark-default", "github-light-default"],
        styleOverrides: {
          borderRadius: "6px",
          borderColor: tone("#252b35", "#e2e5ea"),
          codeBackground: tone("#161a21", "#ffffff"),
          codeFontFamily: "var(--sl-font-mono)",
          codeFontSize: "0.875rem",
          uiFontFamily: "var(--sl-font)",
          frames: {
            frameBoxShadowCssValue: "none",
            editorTabBarBackground: tone("#0b0e12", "#eef0f3"),
            editorActiveTabBackground: tone("#161a21", "#ffffff"),
            editorActiveTabIndicatorTopColor: "transparent",
            editorActiveTabIndicatorBottomColor: tone("#ff4f8a", "#c8215a"),
            terminalTitlebarBackground: tone("#0b0e12", "#eef0f3"),
            terminalTitlebarBorderBottomColor: tone("#252b35", "#e2e5ea"),
            terminalTitlebarDotsOpacity: "0",
            terminalBackground: tone("#161a21", "#ffffff"),
          },
        },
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
