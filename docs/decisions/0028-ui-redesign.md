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
