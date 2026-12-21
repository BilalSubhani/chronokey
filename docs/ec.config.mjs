// Code blocks as flat panels in the app's colours (web/src/styles.css), with
// no window dots. Kept out of astro.config.mjs because the per-theme colour
// functions can't be serialised, and the landing page's <Code> needs them.
import { defineEcConfig } from "@astrojs/starlight/expressive-code";

const tone = (dark, light) => ({ theme }) => (theme.type === "dark" ? dark : light);

export default defineEcConfig({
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
});
