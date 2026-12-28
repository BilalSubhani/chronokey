# 0028. UI redesign: one gutter, a phone layout, styled native selects

Status: accepted
Date: 2026-12-16

## Context

The first UI worked but looked assembled: the header and the views had
different left margins, the header wrapped onto three rows on a phone, the
Keys view squeezed the key list and the key into one column on a phone,
and the database pickers were bare number boxes.

## Decision

- **One spacing scale and one gutter.** Spacing is a 4px scale; a single
  `--gutter` is the page margin of the header, the key list and every view,
  so left edges line up at every width.
- **One accent, for "now" and "selected" only**: the playhead, the current
  tab, the selected key. No gradients; no shadows except on things that
  float (menus, dialogs). Data in JetBrains Mono, interface in Instrument
  Sans. Every text colour is at least 4.5:1 against its background.
- **Phones get their own layout**: the views move to a bottom tab bar
  (reachable with a thumb, and the header fits on one line), and Keys
  becomes a list that opens the selected key full screen, with a link
  back.
- **Dropdowns are native `<select>`s with `appearance: base-select`.** In
  Chrome, Edge and Safari 27+ the open list is styled like the rest of the
  UI; in Firefox the closed control is styled and the open list is the
  browser's own.
- The timeline is the one emphasised element: taller, with a time axis.

## Alternatives considered

- **A hand-written dropdown (button plus listbox in JavaScript).** Styled
  everywhere, but we would own keyboard handling, focus, screen reader
  announcements, touch and positioning, which are easy to get subtly
  wrong. The native element gets all of that from the browser.
- **A component library (Radix, Headless UI).** Correct and accessible,
  but adds dependencies to a UI that is embedded in the binary for four
  screens and one kind of dropdown.
- **Keep the stacked phone layout and just tidy it.** The list and the key
  compete for one small screen; showing one at a time is what phone users
  expect.
- **A hamburger menu on phones.** Hides four equal views behind a tap; a
  tab bar shows them all.

## Consequences

- Firefox users see the browser's list when a dropdown is open, until
  Firefox supports `base-select`.
- The phone layout is driven by CSS on the same markup, so the end-to-end
  tests cover both; one test checks the phone flow.
- `web/e2e/shoot.mjs` takes screenshots at phone, tablet and desktop
  widths in light and dark, for reviewing UI changes.

## Addendum: the docs site

The docs site (Astro Starlight) now uses the app's tokens. Starlight's colour
variables are set from the app's palette. A few overrides replace its pill buttons,
filled sidebar highlight and terminal window dots with the app's square controls,
left-bar selection and flat panels. Code block colours come from per-theme values in
`astro.config.mjs`, because Expressive Code bakes its colours in at build time and
does not resolve page CSS variables.

Rejected: a custom docs layout instead of Starlight. It would mean rebuilding
search, navigation and the table of contents for a visual change. Also rejected:
leaving Starlight's default look, because the docs and the product would then look
like two different projects.

## Addendum 2: docs layout and spacing

Changing the colours alone left the docs with Starlight's layout: a landing page that was one stretched column (lines of about 130 characters), and 1.5rem between every element whatever it was.

- **Landing page:** it is laid out in `docs/src/components/Landing.astro`, shown in place of Starlight's hero. Starlight's hero component is overridden, and the 404 page keeps the default. The hero has the copy on the left and a drawing of the app's key view on the right: a timeline stopped at 14:03 and the value at that moment. Below it come two text-and-code bands, and the four product facts as rows of a spec sheet (a name column and a text column). Prose is capped at about 34rem.
- **Docs pages:** spacing follows hierarchy. There is 3.25rem above an h2, 2.25rem above an h3, 0.625rem from a heading to its text, 1rem between paragraphs, and 1.5rem around code, tables and asides. The reading column gets more side padding than the header and sidebar, which stay on the app's gutter. Nothing separates the title from the body, and previous/next are plain links under a rule.
- **Code-block settings:** these moved to `docs/ec.config.mjs`, because Starlight's `<Code>` component needs them in a separate file when they contain functions.

Rejected:
- **Writing the landing page in Markdown with CSS hooks.** Markdown can't express the two-column bands.
- **A feature-card grid for the four facts.** It's the generic SaaS look, and the facts read better as a spec sheet.

## Addendum 3: the docs frame

The docs frame takes its layout and behaviour from fumadocs.dev, which Bilal picked as the reference. It is our own CSS on Starlight, with no code taken from Fumadocs.

- **Wide screens:**
  - **No top bar:** the logo and search head the sidebar, and GitHub and the theme picker sit at its foot.
  - **Raised panel:** the page is a panel beside the sidebar.
  - **"On this page":** a slim 15rem column on a thin track.
  - **Sidebar:** group names carry icons, and the current page gets a soft filled highlight.
- **Mid widths:** "On this page" becomes the panel's top strip.
- **Phones:** keep a top bar and a menu.
- **Page title:** every page opens with its title and its one-line description (`PageTitle` override).

Rejected: switching to Fumadocs. It is a React framework, so the docs site would need to be rebuilt for a layout we can get with overrides. Content, search and URLs stay as they are.

## Addendum 4: images in the docs

- **Landing hero:** a real screenshot of the app replaces the drawn timeline. It is `cart:u102` from the live demo, stopped at an HINCRBY with the added field highlighted, because a real screen says more than a drawing. A second band shows the Hot keys view.
- **Getting started:** reuses the key screenshot.
- **Theme:** every screenshot is taken in both themes, and `ThemeImage.astro` shows the one matching the reader's theme. Astro builds AVIF and WebP versions from 640 to 2560px wide, and images below the fold load lazily.
- **How it works:** the text-art diagram is now an SVG component (`FlowDiagram.astro`) drawn in the page's colours. It needs no second image for dark mode, and screen readers get a text description.

Rejected:
- **Mock-ups or illustrations of the UI.** They drift from the real app and look like marketing.
- **One screenshot for both themes.** A dark screenshot on a light page looks pasted in.

## Addendum 5: the logo

Bilal supplied the logo: a rewind arc around a key. It is used as given, with four fixes:
- **Namespace.** The SVG's `xmlns` was `http://w3.org`. Browsers only render an SVG file as an image when it is `http://www.w3.org/2000/svg`.
- **Colour.** It was drawn in `currentColor`, which is black in a favicon and in an `<img>`. The file now sets the brand pink itself, and a lighter pink under `prefers-color-scheme: dark`, in an embedded `<style>`.
- **Margin.** The viewBox is trimmed from 0–100 to 8–96, so the mark fills a 16 px tab icon. The drawing itself is unchanged.
- **In the app** the mark is a CSS mask of the same shape filled with `--accent`, so it follows the app's theme toggle.

Rejected:
- **Inline SVG in React.** It would be a second copy of the shape to keep in sync.
- **Keeping `currentColor`.** It only works inline, never as a favicon.

One consequence: the docs logo is an `<img>`, so it follows the OS theme, not the site's toggle. Both pinks read on both backgrounds.

## Addendum 6: docs search

The search dialog was broken on desktop: the rule styling the search trigger (`site-search button`) also matched Pagefind's clear button, which grew to the input's full width. The rules now target `button[data-open-modal]` only.

The dialog also follows Fumadocs' pattern: one borderless input row over a flat list. Pages get a page icon and their sections a `#`. Excerpts are clamped to two lines, and the selected row gets the accent wash. Only the results scroll, so the input stays in place. On keyboards, Up and Down move through results (`public/search-keys.js`, 20 lines), and a footer lists the keys.

Rejected:
- **Replacing Pagefind** (Algolia, or a custom index). The site has 12 pages, so a hosted service adds a dependency and an account for nothing, and Pagefind's results are already good.
- **Overriding Starlight's `Search` component.** Bilal asked for Fumadocs' look and feel, not its code. CSS plus a small key handler gets there without forking the component, so Starlight upgrades still apply.

## Addendum 7: docs structure

Restyling alone kept us far from the Fumadocs reference: its feel comes from structure and components. Without copying its code, the docs now take its shape. Three Starlight components are replaced:
- **Sidebar** (`Sidebar.astro`): a small label per group and one row per page, each with its own icon. There is no collapsing, because with eleven pages every page can stay in view.
- **Header** (`Header.astro`): logo and search still head the sidebar. The rest of the header becomes a toolbar pinned along the top of the page panel: a breadcrumb, then Live demo, GitHub and a light/dark/system toggle. These replace the old sidebar footer.
- **PageTitle**: the title, the description and two actions: "Copy Markdown" (the page source without MDX imports or components) and "Open on GitHub".

Pages also use components now: icon cards (`Card`, `Cards`) for "Next" and "Read next", and Starlight's `<Steps>` for numbered procedures. Callouts, steps and previous/next are restyled as rounded cards. The title is 1.875rem, and running text uses a softer `--body` colour, so headings and code lead.

The theme toggle stores Starlight's own `starlight-theme` value, so it agrees with the select in the phone menu.

Rejected:
- **Using Fumadocs itself.** Bilal asked for its look and feel, not its code, and it would mean moving the site from Astro to a React framework.
- **More CSS on Starlight's own sidebar and header.** Their markup sets the limits: no per-page icons, and no toolbar in the panel.

## Addendum 8: the landing page, benchmarks and facts

The hero now pairs the question with a working miniature of the product instead of a screenshot. It is a tape (`Tape.astro`): one hash key's six changes on a timeline, the cart that empties itself in the CLI example. Dragging the playhead, or stepping change by change with the arrow keys, shows the key's value at that moment and the change that made it. It is rendered at 14:03:00 on the server, so it reads without JavaScript. On load the playhead sweeps once to that moment, answering the headline, except under `prefers-reduced-motion`. The real screenshot moves to the next section.

The page now answers what Bilal's reviewer asked for:
- **Benchmarks:** a numbers section with throughput against a plain replica, primary CPU, primary memory and write-to-history lag. The CPU, memory and lag figures come from a new script, `bench/primary-cost.sh`: steady shop traffic, the primary's own counters, alone, with a plain replica, and with Chronokey. Results are in `bench/results/2026-12-26-primary-cost.md` and on the Benchmarks page.
- **Facts:** an "At a glance" list of license, version (pre-release, no tag yet), supported versions and what is not supported yet (cluster mode, Redis 7.4+, Valkey 9). Chips in the hero repeat the short form.
- **Canonical URL:** the site default was `chronokey.example`, and the Docker build never set `DOCS_SITE`, so every page told search engines to index a dead domain. The default is now `https://chronokey.dev`.

Rejected:
- **A decorative illustration in the hero** (Fumadocs draws a device). An illustration of our own product does the same job and also shows what the product does.
- **Autoplaying the tape on a loop.** One sweep answers the question. A loop keeps moving while you read.
