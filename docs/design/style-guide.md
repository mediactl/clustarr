# Clustarr UI style guide

This guide is the contract for every pixel the web UI draws. It turns Apple's Human Interface Guidelines into tokens the theme already has, or names the token it should add. The theme lives in `ui/static/input.css`, `ui/static/primitives.css` and `ui/static/modal.css`. The design intent and page layouts live in the design spec. This guide covers the measurements: type, spacing, sizes, icons, radii, materials, colour and motion, plus how a test keeps them from drifting.

**How to read it**

- **MUST** is a rule a guard test checks (§14) or a design review rejects.
- **SHOULD** is the default; deviating from it needs a comment in the code that says why.
- **Touch** and **pointer** are the two input tiers (§1). Values are written `touch / pointer`. A single value applies to both.
- A token in `code` that already exists in `input.css` is used as is. A token marked **(new)** is a proposed name; add it to the `:root` token block with the touch value, and override it in the pointer-tier block.
- **Hook** names the `[data-slot]` or `data-*` selector the rule governs.

**Sources.** Apple HIG pages: [Typography](https://developer.apple.com/design/human-interface-guidelines/typography), [Accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility), [Buttons](https://developer.apple.com/design/human-interface-guidelines/buttons), [Toggles](https://developer.apple.com/design/human-interface-guidelines/toggles), [Materials](https://developer.apple.com/design/human-interface-guidelines/materials), [Layout](https://developer.apple.com/design/human-interface-guidelines/layout), [Color](https://developer.apple.com/design/human-interface-guidelines/color), [Images › Parallax effect](https://developer.apple.com/design/human-interface-guidelines/images#Parallax-effect), [Focus and selection](https://developer.apple.com/design/human-interface-guidelines/focus-and-selection), [SF Symbols](https://developer.apple.com/design/human-interface-guidelines/sf-symbols). Also [rdev/liquid-glass-react](https://github.com/rdev/liquid-glass-react) (MIT), evaluated in §9.7. Every value taken from Apple is marked *(HIG)*. A value Apple does not publish is marked *(measured)* or *(ours)*, with the reason.

---

## 0. Non-negotiables

Each of these is a MUST.

1. Every font size, line height, weight and letter spacing comes from the type ramp (§2). Views never write `text-[Npx]`, `leading-*` or `tracking-*`.
2. Every control takes its height, padding, label size and glyph size from its **family** (§5). A view never sets a control's height or width.
3. Every touch target is at least **44×44** on the touch tier *(HIG: iOS/iPadOS default 44×44 pt)*. On the pointer tier it is at least **28×28**, and never under **20×20** *(HIG: macOS default 28×28 pt, minimum 20×20 pt)*.
4. Colours are **roles** (§10), never palette steps. Gold (`--tint`) marks only actions, selection, progress and focus.
5. Corners come from the radius scale, and nested corners are concentric (§8).
6. **Liquid Glass** (regular in control, bar, panel and sheet sizes; clear; tinted) belongs to the functional layer. The content layer uses the **standard materials** (ultra-thin, thin, regular, thick). A platter is the regular material, pre-blurred (§9).
7. Art moves only through the parallax rule set (§9a). No hover scale or lift utilities.
8. Vendored components under `ui/components/` are never edited. The look comes from tokens and unlayered `[data-slot]` rules.

---

## 1. Size classes and input tiers

Apple has exactly **two** size classes per dimension, **compact** and **regular** *(HIG Layout: "Each dimension … is represented by one of two size classes: compact or regular")*, and says to "determine layout based on size classes, not device type or orientation". We follow that: one compact layout, and a regular class that has two shell layouts for its width ranges. The names below are those classes. "Phone", "tablet" and "desktop" are only examples of where each class usually shows up.

| Name | Query | Drives |
| --- | --- | --- |
| **compact** width | `width < 48rem` | shell: floating tab bar; gutters; layout |
| **regular** width, narrow shell | `48rem <= width < 64rem` | shell: top tab bar and overlay sidebar (iPadOS 26's regular-width shell, portrait) |
| **regular** width, wide shell | `width >= 64rem` | shell: persistent sidebar and the content top row (§4.4); a landscape iPad falls here, at touch sizes |
| **compact** height | `height < 32rem` | chrome compacts: the navigation row and section strip stop being sticky; the tab bar shrinks to 44 |
| **touch tier** | default, the `:root` values | type sizes, control sizes, row heights, hit targets |
| **pointer tier** | `@media (pointer: fine) and (width >= 64rem)` | the same, at desktop values |

- **MUST:** Type, controls, rows and hit targets switch on **the pointer-tier query and nothing else**.
  - Today several rules size controls on `@media (pointer: coarse)` (`input.css` around lines 2009 and 3069). A narrow window driven by a mouse then gets touch type with desktop controls.
  - Convert each `(pointer: coarse)` sizing rule into the default (touch) value, overridden inside the pointer-tier block.
  - `(pointer: coarse)` stays allowed only for behaviour, never for size: hover-only reveals and `:hover` styles.
- **MUST:** Layout (gutters, columns, shell) keys on size class or on container queries, never on the tier.

---

## 2. Typography

### 2.1 Family

```css
--font-sans: -apple-system, BlinkMacSystemFont, "Inter Variable", "Inter", <CJK/Arabic/Hebrew/Devanagari Noto fallbacks>, system-ui, sans-serif;
--font-rounded: ui-rounded, "SF Pro Rounded", var(--font-sans);
--font-mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, monospace;
```

- **MUST:** SF is used where the system provides it (Apple devices). Everywhere else the face is self-hosted Inter Variable with `font-optical-sizing: auto`, which switches to Inter's display cut at large sizes, as SF switches to SF Pro Display.
- **MUST:** Only weights **400, 500, 600 and 700** are used *(HIG: "prefer Regular, Medium, Semibold, or Bold … avoid Ultralight, Thin, and Light")*.
  - 800 is not in the ramp. The `--text-display--font-weight: 800` token becomes 700.
- **MUST:** No text is smaller than **11px** *(HIG: iOS minimum 11 pt)*. The one exception is the tab bar label at **10px**, which is Apple's own tab-bar size.

### 2.2 The ramp

The touch tier is Apple's iOS/iPadOS ramp at the default Dynamic Type size, exactly *(HIG)*.

The pointer tier is our own. macOS's ramp (Body 13, Footnote 10) *(HIG)* is too small for a browser at desktop viewing distance, and Mac Catalyst's 77% scale has the same problem. So the pointer tier is iOS × ≈0.88, rounded to whole pixels, which lands between iPadOS and macOS.

Tracking is Inter's, from its dynamic-metrics curve. Under SF (`@supports (font: -apple-system-body)`) every `--ls-*` is `0`, because SF tracks itself *(HIG: "the system font dynamically adjusts tracking at every point size")*.

| Style | Touch size / leading | Pointer size / leading | Weight | Tracking, Inter (touch / pointer) | Tokens | Utility |
| --- | --- | --- | --- | --- | --- | --- |
| Display | clamp(34px, 2.4vw + 22px, 56px) / ×1.1 | same | 700 | −0.022em | `--text-display*`, `--ls-display` | `text-display` |
| Large Title | 34 / 41 | 30 / 36 | 700 | −0.022em | `--fs/lh/ls-large-title` | `text-large-title`, `text-3xl` |
| Title 1 | 28 / 34 | 24 / 30 | 700 | −0.021em | `--fs/lh/ls-title-1` | `text-title-1`, `text-2xl` |
| Title 2 | 22 / 28 | 20 / 25 | 700 | −0.018 / −0.017em | `--fs/lh/ls-title-2` | `text-title-2`, `text-xl` |
| Title 3 | 20 / 25 | 17 / 22 | 600 | −0.017 / −0.013em | `--fs/lh/ls-title-3` | `text-title-3`, `text-lg` |
| Headline | 17 / 22 | 15 / 20 | 600 | −0.013 / −0.009em | `--fs/lh/ls-headline` | `text-headline` |
| Body | 17 / 22 | 15 / 20 | 400 | −0.013 / −0.009em | `--fs/lh/ls-body` | `text-body`, `text-base` |
| Callout | 16 / 21 | 14 / 19 | 400 | −0.011 / −0.006em | `--fs/lh/ls-callout` | `text-callout` |
| Subheadline | 15 / 20 | 13 / 18 | 400 | −0.009 / −0.003em | `--fs/lh/ls-subheadline` | `text-subheadline` |
| Footnote | 13 / 18 | 12 / 16 | 400 | −0.003 / 0em | `--fs/lh/ls-footnote` | `text-footnote` |
| Caption 1 | 12 / 16 | 12 / 16 | 400 | 0em | `--fs/lh-caption-1`, `--ls-caption-1` **(new)** = `0em` | `text-caption-1`, `text-xs` |
| Caption 2 | 11 / 13 | 11 / 13 | 500 | +0.005em | `--fs/lh-caption-2`, `--ls-caption-2` **(new)** = `0.005em` | `text-caption-2` |
| **Control** | 17 / 22 | 14 / 20 | 600 in buttons, 400 in fields | −0.013 / −0.006em | `--fs/lh-control` **(new)**, renames `--fs-sm`/`--lh-sm`; `--ls-control` **(new)** | `text-sm` |
| **Control small** | 15 / 20 | 13 / 18 | as above | −0.009 / −0.003em | `--fs/lh/ls-control-sm` **(new)** | none; used by the theme only |
| Tab bar label | 10 / 12 | not used | 600 | 0em | `--fs-tabbar` **(new)** = `10px` (fixed: it does not scale with the root size, as iOS's tab bar) | `text-tabbar` **(new)** |

Notes on the table:

- **Emphasis is a weight change inside a style, never a size change.** Apple's "emphasized" variants step Body to 600 and Title 1 to 700 *(HIG)*.
  - **MUST:** an emphasized Body is `text-body font-semibold`, not `text-headline`. The two look the same, but they mean different things to a reader who changes either one.
- **Leading variants** *(HIG: Apple's tight and loose leading)*. Only these two exist:
  - **loose**: `--lh-body-loose` **(new)** = 24 / 22. **SHOULD** be used for running prose of more than two lines: overviews, bios, descriptions.
  - **tight**: `--lh-footnote-tight` **(new)** = 16 / 14. **MAY** be used for two-line poster captions only.
  - No other leading exists. `leading-relaxed`, `leading-tight`, `leading-snug`, `leading-normal`, `leading-4` and `leading-3` are banned (§14).
- **`text-sm`** is the **control** style.
  - Touch: 17 in a regular control, 15 in a small one (Control small); pointer: 14. It is the label of the vendored buttons, fields, menu items and tabs.
  - **MUST:** content text never uses `text-sm`. Content uses the named styles. This is what removes today's three "secondary" sizes (§15, item 8).

### 2.3 Tracking: one mechanism

Today `html { letter-spacing: var(--ls-body) }` computes to px (−0.208px touch, −0.144px pointer), and every descendant inherits that px value whatever its own size.

The result: 12px text on touch carries −0.208px (−0.017em, which is −1.7%), the pointer tier carries −0.144px, and elements with a `text-*` letter-spacing variable carry their own value. That is three trackings for one size (§15, item 2).

**MUST:** tracking travels as an **unresolved em value in a custom property** and is resolved per element:

```css
html { letter-spacing: normal; --tracking: var(--ls-body); }
:where(body *) { letter-spacing: var(--tracking, 0em); }   /* em is resolved against each element's own size */
/* every text style sets the carrier as well as its size */
.text-display { --tracking: var(--ls-display); }   .text-large-title, .text-3xl { --tracking: var(--ls-large-title); }
.text-title-1, .text-2xl { --tracking: var(--ls-title-1); }   .text-title-2, .text-xl { --tracking: var(--ls-title-2); }
.text-title-3, .text-lg { --tracking: var(--ls-title-3); }   .text-headline { --tracking: var(--ls-headline); }
.text-body, .text-base { --tracking: var(--ls-body); }   .text-callout { --tracking: var(--ls-callout); }
.text-subheadline { --tracking: var(--ls-subheadline); }   .text-footnote { --tracking: var(--ls-footnote); }
.text-caption-1, .text-xs { --tracking: var(--ls-caption-1); }   .text-caption-2 { --tracking: var(--ls-caption-2); }
.text-sm { --tracking: var(--ls-control); }
```

- A `[data-slot]` rule that sets a `font-size` from a token **MUST** set the matching `--tracking` in the same declaration block.
- A literal `letter-spacing:` appears only in token blocks.

### 2.4 Numerals and case

- **MUST:** use `font-variant-numeric: tabular-nums` on numbers that align or change: tables, progress, counts, times, the guide, stat strips. The `:where(table, time, progress, [data-tabular])` base rule does this; **SHOULD** mark other cells `data-tabular`.
- **SHOULD:** stat-tile numerals use `--font-rounded`. Safari renders SF Rounded; everywhere else the sans is the fallback.
- **MUST:** case:
  - sentence case for labels, headers, menu section labels and table heads;
  - Title Case for buttons and menu commands *(HIG: "Using title-style capitalization … start the label with a verb")*;
  - "…" on a command that opens a sheet or asks for confirmation.
- **MUST:** no `uppercase` utility. The only exceptions are the guide's **LIVE** and **NEW** badges (allow-list, §14).
- **One exception to a label's own casing:** the badges of an interactive search's rows are drawn in lower case, but the size and the score (§5.8, the owner, 2026-12-30). It is the stylesheet's (`text-transform: lowercase` on `[data-releases] [data-slot="badge"][data-fact]`), never a view's, and no other surface lowers a name.

### 2.5 Role map

Each UI role uses one style. A view **MUST** use this mapping; the theme rules on these hooks already set most of it.

| Role | Style | Weight | Colour | Hook |
| --- | --- | --- | --- | --- |
| Page title | Large Title | 700 | `--label-1` | `[data-large-title]`, the page's first `h1` |
| Item title (detail pages) | Title 1 | 700 | `--label-1` | `[data-hero] h1` |
| Item title, no logo, over art | Display | 700 | `#fff` | `h1[data-display]` |
| Page subtitle | Subheadline | 400 | `--label-2` | `[data-page-subtitle]` |
| Line under an item title (series, artist link) | Title 3 | 600 | `--tint` when a link | `[data-hero-subtitle]` **(new hook)** |
| Hero metadata line | Callout | 400 | `rgba(255,255,255,.75)` over art, else `--label-2` | `[data-meta]` |
| Page section header ("Files", "Clients", "Anime" in Hubs) | Title 2 | 700 | `--label-1` | `[data-section-header]` |
| Grouped-list header ("Library", "Plex") | Footnote | 600 | `--label-2` | `[data-group-header]` |
| Grouped-list footer, field help | Footnote | 400 | `--label-2` | `[data-group-footer]` **(new hook)**, `[data-slot="field-description"]` |
| Card title, sheet navigation title | Headline | 600 | `--label-1` | `[data-slot="card-title"]`, `[data-slot="dialog-title"]` |
| List-row title | Body | 400 | `--label-1` | `[data-slot="item-title"]`, `[data-row-title]` |
| List-row secondary | Subheadline | 400 | `--label-2` | `[data-slot="item-description"]`, `[data-row-sub]`, `[data-source-line]` |
| List-row tertiary ("·" line, speeds, sizes) | Footnote | 400 | `--label-2` | `[data-row-meta]` **(new hook)** |
| Row value (trailing) | Body | 400 | `--label-2` | `[data-row-value]` **(new hook)** |
| Release name (an interactive search's row, §7.2) | Footnote in the list, Subheadline in the table | 600 / 500 | `--label-1` | `[data-release-title]` |
| Release by-line (the author or artist: a line of its own under the name, from the row's start) | Footnote, one line, cut | 400 | `--label-2` | `[data-release-by]` |
| Release year (after the name, no brackets) | the name's size | 400 | `--label-2` | `[data-release-year]` |
| Release edition (the bracketed words of a name that are no tag) | Footnote, two lines at most | 400 | `--label-2` | `[data-release-edition]` |
| Release text line (the age first, then what no badge says, " · " between two) | Footnote, tabular figures | 400 | `--label-2` | `[data-release-text]` |
| Poster caption title | Footnote | 500 | `--label-1` | `[data-card-title]`, `[data-add-title]` |
| Poster caption meta (year) | Footnote | 400 | `--label-2` | `[data-card-meta]`, `[data-add-meta]` |
| Fact label (Information grid) | Footnote | 600 | `--label-2` | `[data-fact] dt` |
| Fact value | Subheadline | 400 | `--label-1` | `[data-fact] dd` |
| Stat value | Title 3, or Title 1 in dashboard tiles | 600 / 700 | `--label-1` | `[data-stat] dd`, `[data-tile] [data-stat-value]` |
| Stat label | Footnote | 400 | `--label-2` | `[data-stat] dt` |
| Field label, side by side | Body | 400 | `--label-1` | `[data-slot="field-label"]` in a row field |
| Field label, stacked | Subheadline | 500 | `--label-1` | `[data-slot="field-label"]` in a stacked field |
| Field value | Control | 400 | `--label-1` | `[data-slot="input"]` and friends |
| Button label | Control or Control small (by family) | 600 | by variant | `.group\/button` |
| Cancel in a sheet bar | Control | **400** | `--tint` | `[data-sheet-cancel]` |
| Segment label | Control small | 600 | `--label-1` | `[data-slot="tabs-trigger"]`, `[data-slot="toggle-group-item"]` |
| Badge | Caption 1 | 600 | by tone | `[data-slot="badge"]` |
| Menu item | Control | 400 | `--label-1` | `[data-slot$="-item"]` |
| Menu section label | Footnote | 600 | `--label-2` | `[data-slot$="-label"]` in menus |
| Table head | Footnote | 600 | `--label-2` | `[data-slot="table-head"]` |
| Table cell | Body (touch), Control (pointer) | 400 | `--label-1` | `[data-slot="table-cell"]` |
| Sidebar row | Body touch / 14 pointer | 400, 600 when current | `--label-1` | `[data-slot="sidebar-menu-button"]` |
| Sidebar section header | Caption 2 | 600 | `--label-2` | `[data-slot="sidebar-group-label"]` |
| Prose (overview, bio) | Body with `--lh-body-loose` | 400 | `--label-1` | `[data-overview]` |
| Prose a provider wrote with markup of its own (an author's biography, a book's description) | the typeset under the `typeset-docs` preset: the Prose role above at every width, 0.75em between two blocks, `strong` 600, a link in `--tint` underlined only under a pointer, a rule one `--hairline` of `--separator` | 400 | `--label-1` | `[data-overview][data-prose]`, `class="typeset typeset-docs"` (the owner, 2026-12-30) |
| Path, IDs, URLs | Footnote in `--font-mono` | 400 | `--label-1` or `--label-2` | `[data-mono]` **(new hook)** |

---

## 3. Spacing scale and grid

- **MUST:** spacing is a **4px grid**, with 2px allowed only inside controls. The allowed steps are below; **MUST** use no others for padding, margin, gap or inset.

| Token (Tailwind step) | 0.5 | 1 | 1.5 | 2 | 3 | 4 | 5 | 6 | 8 | 10 | 12 | 16 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| px | 2 | 4 | 6 | 8 | 12 | 16 | 20 | 24 | 32 | 40 | 48 | 64 |

- Values from a layout token (`p-(--page-gutter)`, `gap-(--section-gap)`) are always allowed.
- Steps like 2.5, 3.5, 7, 9 and 11 are not spacing values. (Steps such as `size-3.5` and `size-9` are allowed for dimensions in §5 and §6; this rule is about spacing only.)
- **SHOULD:** leave **12px between bezelled controls** and **24px around unbezelled elements** *(HIG Accessibility: "about 12 points of padding around elements that include a bezel … about 24 points … without a bezel")*. Inside a toolbar group, buttons share the group's bezel and sit 2px apart.

---

## 4. Layout

### 4.1 Gutters and content widths

| Token | compact | medium | regular | Notes |
| --- | --- | --- | --- | --- |
| `--page-gutter` | 16 | 24 | 32 | UIKit's minimum layout margins are 16 (compact) and 20 (regular). We go wider at desktop because the floating sidebar already insets the page by 8. |
| `--platter-pad` | 16 | 16 | 20 | Padding inside a platter and a row's inline inset |
| `--measure-prose` **(new)** | 68ch | 68ch | 68ch | Replaces the nine `max-w-[68ch]` |
| `--measure-list` | 100% | 100% | 42rem | Grouped lists that are a page's only content (Library root, Settings, a settings category) |
| `--measure-form` **(new)** | 100% | 40rem | 40rem | Inline forms (Add, expanded) |
| `--sheet-w` / `--sheet-w-lg` **(new)** | full minus 16 | 42.5rem / 52rem | 42.5rem / 52rem | Form sheets / sheets that hold a table |
| `--sidebar-width` | n/a | 300 (overlay) | 260 | Floating, inset 8 |
| `--head-gap` **(new)** | 20 | 24 | 24 | An item head's art to its title block (season, album, book, movie); the art's top is the chrome's bottom + 16 |
| `--num-col` **(new)** | 2ch | 2ch | 2ch | A leading number column's minimum width (§7.2) |

- **MUST:** no page scrolls sideways at 390px. Only a table container or a shelf scrolls, and it carries `.scroll-fade-x`.
- **Margins.** The HIG gives no margin numbers. It says to respect "system-defined safe areas, margins, and guides". The 16 and 20 above are UIKit's defaults, and our desktop 32 is a deliberate widening.
- **Safe areas** *(HIG Layout: "Respecting the safe area is essential")*.
  - **MUST:** every fixed chrome element and every full-height surface pads by `env(safe-area-inset-*)`. The tab bar sits above the home indicator, and the navigation row sits below the status bar and Dynamic Island.
  - **MUST:** content scrolls under the chrome; only controls respect the inset. Content never stops short of the bars.
- **Readable width.** The HIG has "predefined layout guides that … restrict the width of text for optimal readability" but gives no number. UIKit's readable content guide is about 672pt at the default text size. `--measure-prose` (68ch, roughly 580–620px of Body) stays inside it.
- **Hierarchy** *(HIG Layout)*:
  - "Order content by relative importance" (top and leading first);
  - "Align elements … and use indentation to convey hierarchy";
  - "Group related items" (negative space, container shapes or separators: our platters and hairlines);
  - "Use progressive disclosure" (our disclosures, shelves and "More").

### 4.2 Vertical rhythm

| Token | touch | pointer | Between |
| --- | --- | --- | --- |
| `--section-gap` | 32 (compact), 40 (medium) | 48 | One page section and the next |
| `--header-gap` | 12 | 14 | A Title 2 section header and its content |
| `--title-gap` **(new)** | 4 | 4 | Large title and subtitle |
| `--lead-gap` **(new)** | 16 | 20 | The title block (title and subtitle) and the first content |
| `--group-gap` **(new)** | 24 | 28 | One grouped-list platter and the next group header |
| `--group-header-gap` **(new)** | 6 | 6 | A group header and its platter; a platter and its footer |

- **MUST:** a page's vertical spacing uses only these tokens and the §3 steps.
- **MUST:** the title block's bottom margin is `--lead-gap` on every page. Today it varies between 12 and 28 across pages.

### 4.3 Chrome

| Element | Size | Token |
| --- | --- | --- |
| Content top row, wide shell (§4.4) | top 8; controls `--toolbar-ctl-h`: 44px touch, 40px pointer, fixed in px | `--toolbar-top`, `--toolbar-ctl-h` **(new)** |
| Narrow-shell rows | row 1 at 44 (fixed, top 8), row 2 at 44; `--chrome-top` 112, or 60 when row 2 is empty | `--chrome-top` |
| Compact navigation row | 44 + safe-area top | `--chrome-top` |
| Compact tab bar | capsule 58; items 50; glyph 24; label 10/12 600; search circle 58; left and right 16, gap 10, all in px: the root font size never changes the bar or its items (iOS) | `--tabbar-h` **(new)** = 58px |
| Tablet first row (48 to 64rem) | top 8; the sidebar and Search circles 44, the sections capsule 44 (padding 4, segments 36, padding-x 12, label 15/20), all in px; the rows under it start 60 below the safe area | `--bar-icon`, `--fs-bar-label`, `--lh-bar-label` |
| Sidebar | 260 wide, inset 8, radius 20, padding 10; rows 44 / 32; on a coarse pointer a row is at least `--bar-hit` (44px) at any text size, glyph and label centred | `--sidebar-width`, `--nav-row-h` **(new)**, `--bar-hit` |
| Section strip | a full-width segmented control (§5.6) | `[data-section-strip]` |

**Bars do not scale with text** (the designer, 2026-12-09, R3-lens-input-7; as the tab bar above, and iOS's bars). The root font size changes the large title and the content, never a bar's controls or the glyphs in them. `--toolbar-ctl-h` is stated once, in px: **44px on touch, 40px on the pointer tier** (§4.4's table). What reads it holds at any text size: the wide shell's top row and the library toolbar in it, the tablet's first row (above), a page head's trailing group under 64rem (it reads `--toolbar-ctl-h`, its glyphs `--bar-icon`, its hit region `--bar-hit`), and a sheet's bar controls (`calc(var(--toolbar-ctl-h) - 8px)`, 36 at every size). At 100% nothing moves.

- **The whole family** (the designer, 2026-12-13, R4-lens-input-6): every control in the phone's navigation row and in the wide shell's top row is sized from the bar tokens. The back circle (`[data-back]` under 48rem, `[data-root-back]`) is `--toolbar-ctl-h` square (44 touch, 40 pointer), its glyph `--bar-icon`; the tablet's and desktop's back capsule keeps its label at `--fs-bar-label`. The library's actions in the row are a bar group at every width: the group `--toolbar-ctl-h`, its menus `--bar-btn` (36px) square inside it (a menu's touch minimum widens it to 44); Select, standing alone in the row, and Add are circles of the row, `--toolbar-ctl-h` square (40 pointer, 44 touch) with `border-radius: 9999px`, Select's glyph `--toolbar-glyph-sm` (16) centred (2026-12-14, R6-grids-video-1: it stood 36 wide beside 40 and 44 circles, an oval on desktop). At 320 Select clears the back by 6. `--toolbar-gap` is 12px. Each row lays out as flex: the back `flex: none`, the title (or search) between `flex: 1 1 auto; min-width: 0`, the trailing group `flex: none`. The wide shell's search field is `flex: 0 1 var(--search-w); min-width: 160px`, and `--search-w`'s floor is 160px, so the field gives way before the trailing group moves. At 100%, 125%, 150% and 200% no two controls of the row overlap and none passes the gutter; at 100% every rect is where it was. "Download Clients" set on two lines beside its group at 150% is accepted.

- **Glyphs and paddings in px too** (the designer, 2026-12-14, R5-carried-content-B4-copies): a bar's glyph keeps px like its box. A library menu's glyph and the wide shell's back chevron are `--toolbar-glyph` (18px), the Select toggle's `--toolbar-glyph-sm` (16px) centred by px padding in its `--toolbar-ctl-h` circle (`padding: 0 calc((var(--toolbar-ctl-h) - var(--toolbar-glyph-sm)) / 2)`), prev and next's capsule pads by 2px, and the back capsule by 8px and 14px around a 4px gap. At 150% every glyph and box of the row, the library toolbar, Select and prev and next is its 100% size. An item's hero action row is content, not a bar (§5.2's regular family), and scales with the text.

- **The row at 320** (the designer, 2026-12-14, R5-lens-chaos-3, scoped by R6-carried-review-f4f-7 to the library toolbar, `#library-page > [data-toolbar]`, the one row this rule governs; a narrow split view or Slide Over): every group of that row is `flex-shrink: 0`, and the free space between the leading back and the trailing groups takes what is left. Under 21.25rem (340) `--toolbar-gap` is 8px and the glass pill's segments stand at their 44 hit with no padding or gap of their own, so at 320 Select, a `--toolbar-ctl-h` circle since R6-grids-video-1, clears the back circle by 6 and no two controls meet. From 340 nothing moves.

- **A page head at large text:** the head row (the large title and `[data-page-head-actions]` holding a `[data-toolbar-group]`) is `flex-wrap: wrap-reverse`, the group `margin-inline-start: auto; flex: none`, the title `min-width: 0` on a basis of its longest word, growing to fill. When that word and the group do not fit on one line, the group stays on top, trailing, and the title takes the whole row under it, as iOS's large title sits under the bar's items; otherwise the title wraps beside the group, as at 100%. A head of text buttons (Users) wraps under its title as before.

**Bars have no fill** *(HIG Layout: "Instead of applying a solid or semi-opaque background color beneath controls, use a scroll edge effect")*.

- **MUST:** no bar, toolbar row or navigation row gets a background, at rest or scrolled (the owner, 2026-12-01: "the background for the entire element doesn't change"). Its controls are glass, and the scroll edge is the only thing behind them.
- **The scroll edge blurs, never tints** (the designer's V4, 2026-12-01). It has two layers on the bar's `::before` and `::after`, with `background: none`:
  - **strong:** `blur(20px) saturate(1.2)`, solid to the controls' centre line (`--edge-mid`), gone by the bar's foot (`--edge-h`);
  - **soft tail:** `blur(6px)`, `--edge-tail` (1rem) longer, catching what the strong layer fades out of.
  - It comes in with the scroll over its first 24px (`animation-timeline: scroll(root block)`), never switched on; without scroll timelines it fades in on `html[data-scrolled]`.
  - On a tablet one edge spans both rows, from the window's top. Under Reduce Transparency it is a solid bar and the tail is gone.
- **What adapts is the glass:** chrome controls over content take the HIG's 35% dim, flattened into the tint so it eases (`--lg-tint-control-dim` `rgba(24,24,28,.55)`; the tablet tab bar `--lg-tint-bar-dim` `rgba(25,25,29,.64)`).
  - It applies whenever content is under the bar: the page scrolled, or a bleeding hero at rest.
  - The gold + keeps its fill. Increase Contrast adds 0.15 alpha.
  - The phone's tab bar and its search circle always take the bar dim: content is always under them.
- **The inline title is haloed, not barred:** `--bar-title-shadow`.
- **The phone tab bar's edge blurs the same way:** `blur(12px) saturate(1.2)`, no tint, solid from the screen's foot to the capsule's centre line and gone 1rem above it.
- **A hero's actions give way:** as their row's top crosses `--chrome-top` they fade out over `--dur-2` (`[data-under-chrome]`, shell.js), and come back on the way down. Glass under glass glowed through the bar.

**Art extends under the chrome** *(HIG Layout: "For full-screen background content, be sure to extend it underneath sidebars, toolbars, and tab bars")*.

- **MUST:** the item hero art runs under the floating sidebar (wide shell), the narrow-shell rows and the compact status bar.
  - The phone's banner (`[data-hero-banner]`, under 40rem) runs to the window's top edge: `margin-top: calc(-.5rem - var(--sat))`, `padding-top: var(--sat)` on a `content-box` 5:4, the art and its fade filling the padded box (`position: absolute; inset: 0`). It is `--sat` taller, so the logo, the title and the action row stay where they were; the status bar's scrim still draws over it. In a Safari tab `--sat` is 0 and nothing moves.
- **SHOULD:** where the sidebar would cover the art's subject, draw Apple's **background extension effect** *(HIG: "flip and blur the image, mirroring it beneath adjacent components")*:
  - a second copy of the hero art, `[data-hero-extension]` **(new)**, sits under the sidebar's footprint;
  - its CSS is `transform: scaleX(-1); filter: blur(24px) saturate(1.2); opacity: 0.8`;
  - it is clipped to `inset-inline-start: 0; width: calc(var(--sidebar-width) + 16px)` and masked to fade into the sharp art at its trailing edge (`mask: linear-gradient(to right, #000 70%, transparent)`).

**Section strips fill the width** (revised by the owner after round 6; this replaces the centred strip):

- **MUST:** on compact and narrow-shell widths, a section strip spans the content width, and its segments share that width equally, as Apple Music's "Apple Music | Library" segmented control does.
  - Each segment is `flex: 1 0 auto`. A segment never shrinks below its own word, and spare width is shared equally.
  - When the segments' words do not fit (the narrow-shell Library strip, with nine), the strip scrolls from its leading edge, with `.scroll-fade-x` on the cut edge and the selected segment scrolled into view.
  - **A strip never scrolls the page** (the designer, 2026-12-13, R4-carried-review-726-3): the selected segment is revealed by the strip's own `scrollLeft` only, centred where it can be and always whole, `strip.scrollLeft = clamp(0, item.offsetLeft - (strip.clientWidth - item.offsetWidth) / 2, strip.scrollWidth - strip.clientWidth)` (shell.js `revealStrip`, on every arrival and on `htmx:historyRestore`). Never `scrollIntoView`, which moved the page too, so Back lost its place on every page with a strip.
  - The large title stays leading-aligned below it.
- **MUST:** on the wide shell the strip does not appear. The sidebar carries the sections (§4.4 b).

**The phone's search** (the designer, 2026-12-08, after iOS 26's Search tab on iPhone; `html[data-search-mode]`, under 48rem). The tab bar's search circle does not open a sheet: the search field takes the tab bar's place, and the content behind stays where it was.

- **The row:** the sidebar's sheet becomes a transparent fixed row in exactly the tab bar's box: `left` and `right` `var(--tabbar-inset)` (16px, the tab bar's own, read from the one token so a root font size never moves it), `bottom: max(var(--tabbar-bottom), calc(var(--kb, 0px) + .5rem))` (22 in the installed app, 12 in a Safari tab, 8 above the keyboard), `height: var(--tabbar-h)` (58). No glass slab of its own.
  - In it, gap `--bottom-bar-gap` (8): the field, an LG regular **control** capsule in the tab bar's dim (`--lg-tint-bar-dim`), `flex: 1`, full row height, radius 9999, the `search` glyph (20) at inset 14, placeholder "Search Movies" on a kind and "Search Library" elsewhere (§4.4 e); then the close circle, 58, the `x` glyph (24), labelled "Close Search".
  - The brand row, the sections and the sidebar's foot are not shown. The tab bar is `visibility: hidden`: the field has taken its place. The scrim (`rgba(0,0,0,.45)`) dims the rest.
  - `--kb` is the keyboard's cover of the layout viewport, `max(0, innerHeight − visualViewport.height − visualViewport.offsetTop)`, set by find.js on the sheet (its one reader) and 0 without a keyboard or a `visualViewport`.
- **The scope** (`Library | Add New`, §4.4) is a full-width segmented strip 8 above the row, `--toolbar-ctl-h` tall, a glass track with the lens on the chosen segment, while the field is focused or holds text.
- **The results** stand above the row (or the scope, when it shows), in menu glass with `--menu-r`: from 8 above it up to `sat + 8`, as wide as the row, rows top-down with the best match first. The empty state's line sits in the same place. Enter with nothing highlighted opens the first match. Every other width keeps the dropdown under the field.
- **Nothing transforms the sheet:** a `translate` or an animation on it would make it the containing block of the fixed results. It fades in over `--dur-2 --ease-out` while the capsule and the circle grow from `scale: .96`; it fades out over `--dur-1`. Reduced motion: opacity only.
- **One layer:** opening the search closes any open menu, select or popover first, and an open dialog refuses it. While it is open a popup that opens outside it is closed at once, and a dialog that opens ends it.
- **It ends with its job:** Escape, the close circle, a press on the scrim, or a navigation (a result, a boosted link, Back). Focus comes home to the tab bar's search circle; the page has not moved.
- **The rules key on the sheet's own mark** (`#app-sidebar-mobile[data-search-row]`); `html[data-search-mode]` styles only the tab bar. A rule keyed on `<html>` whose subject is a `div` or an `svg` restyles every div and svg of a library grid.

**The tablet's drawer** (48 to 64rem): while the overlay sidebar is open, a clear fixed scrim under it (`z-index` 49, the container's 50) takes a press outside it. That press closes the drawer and goes no further. Escape closes it too, and focus returns to "Show the sidebar" (or to the Search circle that opened it, below).

- **It is modal** (the designer, 2026-12-13, R4-lens-input-2). The trigger carries `aria-controls="app-sidebar"` and `aria-expanded` false or true; the open panel is `role="dialog"`, `aria-modal="true"`, labelled "Sidebar". On opening, focus moves to the current page's row (`aria-current`), else the first row. Everything outside the drawer (the page body, both top rows, the tab bar) is `inert` while it is open, Tab and Shift+Tab cycle inside it, and the page behind does not scroll: the drawer's list is `overscroll-behavior: contain` and the page takes the scroll lock sheets use. All three come from modal.js's `clustarr.modal.hold(panel)` / `release(panel)`, never a second mechanism. Escape, the scrim, Ctrl+B or its own "Hide the sidebar" close it and return focus to the trigger; a row's navigation closes it and the page body takes the focus, as any navigation's. At 64rem and wider the docked sidebar inerts nothing; under 48rem there is no drawer.
- **It sits inside the safe area and moves as a sheet** (the designer, 2026-12-14, R5-lens-bottom-3, R5-lens-motion-2). The panel is `.5rem` inside the top and leading insets: the container's padding is `calc(var(--sat) + .5rem) .5rem .5rem calc(var(--sal) + .5rem)` and its width `calc(var(--sidebar-width) + var(--sal))`, collapsed at `left: calc((var(--sidebar-width) + var(--sal)) * -1)`. So a phone on its side shows it at left 70 (62 + 8) and the installed iPad app at top `sat + 8`. Its foot is `.5rem` from the screen's edge: the glass may run into the home-indicator band, as a sheet's does, while the last row (the footer's Settings) clears it by the footer's `padding-bottom: max(.5rem, var(--sab))`. It enters over `--dur-4` and leaves over `--dur-3`, both on `--ease-sheet` (§12). Reduced motion keeps the global guard.
- **The Search circle opens it with the caret in its field** (R5-shell-nav-3). The tablet top bar's Search circle opens the drawer with the focus in the drawer's search field (`[data-find-input]`), typing ready; Escape or the scrim returns the focus to that circle. "Show the sidebar" keeps the current page's row (`shell.js` `clustarr.openDrawer(focus, opener)`, which find.js calls).
- **Nothing of it rides into history** (R5-lens-input-3). It closes at once at htmx's snapshot and at a `#page-body` swap that leaves the page (capture, before library.js keeps a tab with a copy of the shell), so no restored or kept page holds an inert tab bar or a trigger saying `aria-expanded="true"`. A restore lets go of a hold whose page took no snapshot (`hx-history="false"`: the Guide, Channels, a library tab), and takes off any inert an old snapshot left on `#app-tabbar`, `#app-nav` and `#header-find` when no layer is open.
- **The docked sidebar keeps the focus** (R4-shell-nav-4): "Hide the sidebar" hands the focus to the toolbar's "Show the sidebar", and "Show the sidebar" back to "Hide the sidebar", never to `<body>`. Ctrl+B does the same only when the focus was in the sidebar or on a toggle; anywhere else it leaves the focus where it is.

**The sidebar follows the width** (the designer, 2026-12-08). A rotation, Split View or a resized window that crosses 48rem or 64rem leaves the shell exactly as a fresh load at the new width: at 64rem and over, the reader's `sidebar_state` (expanded unless `false`); from 48 to 64rem hidden, the drawer closed; under 48rem hidden, the phone's sheet closed. The change is instant, with the rotation (no slide), and it never writes `sidebar_state`. `ui/static/shell.js` watches the two media queries' `change`, not `resize`.

**Navigation** (the designer, 2026-12-08). The last press wins: a press while a page is loading replaces it, and the title, URL, page, lit tab and lens always describe the same page (`ui/static/boost.js` numbers navigations). A link is a boosted navigation from the moment it is in the document, not from its settle (the designer, 2026-12-14, R6-shell-nav-1): one a swap has just brought, pressed before htmx processes it, is readied and processed at the press, never followed by the browser as a document load. A pushed page (a link, a tab, a row) opens at its top, as a cold load does, with focus on the page body; a swap that pushes nothing (a filter, a sort, a pager) keeps its scroll, and Back and a kept library tab keep their own. **Back returns to the place** (the designer, 2026-12-14, R5-content-B1): a history entry's scroll is the entry's own, `history.state.pageScroll`, never its URL's (an Activity tab whose `?tab=` came by `replaceState` came back at 0). It is written at the press that leaves the page (pointerdown, click or Enter on a link or a form in `#page-body`, else the request that will push), never at htmx's snapshot, by which time the press may have moved the page; htmx's own `{htmx: true}` over the entry keeps it. On a Back or Forward htmx restores, from its cache or the server, it is applied before the first frame that shows the page, then again each frame while the page is too short to hold it, until it holds, 1,500 ms pass, or the reader scrolls (`shell.js` `holdScroll`). A kept library tab keeps its own (`libraryScroll`). **Nothing transient is in a snapshot or a kept tab:** the search's results close (the box's `aria-expanded` false, no options, no count) and the drawer closes before either is taken. **The progress line ends with its request:** a navigation's line ends at its xhr's `loadend` however it ends (an abort, a timeout, an error, a Back), and at a Back or Forward with no `#page-body` request on the wire. **Back and Forward are navigations too** (the designer, 2026-12-09): a pop to another page takes a number as a press does, so a press still loading when Back is pressed is dropped, its title with it, and no answer is swapped into a page body that has left the document. **Back never shows an empty page:** a page htmx has in its history comes back in the pop's own task; one it must ask the server for (every library tab) leaves the page shown exactly where it is, under the progress line, until the answer arrives, and only then is a library tab being left kept. A second Back before the answer cancels the first. What it asks for is the whole page, as the browser's own Back would (never a part a page loads into itself), so it always arrives with its own title, page body and tab bar. Every arrival (a press, Back from the cache or the server, a kept tab put back) takes the toolbar's compact title from the page as it stands, at once and with no fade: at scroll 0 it is hidden, as on a cold load. Once a navigation settles no element keeps `.htmx-request` unless its request is still in flight. A library tab owns its selection: a kept tab left in Select with three ticked comes back so, and the tab that comes next starts with none. A library page's first frame is its final position (`data-with-library` and `data-with-strip` come on `<html>` from the server). **Every geometry fact is on `<html>` before first paint** (the designer, 2026-12-13, R4-carried-content-B4-regression-1): `data-with-hero`, `-back`, `-empty-nav-row`, `-head-actions`, `-library`, `-strip`, `-search-home`, and `-bottom-bar` / `-page-bar` where the page renders a bar, are rendered by the server in the document's first bytes from the same Chrome and page markup (`views.Shell` renders the page first; `shellFacts`). The inline script re-reads them after a swap or a restore and reaches the same values (`TestShellFactsAreServerRendered`); an anime series' hero no longer moves by `--topbar-h` on a first paint taken before the script.

**Pull to refresh** (the owner, 2026-12-30: "scrolling up past the top of the page refreshes the page without pulling the background down past the top bar"; the designer's ruling of that day). The page itself never rubber-bands: `html, body { overscroll-behavior-y: none }` at every width, so the backdrop, the status-bar tint, the top bar and the tab bar stay where they are and nothing black shows above the gradient. On the touch tier (`(pointer: coarse)`), a downward drag that starts with the page at its top opens a gap under the top bar and only the content moves into it.

- **The gap is a spacer** (`[data-pull-space]`, inserted after `[data-topbar]`), never a transform: a `translate` on the page body would make it the containing block of every fixed and sticky thing in it.
- **Numbers:** 10 px of slop decides the direction (a sideways or upward start is not a pull). The gap is half the finger's travel up to 64, the arming distance, then the sheet's rubber band (0.55) towards 96, which it never passes. The spinner (24, `--label-2`, `#pull-refresh`, fixed, centred on the content column) fades in over the first 64 and turns with the pull; armed, it pulses once (`scale: 1.1`, `--dur-3 --ease-spring`; none under reduced motion).
- **Release:** short of 64 the gap closes and nothing is asked. Armed, the gap holds at 48, the spinner spins, and the page is asked for in place through `#page-refresh` (its `pull-refresh` trigger): the same redraw an action's `page-changed` makes, so the scroll, the tab, a filter and the URL stay. The spinner shows for at least 400 ms and gives up after 20 s; a failure is the usual toast, titled "Not Refreshed". There is no haptic on the web.
- **It never starts** with a sheet, dialog, menu, select, popover or the drawer open, during a navigation or the phone's search, while a list is selecting, in a field or a slider, on a horizontal scroller, on the bars, on the TV Guide (its grid scrolls itself), or on a page that holds an editor (a redraw would take what was typed).
- **Build:** `ui/static/pullrefresh.js`, after sheetdrag.js; the shell's `views.pullRefresh`. Guard: `TestTheShellRefreshesInPlaceOnAPull`.
- **The listener is passive** (2026-12-31): the root's `overscroll-behavior-y` holds the page, so a scroll that starts at the top does not wait for script. A device on which the page moves all the same gets the blocking listener for the session and the build. Guard: `TestAPullsTouchListenerIsPassiveUntilThePageMoves`.

**A tap answered from the kept copy** (the owner, 2026-12-31: "Answer taps from the kept copy"). A repeat visit to a library tab, an item's or season's page, a Settings list or the Dashboard shows the copy the worker keeps at once; the fresh answer is morphed in behind it, with no spinner, no fade, no banner and no change of scroll. Nothing is redrawn under a reader who has pressed anything, opened a sheet, menu or popup, selected, or typed. The offline banner says "kept copy" only when the fresh answer cannot be had. A new page is eligible only by a line in `KEPT_FIRST` (`ui/sw.js`) with its age bound and the reason its first paint may be old; a page with a query, a search, the Guide and anything account-bound is not.

### 4.4 The wide shell's content top row (width ≥ 64rem: landscape iPad and desktop)

The model is Apple Music on iPadOS 26 in landscape. A glass search capsule sits at the content's leading edge, aligned with the sidebar's top, with a segmented scope control beside it, all on one line.

How we adapt it, with a ruling on each question:

**(a) Search moves into the content row.**

- On a **sidebar destination** (Dashboard, a library kind, Collections, Hubs, Channels, Guide, Sources, Downloads, Transcodes, Subtitles, Markers, Unmatched, Import Lists, Settings), the row opens with a wide glass **search capsule**.
- The sidebar keeps a **"Search" row** at its top (glyph `search`; trailing `/` kbd on the pointer tier). It is not a field: it focuses the toolbar's search field, expanding it first on a child page (below).
- The sidebar no longer draws a field.
- The find lists what the page shows (2026-12-08): every item matching, monitored or not, as the grid does. An unmonitored result carries `data-unmonitored` and its art is the grid's grey (`saturate(0) brightness(.65)`). Nothing matching reads "No {noun} match “{q}”." (no "monitored"). Rotating the phone to a width that shows another search field carries the typed query into that field (not focused, results closed) and ends the phone's search mode. **The carry sets the value only** (2026-12-13, R3-carried-overlay-B5-regression-1): it dispatches no input, keyup or change, a find the typing had queued is dropped, and the field sends none until the reader types in it again (or chooses a scope); any results list of the field left closes. **Escape closes `#library-find-results` wherever the focus stands**, not only in the field.
- Results open as a **panel**-glass dropdown anchored under the capsule (§9.3): width `max(var(--search-w), 24rem)`, maximum height 60vh.

**(b) The segmented control at the right is the search scope, not section navigation.**

- **Scope:** `Library | Add New`. **Library** (the default) finds items you have, the current kind first. **Add New** searches the current kind's provider, as the Add page does, and lists hits with an "Add" capsule. This is Apple Music's "Apple Music | Library" scope, with the default first.
  - On pages that are not a library kind (Live TV, Activity, Settings), Add New searches movies and series.
  - It is one radio group and one tab stop (2026-12-13, R3-lens-input-5): the checked radio is `tabindex="0"`, the other `-1` (a roving tabindex); ←/→ (and ↑/↓) move the focus and the choice together, wrapping; Space and Enter keep the focus on the radio. A press takes the focus back to the field, so a phone's keyboard stays up.
- The scope **appears while the field is focused or has text**, sliding in from the field's trailing edge over `--dur-3 --ease-out`. It is hidden otherwise, so the row is not noisy at rest.
- **Section sub-pages are not segments here.** The sidebar lists Channels · Guide · Sources, Downloads · Transcodes · Subtitles · Markers and the library kinds. A second control for the same destinations would duplicate navigation, which Apple never does beside a visible sidebar.

**(c) Page actions go at the row's trailing edge.**

- They are the same set as today: prev/next on child pages, then Select · [Filter · Sort · …] · "+".
- The large-title row below carries only the title and subtitle.

**(d) On scroll the row is sticky.**

- `position: sticky; top: 0; padding-top: var(--toolbar-top)`. The controls are glass and the row has no fill; `#edge-top` blurs and darkens the content beneath (§9.3).
- **Destinations show no inline title.** The search capsule holds the leading edge, and the sidebar's selected row names the page. This is how Music and TV behave on macOS 26: the sidebar selection, not the toolbar, says where you are.
- **Child pages** (item, season, episode, album, book, import detail, a settings category) have no search capsule. Their row is:
  - leading: back capsule, then the inline title, which fades in when the large title passes under, as today;
  - trailing: prev/next, the page actions, and a glass **search circle**.
  - The search circle (or `/`, or the sidebar's Search row) expands into the capsule over the title, from the circle's position leftward, over `--dur-3 --ease-out`. Esc or blur collapses it.

**(e) Sizes and tokens (new):**

| Token | Touch (landscape iPad) | Pointer (desktop) | Notes |
| --- | --- | --- | --- |
| `--toolbar-top` | 8px | 8px | Equals the sidebar's inset, so the row's top edge aligns with the sidebar panel's top |
| `--toolbar-ctl-h` | 44px | 40px | Every control in the row: search capsule, scope segments track, circles, groups. On touch it is the hit minimum, so a circle is its own 44 region; a group's segments are 36 lenses inside a 44 capsule (§4.5.1, §5.10). Fixed in px since 2026-12-09: bars do not scale with text (§4.3). |
| `--search-w` | `clamp(160px, 45%, 576px)` | `clamp(160px, 40%, 512px)` | The capsule's width, as a percentage of the content row. 45% matches the reference; desktop is a little narrower, because a mouse needs less. In px (2026-12-13): at a large text size the field gives way, down to 160, before the trailing group moves (§4.3). |
| search capsule | capsule; padding 0 12 0 36; `search` glyph 16 at inset 12; placeholder Control `--vibrant-label-3`; trailing clear circle (18) when there is text; trailing `/` kbd on pointer at rest | same | LG regular **control** glass (§9.3), not a filled field |
| placeholder text | "Search Movies" on a kind; "Search Library" elsewhere | same | Title Case, no ellipsis |
| scope control | the segmented family at row height: track `--toolbar-ctl-h`, segments `--toolbar-ctl-h` − 4, padding-x 14, Control small 600 | same | LG regular **control** glass track, with the lens for the selected segment |
| `--toolbar-gap` | 12px | 12px | Between groups: capsule, scope, prev/next, actions. Within a joined group, 2. HIG's 12pt between bezelled elements (16 until the spacing round, 2026-11-28). |
| row padding-inline | `--page-gutter` | `--page-gutter` | `--page-gutter` on both sides; the trailing control ends at the page margin, over the content's trailing edge. The top stays `--toolbar-top`, aligned with the sidebar panel's top. A browser viewport has no rounded corner to be concentric with, so the row does not hug the window's edge (the 8px trailing inset of 2026-11-28 is withdrawn). |
| `--chrome-top` | `calc(var(--toolbar-top) + var(--toolbar-ctl-h) + 16px)` = 60px | 58px | Where the large title starts |

**Layout CSS:**

```css
@media (width >= 64rem) {
  [data-topbar] { position: sticky; top: 0; z-index: 30; display: flex; align-items: center; gap: var(--toolbar-gap);
                  padding: var(--toolbar-top) var(--page-gutter) 0; height: calc(var(--toolbar-top) + var(--toolbar-ctl-h)); background: none; }
  [data-topbar] [data-search-field] { flex: 0 1 var(--search-w); min-width: 160px; height: var(--toolbar-ctl-h); }
  [data-topbar] [data-search-scope] { flex: none; }
  [data-topbar] [data-search-scope]:not([data-open]) { display: none; }
  [data-topbar] [data-page-actions] { margin-inline-start: auto; display: flex; gap: var(--toolbar-gap); }
}
```

**Markup changes** **[markup]** in `layout.templ`:

- Move `#header-find` from the sidebar into `[data-topbar]` as its first child on destinations.
- Add `[data-search-scope]` (a toggle group, Library or Add New) after it, and a `[data-search-circle]` button on child pages.
- `find.js` sets `data-open` on the scope while the field has focus or text, and expands the circle on child pages.

**Compact and the narrow shell are unchanged:** the tab bar or top tab bar, a search circle opening the phone's search (§4.3, "The phone's search"), and section strips per the rule above. There the same `Library | Add New` scope is a full-width strip right above the field, under the results.

### 4.5 The bottom search-and-filter bar, grouped icon controls, and "select, then one Edit"

These are three patterns from iOS 26 Mail and Music that are **shared components** in this app. Channels adopts all three first (design spec §6.19). §4.5.6 says where they go next.

#### 4.5.1 Grouped icon controls (the page's trailing actions)

Music puts its page actions in **one glass capsule of icon-only buttons**. Mail puts a separate "…" circle beside a capsule.

- **MUST:** a page's secondary actions are icon-only buttons joined in **one** `[data-toolbar-group]` capsule.
  - It is LG regular **control** glass, at row height (`--toolbar-ctl-h`: 44 on touch, 40 on the pointer tier), padding 4px, gap 2px, a hairline separator between each pair.
  - **On touch (2026-12-08, round 2):** the capsule is 44 tall, the back circle's height; each icon segment is 44 wide (`min-width: var(--hit-min)`) with a 36 lens. With the separator the pitch is 49 (measured, phone-app, Movies: Filter, Sort, Options at x 184, 233, 282), so each segment's 44×44 region (§5.10 rule b, covering the capsule's padding) meets no neighbour's, and `elementFromPoint` 21 px each way from a segment's centre lands on it. The pointer tier keeps its values. (The designer's ruling asked for 40×40 circles at a 44 pitch; round 2's content-B1 had already built the 44-wide segments, which meet the same rule, so they stand.)
  - Each button has an `aria-label`, plus a tooltip on the pointer tier.
  - Order, from leading to trailing: create (`plus`), auxiliary views (`link`, `info`), then **Select** (`list-checks`) last, as Music puts its checklist last.
- **MUST:** "…" (`ellipsis`) is a separate circle after the group, and only when a page has more than three secondary actions.
- **MUST (2026-12-08):** one overflow action is not a menu. An item page's bar drops what renders nothing (an action the item does not take); when exactly one action is left in the overflow it stands in the group as a circle (its glyph, `aria-label`, tooltip) and no "…" is drawn; with none, no "…". Two or more keep the "…" (a book's Search then stands beside Interactive Search).
- **MUST (2026-12-08):** an item action never navigates. Every form of the bar and every hero bookmark posts through htmx into `#action-status` (`hx-sync="#action-status:drop"`, so a tap while any action runs is ignored, and `hx-disabled-elt` dims the pressed button while its own request runs); no hero form is a bare `method=post`.
- **MUST (2026-12-08, round 2):** the item bar never clips at large text. Each circle that can leave the row carries `data-overflow-rank` (the lone overflow action 1, Interactive Search 2, the bookmark 3) and a hidden twin row in the "…" (`data-overflow-twin`, which presses the circle). `ui/static/actionbar.js` watches the bar with a ResizeObserver: while the row overflows it hides the lowest-ranked circle (`data-overflowed`) and shows its twin, and it restores them in reverse when room comes back. A bar with no "…" of its own keeps a hidden one (`data-act-overflow`) for twins alone. The capsule never leaves.
  - **The last step (2026-12-09, R3-item-other-5):** if the row still overflows with every ranked circle in the "…" (a long capsule at 175% or 200%), the bar takes `data-stacked`: the prominent capsule spans the bar on its own line (`min-height: var(--hit-min)`, its label whole, wrapping if it must) and what is left, the "…" last, trails on the line below, 8 apart. It unstacks only when the single row, its circles still out, fits again; the circles then come back as before, so a rotation never oscillates. The "…" is never hidden while it holds a twin. One path for every kind's bar (movie, series, album, book, audiobook, comic, episode, issue): `actionLayout`.
- **MUST (2026-12-08, round 2):** the item's bookmark is the bar's circle, one clear-glass ring; its glyph is not wrapped in a span, and the title row draws no second bookmark. Every hero alike (2026-12-09, review 05e-3): an episode's and an issue's bookmark is the same circle (`bookmarkCircle`, which `monitorBookmark` draws), and no page hides a second one with a rule.
- **MUST:** labelled capsules ("Select", "Links") are not used for these actions any more. A label appears only on the one prominent action and on the select-mode controls (§4.5.3).
- **Glyphs:**

  | Action | Glyph | Label for `aria-label` and tooltip |
  | --- | --- | --- |
  | Select | `list-checks` | "Select" |
  | Select, pressed (a library page selecting) | `list-x`, on the same glass: no tinted fill, no dark glyph (owner, 2026-12-08) | "Select" |
  | Done (select mode) | `check` | "Done" |
  | Links | `link` | "Links" |
  | Add or create | `plus` | "Add Channels" / "Add Movie" / … |
  | Filter | `list-filter` (filled state: `list-filter` on the lens with the tint glyph) | "Filter" |
  | Edit | `square-pen` | "Edit" |
  | More | `ellipsis` | "More" |

- **An empty library tab** (its total is 0, not a filter's nothing; the designer, 2026-12-08, *HIG Empty states*): Select, Filter and Sort have nothing to act on and are disabled: `aria-disabled="true"`, the glyph in `--label-4`, no hover fill, no press light, no menu. Options stays enabled (Rescan's own state is the data's). The empty state ends with one gray capsule at `--ctl-h-lg`, "Add Comics" (the tab's plural noun), linking to the tab's Add page; it names no control the reader would have to find. The tab's first item, from its stream, enables them again.
- **The count names what the grid shows** (2026-12-14, R5-grids-other-1): the line under a tab's title counts each kind of tile it draws through `countOf`, joined by a comma, a kind at 0 left out: Books "2 authors, 9 books", Audiobooks "2 authors" (", N audiobooks" when one is not filed under its author's card). A tab of one kind reads as before ("1,295 movies"). A filtered grid's count (library.js, from the manifest's card ids, `data-nouns` on `[data-filter-count]`) follows the same rule and its title is "N of total"; each card carries `data-kind`. Books' Add reads "Add Author or Book" (every tab's Add is HIG title case, a verb and a noun, no article and no "new", for its title and aria-label alike: "Add Movie", "Add Series", "Add Anime", "Add Artist", "Add Comic", "Add Audiobook"; 2026-12-14, R6-carried-review-f4f-8), and its Find's empty state "No authors or books match" (Audiobooks': "No authors or audiobooks match").
- **A comic's, a book's and an audiobook's title takes two lines** (2026-12-14, R5-grids-other-5): in the grid and on an author page (`[data-book-tile]`, `[data-audiobook-tile]`) it wraps and clamps at 2 lines (`line-clamp: 2`), and reserves both (`min-height: 2lh`), so "Harry Potter and the Chamber of Secrets" and "... the Prisoner of Azkaban" are told apart and a row's tiles stay level (no layout shift as titles land). A movie's, a series' and an artist's keep one line.
- **Rows still to come** (the placeholder designer, 2026-12-08, *HIG Loading*): while a tab fills (`#library-page[data-filling]`), one shadcn-templ Skeleton follows the last card (`[data-grid-pending]`, `aria-hidden`, no `data-ref`, so the index and the scroll handle never count it), across every column, as tall as the rows not delivered: `(ceil(total / columns) − ceil(delivered / columns)) × row pitch`, less the one row gap it adds. The scroll extent, the scrollbar and the index are the whole tab's from the first frame after the manifest, and each chunk's rows take the space exactly (no shift). It is painted, not built: one tile of the Skeleton's Card example — the poster at its place, size and corner on `--art-fill`, a title line 62% × 12 and a year line 34% × 10 (radius 4) on `--fill-4` — repeated from the first column's edge and up from its foot (each tile the row gap, then the card; 2026-12-09), the card being the tallest of a delivered row to 1/64 px (the height a row of cards stands at), so a slice that turns its top row into cards moves no row below it on screen, one element whatever the count. It pulses as an art slot's Skeleton (the component's pulse, at most 15 runs), still under Reduce Motion. The last partial row's empty cells stay empty; it goes when the fill ends. A slice is appended after the last card and the Skeleton put back after it, never inserted before it: with any `~` rule in the sheets an insertion with a node after it restyles the whole grid in Chrome, so each slice cost more than the last (2026-12-14, R6-grids-video-2: 3,400 elements a slice at the end of Movies, now 6 at either end). A Sort or a Filter brings a page with its own manifest (the count to come is known), so it holds there too. A tab left for another while it fills pauses (`[data-fill-paused]`, nothing placed, the Skeleton as it was) and resumes from the next card when it is back.
- **A table's rows still to come** (R3-content-B2, 2026-12-13, *HIG Loading*): Channels sends the filter's first 100 rows (the page and `/livetv/channels/table`; `?offset=` for the next 100) and one stand-in row after them (`tr[data-rows-pending]`, `aria-hidden`), a shadcn-templ Skeleton as tall as the rows to come (`--rows-pending` × the pitch of the rows drawn, `--row-pitch`, set by `livetv.js` in the task that brought them). It is painted as the Library's is: one row's tile (the switch, the logo, the name and its line on `--fill-4`; a phone's list row on a phone) repeated, one element whatever the count, pulsing at most 15 runs, still under Reduce Motion. Within 1500 px of the view it asks for the next page, which takes its place with the next stand-in; the last page brings none. The count line reads the filter's total, never the rows delivered. A phone's rows skip layout off screen (`content-visibility: auto`), so their `contain-intrinsic-size` is the **content box** of a one-line row (the 2.5rem logo; the padding comes on top): a size that counted the padding made every skipped row 20 px taller than a drawn one-line row, and the rows under one rose as it was drawn (CLS 0.22 to the end of 896). The page takes no history snapshot (`hx-history="false"`); Back asks for the first page and puts the scroll back (`channelsScroll` in the entry's state). A row's ids are its own (`channel-active-<namespace>-<name>`), never a random id, so a row renders the same twice.
- **Select on a paged table** (R3-content-B2): Select All is the filter's whole set on the server, not a tick on each row: "N Selected" is the filter's total less the rows unticked after it, rows that land later come ticked, and the bulk sheet and its forms post `all=1`, the filter (one `filter` field) and `except=` (namespace/name), never an item per row. The select column's circles are `visibility: hidden` at rest (out of the tab order and the touch census) and take their place without moving a row: Select changes no geometry.
- **The guide's bands** (R3-content-B2): the first answer holds the first two bands (40 channels) with their tiles; every band below is a slot of its height in the column (`[data-guide-band]`, the column's placeholder: a logo tile and two bars per row on `--fill-4`) and one strip across the canvas (`[data-guide-strip]`, the tiles' placeholder), so the column's height is the guide's from the first frame. A band nearing the view becomes its 28 tile placeholders in the strip's place and task; its heads come with the first of its tiles asked for (`heads=1`, a `<template>` ahead of the programmes) and go, as its tiles do, when it is far. A fling shows placeholders, never a blank frame. A programme's times and its progress bar are written by `guide.js`, not sent.
- **A programme's title holds the guide's leading edge** (R4-content-B3, 2026-12-13): a programme's text (its head, sub and time) is one block, `[data-programme-text]`, `position: sticky; inset-inline-start: 0; padding-inline-start: .5rem` inside its cell, with `margin-inline-end: -100%` for room to slide; the cell clips with `overflow: clip`, never `hidden` (which would make the cell the sticky block's scroller). A programme that began off screen shows its title 8 from the guide's edge, final in the first frame, with no script; what passes the cell's end is clipped by the cell, and never a glyph at full opacity (2026-12-14, R5-carried-review-00e-10): while such a cell's text runs past its end (guide.js's placer and each scroll's frame set `[data-overrun]`, by the cell's own left and width and its text's own width), the cell fades out over its last 24 px, `mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent)`, but not while it holds the focus ring. No script pads a cell.
- **The guide is right from its first frame** (2026-12-14, R5-lens-motion-1, R5-livetv-1): no frame shows a programme time in another zone or clock, or the timeline at the guide's first hour while now is elsewhere. One placer, `clustarr.guide.place(root)` (guide.js, a head script that blocks the parse), writes the hours and every programme time in the browser's zone and 12/24-hour clock, places the now line, scrolls the timeline to now or to where Back returns, and sets `[data-guide-placed]`; until then the guide's hours and programmes are `visibility: hidden`. It runs in the same task as the parse (an inline call right after the grid), a boosted swap (that script, and `htmx:afterSwap`) and a history restore (that script, and `htmx:historyRestore`). Its left is kept in its history entry (`guideScrollLeft`, absent while the guide stands where it was put on now), so Back returns to the place, or to now.
- **A filter that leaves no channel** (R4-content-B3): no panel and no hours strip; the vendored Empty in their place, centred, `py-16`, with Add New's words: "No Results for “q”" over "Check the spelling or try a new search." (a group alone: "No Channels in “group”" over "Choose another group."), the line in Footnote `--label-2`, and under a search a gray (`VariantSecondary`) "Clear Search" capsule that empties the field and asks again, the provider and group kept. The Now button is `aria-disabled` while there is no guide. The search field takes `spellcheck="false" autocorrect="off" autocapitalize="off"`.
- **Sources on a phone** (R3-content-B2, under 40rem): Blocks and Categories are list rows, not tables: line 1 the block's numbers or the category, its status (or the block's URL) trailing; line 2 a `--label-2` footnote, "Base 10 · 24 channels · Device" (a block: "24 channels · Device · Owner"). Tablet and desktop keep the tables.

#### 4.5.2 The bottom bar (compact and narrow-shell widths)

Mail's bottom bar is three separate glass pieces at one height:

```
[ filter ◯ ]  [ 🔍 Search Channels                 ⓧ ]  [ edit ◯ / Edit 12 Channels ]
```

| Token **(new)** | Value | Notes |
| --- | --- | --- |
| `--bottom-bar-h` | 48px | All three pieces. At least 44 *(HIG)*; Mail's bar measures about 48pt. |
| `--bottom-bar-gap` | 8px | Between pieces |
| `--bottom-bar-bottom` | `calc(var(--tabbar-bottom) + var(--tabbar-h) + var(--bottom-bar-gap))`; from 48rem `max(1rem, var(--sab))` | Where the bar stands from the window's foot. `[data-bottom-bar]`'s `bottom` and `--foot-clear` (§4.6) both read it, never a copy of its arithmetic (2026-12-14, R5-carried-review-00e-5). |
| `--bottom-bar-inset` | `var(--page-gutter)` | Left and right |
| piece glyph | 20 (circles), 18 (search) | Touch regular family |
| search placeholder | "Search Channels" (the page's noun) | Control 400, `--vibrant-label-3` |

| Hook **(new)** | Element | Material |
| --- | --- | --- |
| `[data-bottom-bar]` | The fixed container (no fill of its own) | none |
| `[data-bottom-filter]` | Filter circle | LG regular control; with filters on, the lens fill and a tint glyph |
| `[data-filter-count]` | Badge on the filter circle: 18px capsule, min-width 18, Caption 2 700 tabular, `--tint` with `--on-tint`, top −2 / trailing −2, `box-shadow: 0 0 0 1.5px rgba(0,0,0,.45)` | n/a |
| `[data-bottom-search]` | Search capsule, `flex: 1 1 auto`; `search` glyph at inset 14; text inset 40; trailing clear circle (18) with text | LG regular control |
| `[data-bottom-edit]` | Trailing control (select mode only, §4.5.3) | LG tinted when enabled |

**Placement:**

- **Compact width, with the tab bar.** The bar is the tab bar's **bottom accessory** (iOS 26's pattern for Music's mini-player): it floats above the tab bar.
  - `bottom: var(--bottom-bar-bottom)`: `--tabbar-bottom + --tabbar-h + --bottom-bar-gap`, 8 above the tab bar.
  - While the bar is present, the tab bar's own search circle is hidden: `body:has([data-bottom-bar]) [data-tabbar-search] { display: none }`. The capsule then spans the width, and the page's bar is that page's search.
  - **SHOULD**, iOS 26 tab-bar minimise: on scrolling down more than 40px, the tab bar shrinks to a 48px circle holding the selected tab's glyph at the leading edge, and the bottom bar slides down into the tab bar's row, to the circle's right. On scrolling up, both return (`html[data-tabbar-min]`, toggled by `shell.js`, transitions `--dur-3 --ease-sheet`).
- **Narrow shell (no bottom tab bar).** The bar floats at `bottom: var(--bottom-bar-bottom)`, `max(1rem, var(--sab))` there, centred, `width: min(40rem, 100% - 2 * var(--page-gutter))`.
- **Wide shell (≥ 64rem): no bottom bar.** The filter circle and search capsule stand in the content top row (§4.4): `[filter ◯][Search Channels capsule]` at the leading edge.
  - **Placed by the theme, final in the first frame** (2026-12-14, R5-carried-review-00e-11): the form stays where the page draws it (`[data-page-search-home]`), and a rule keyed on the width tier fixes it across the content column at the row's top (`top: calc(var(--sat) + var(--toolbar-top))`, `left: var(--search-x)`, the docked sidebar's width while it is open), padded by `--page-gutter`, pressable only on its bar, which is `--search-w` of the row. No script moves it (livetv.js moved it into the toolbar's slot at DOMContentLoaded, so a desktop's first frames drew it at the foot). The global capsule hides while the page has its own (`html[data-with-search-home]`).
  - **The reopen circle leads (2026-12-14, R5-livetv-3):** with the docked sidebar hidden, "Show the sidebar" stands first in the row's flow at the page margin, and the search capsule, the global one or a page's own bar, starts after it and `--toolbar-gap` (`--search-lead: calc(var(--toolbar-ctl-h) + var(--toolbar-gap))`, set on the inset by the sidebar's state, sibling selectors, no `:has()`), its width the row's share of what is left. They never overlap (on Channels the two overlapped by 16, the bar being 45% of the slot, not of the row).
  - On a page that has a bottom bar, the top row's capsule searches **that page** ("Search Channels") with no scope. This is Mail on macOS: the toolbar's field searches the current view.
- **Content clearance.** A page with the bar pads its scroll content by `calc(var(--bottom-bar-h) + var(--bottom-bar-gap) + <the tab bar and safe area below it> + 16px)`.
- `#edge-bottom` grows to cover the bar and the tab bar together.

**Filter states:**

- **No filter:** a plain glass circle.
- **One or more filters:** the circle takes the lens fill and a tint glyph, with the count badge.
- **The page subtitle** reads "Showing 37 of 1,819 · No Guide · acme-tv" (`[data-filter-summary]`), with a trailing plain tint "Clear" (`[data-filter-clear]`). This is the "Filtered by …" line Mail shows, placed where it is read rather than squeezed into the bar.

**The Filter sheet** (`#channels-filter-sheet`, under 64rem) or **popover** (`[data-filter-panel]`, from 64rem):

- **Under 64rem: the Filter sheet**, a `views.Sheet` (`SheetDetails`, `FormDialogSm`, `#channels-filter-sheet`; 2026-12-08, R3-overlay-B5): an empty leading slot, "Filter" centred, **Done** trailing in tint 600, no Cancel. Filters apply live as they change. Its frame is every sheet's by construction (§4.5.4, Frame): the phone's sheet under 40rem, at its content's height; the centred form-sheet card from 40 to 64rem (which enters with the dialog's own fade and 95% zoom over 100 ms); the landscape card on a short landscape screen; with the grabber, the scrim, the scroll lock, the focus trap, Escape, Back and the focus home from the dialog. A press on the scrim, Done, Escape or Back closes it; the focus goes back to the circle.
- **The address follows at the close (2026-12-13, R3-overlay-B5; every sheet's rule since R4-overlay-B1, modal.js):** while the sheet is up its changes add no history entry: htmx's push takes the sheet's own entry over, keeping its mark, so the URL shows the filters and Back still closes the sheet. Once the sheet's entry has popped, by any close (Back, Done, Escape, the scrim), its address is pushed once as a page entry, so the next Back returns to the list as it was before the sheet. A Reset back to where it began pushes nothing (an empty filter is no filter). The popover pushes each change, as the search does. livetv.js keeps no history code of its own.
- **From 64rem: a panel-glass popover** 320 wide, anchored under the filter circle, with the same content, a "Filter" title and no Done. A press outside closes it and acts, as a transient macOS popover does (no catcher layer).
- **One set of fields:** the groups (`[data-filter-fields]`) are rendered once, in the popover; `ui/static/livetv.js` moves them into the sheet's body under 64rem and back from it, as it moves the search form, so no id exists twice. Each field names its form (`form="channels-filter"`), so it posts with the search from either place, and a change in the sheet, which the dialog portals out of the form, is the form's change. The circle's `aria-controls` names whichever holds them.
- Contents are grouped lists (§7.1). Each page defines its sections; the order is:
  1. a segmented "Show" control;
  2. pop-up rows;
  3. **checkmark rows** for independent toggles (Apple's idiom for a multiple selection in a list, with the tint `check` glyph trailing);
  4. a last group with one centred plain-tint row, "Reset Filters", a row's height (`--row-min`, 44 on touch), shown only when something is set. It clears every field in place: the popover or the sheet stays up, and the list refilters once.
- **MUST NOT** use switches for filters: a switch is a setting, a checkmark is a selection *(HIG Toggles)*.

#### 4.5.3 Select, then one Edit

- **Escape is Done** (R3-content-B3, 2026-12-13): with no overlay open it clears the ticks and leaves select mode (`aria-pressed="false"`), with something ticked or nothing, and focus returns to the Select toggle, never `<body>`, whenever focus was in the page, on the page body or on `<body>` (2026-12-13, R4-lens-input-9: both the keyboard's path and the mouse's, which left focus on `#page-body`). A focused card's title tooltip is no overlay: library.js hears Escape in the capture phase, because the tooltip's dismissal stops it on the card's link. With a menu, sheet, dialog, popover or listbox open it closes only that. The test for an open overlay is library.js's (`[data-slot$="dialog-content"][data-open]`, `[data-slot="sheet-content"][data-open]`, `[data-slot$="menu-content"][data-open]`, `[data-slot="menubar-content"][data-open]`, `[data-slot="popover-content"][data-open]`, `[data-slot="select-content"][data-open]`), never a bare `[role=dialog]:not([hidden])`, which the always-present sidebar sheet matches. On a settings list, Select moves the focus to Done, which stands where the toggle was.
- **Entering select mode:**
  - the Select icon in the top group; or
  - on the pointer tier, Cmd- or Ctrl-click or Shift-click on a row (macOS multiple selection).
- **In select mode:**
  - the page carries `[data-selecting]`;
  - selection circles come in at each row's leading edge (§5.5), and **Select and Done change no row's geometry** (2026-12-08, R2-content-B3: a select column opening over Channels' 750 rows laid out 4,560 objects a toggle). On a table (48rem and up) the circle stands in the leading control's cell, over the row's switch, absolutely placed: the switch fades off it over `--dur-2 --ease-out` and back over it on Done, the circle going when the switch is back. In a list row (under 48rem) the circle comes in at `inset-inline-start: var(--platter-pad)`, fading over `--dur-2` and sliding from `-var(--select-slide)` over `--dur-3`, while the row's leading content slides over by `--select-slide` (the circle plus the row gap) by transform, into the room the faded trailing switch leaves; the name keeps its ellipsis in its own box. Only the rows on screen take the transition (a transition restyles its element every frame); under reduced motion everything changes at once;
  - what select mode restyles is a plain wrapper of its own per row (`[data-select-circle]`, `[data-active-switch]`, `[data-select-slide]`), never a component's root (which sets custom properties, so its subtree restyles with it) and never an inherited property such as `pointer-events` or `visibility` on 750 rows; a wrapper that fades is a stacking context at rest too, and one that slides carries `translate: 0 0` at rest, so neither lays anything out; a phone's channel rows are `content-visibility: auto`, so rows off screen restyle when they come into view;
  - row accessories (switches, chevrons) hide by `visibility` on the cell or opacity, never by a `[data-selecting]` rule ending in `*`, a bare `th`/`td`, or a `:has()` (2026-12-08: those restyled all 39k nodes of Channels for 2 s); a scope-level custom property (`--select-pass`, `--select-rest`) carries the state to descendants instead;
  - tapping a row toggles it, **anywhere on the row** (Photos; 2026-12-08, R2-content-B3): the toggle is on the press's pointerup, so a press that becomes a scroll toggles nothing; the row's links are inert (`[data-select-scope] [data-row-ref] a { pointer-events: var(--select-pass) }`, and a list row's own link carries `data-row-link`, `data-row-open` or `data-card-link`, which `[data-select-scope] :is([data-row-open], [data-card-link], [data-row-link])` reaches the same way, so a tap on a collection's title toggles its row; never a `[data-selecting]` rule whose subject is an `<a>`, a data-slot or a role); the pressed fill is the row's `data-pressed`, from pointerdown to pointerup, pointercancel, the pointer leaving the row or a scroll starting, and a table row's `:hover` fill is the pointer tier's only (on touch it stuck after the tap); Space and Enter on whatever has focus in the row toggle it. Leaving Select unchecks only the checked circles, and Select All sets the circles without an event per circle, the ones near the screen in the same frame and the rest 60 a frame.
  - **a selecting table shows Select All** (2026-12-13, R4-content-B5, R4-carried-item-video-8): its toolbar group (`[data-select-bar]`, `views.dataTable` and `dataTableHeaded`) shows a "Select All" glass text capsule (`data-glass="capsule"`, Control 600, `--toolbar-ctl-h` tall) right before Done while it selects, reading "Deselect All" once every row is ticked; every rowselect table has it (a season's episodes, Manage Albums, Manage Books, a comic's issues). The head holds no mark. Escape is Done.
  - **a selecting library grid is a set of checkboxes** (2026-12-13, R3-lens-input-4): every card's link is `role="checkbox"` with `aria-checked` while the page selects (the mark stays `aria-hidden`; the link names the card), and plain links again on Done; Space on a focused card toggles it without scrolling the page, Enter as its click does. Written only on change (library.js `checkLink`), so the toggle's cost is the select mode's own.
  - **the toggle restyles only what is on screen** (2026-12-14, R5-grids-video-2): no `:has()` argument anywhere names `role` or `aria-checked` (Chrome re-checks every `:has()` subject above an element whose named attribute changes: the card links' 1,296 writes restyled every card, 2,712 elements; `TestNoHasArgumentNamesRoleOrAriaChecked`), no rule's subject is the card itself under `[data-selecting]` or a `:has()` on the card for the mode, and the inert link is `[data-library-grid] [data-card-link][role="checkbox"] { pointer-events: none }`, keyed on the link's own attribute, so only the links restyle and content-visibility skips the ones off screen. Met since 2026-12-14 (R6-carried-review-f4f-3): no rule whose subject is `<html>` is keyed on the bar facts (any change to the root's own computed style restyled the whole document, 4,386 elements on desktop Movies); a toggle restyles at most 550 on desktop Movies, 277 on phone-app, and a season table's first tick 139 (`TestSelectNeverRestylesTheRoot`).
  - **one Tab stop per card** (2026-12-14, R5-carried-content-B1-copies): the hover bar's buttons are `tabindex="-1"`; the keyboard reaches the same actions in the card's context menu, which Shift+F10 or the ContextMenu key opens on a focused card with its first item focused (library.js), Escape returning focus to the card.
- **The library's selection bar is an html fact** (`html[data-with-bulk-bar]`, library.js, while the page shown selects), and so is a table's (`html[data-with-selection-bar]`, rowselect.js, while the page shown has its bar up; cleared on Done, Escape, a page body going out, and read again from the rows after a history restore). Both bars stand on `--bulk-bar-h` (52) and `--bulk-bar-bottom`, and a phone's toasts stand 12 above them (§4.6). **Move** (TV and Anime) answers once: its sheet's verb reads "Moving…" and is `aria-busy` and disabled while the post is on its way (`SubmitBusy`, `hx-disabled-elt` on the verb), and a second submit is dropped (`hx-sync="this:drop"`), so a double tap posts one move (2026-12-13, R3-carried-overlay-B3-copies).
- **A phone's poster size is a column count** (2026-12-13, R3-grids-other-2, after Photos on iPhone): under 40rem Small, Medium and Large are 4, 3 and 2 columns (`data-cols` on the size, `--library-cols` on `<html>`, `grid-template-columns: repeat(var(--library-cols, 3), minmax(0, 1fr))`); from 40rem the size is the column width again (120, 160, 220). A change raises `clustarr:grid-layout`, so the A-Z handle counts its columns again and the rows still to come stand at the new pitch.
- **Hubs' reorder (Edit; 2026-12-08, R2-content-B3):** a row dragged by its handle lifts (`tr[data-dragging]`: the opaque `--platter-solid` fill, the surface iOS gives a lifted cell, `--shadow-3`, `scale: 1.02`, over the rows it passes; 2026-12-13, R4-collections-users-1: on the translucent `--card` the row it crossed printed through it) and the rows it passes slide out of its way by exactly one row pitch, the lifted row's height, by transform over `--dur-3 --ease-spring` (`[data-slot="table-body"][data-reordering] > [data-slot="table-row"]`), so the empty slot is where it would land, never left at its origin; held within 64px of the top or bottom chrome the page scrolls under it, faster the deeper; at the drop the DOM is reordered once and every row settles from where it was drawn (FLIP). A refused move (4xx, or no answer) slides the row back to its slot and says why in one toast; the handle is `data-feedback="none"`, so the shell's own request toast stays quiet. Under reduced motion nothing scales or slides: the rows it passes keep their places while it is held, and at the drop every row takes its place at once.
- **The top group becomes** `[Select All]` (a glass text capsule, Control 600, toggling to "Deselect All") and `[✓ Done]` (a glass circle, `check`, `aria-label="Done"`). Done, or Esc, leaves select mode and clears the selection.
- **The bottom bar becomes** `[N Selected]` (a non-interactive glass label capsule, Headline, centred, `aria-live="polite"`) and `[Edit]`. The filter circle and search capsule morph away over `--dur-3`. The selection must not change under a live filter.
- **The library's selection bar (`[data-bulk-bar]`; 2026-12-08, round 2, R1-grids-video-2, after Photos on iOS 26)** holds every action at every width and never scrolls: 52 tall, each control a 44 circle 4 inside the bar (so its corners are concentric with the bar's), the row joined (gap 0), so each control's own 44 is its hit region.
  - **Under 30rem** it spans the row (`width: calc(100% - 2rem)`, padding 4) and shows three things: a leading `…` circle (`ellipsis`, `aria-label="More"`, `data-bulk-more`; **always enabled**, 2026-12-09: Select All is in it, and Photos keeps Select All a tap away with nothing selected), "N Selected" centred (Headline, `aria-live="polite"`; one phrase at every width, "0 Selected", "1 Selected", the same shape as a table's selection bar, 2026-12-14, R5-grids-other-4), and a trailing Delete (`trash-2` in `--red-text`, the confirm of §4.5.4). The `…` opens the vendored dropdown menu (§5.9, 250 wide, above the bar) with every action but Delete, in order: Select All, Monitor, Unmonitor, Search, Refresh & Scan, and on TV and Anime Move… (which opens the Move sheet, `data-open-dialog`). Each action row submits a hidden form of its own (`#library-bulk-<action>`, `data-bulk-form`, named by the row's `data-submit-form`), so one press is one POST carrying the selection. With nothing selected the action rows (every row but Select All, `data-bulk-action`) are disabled as the menu component draws a disabled item (`aria-disabled="true"`, `data-disabled`, 50%), and Select All is live.
  - **From 30rem** the `…` goes and the icon row shows beside Delete: Monitor, Unmonitor, Search, Refresh & Scan, Select All, Move (TV and Anime), each 44×44; from 64rem each is a 44-tall capsule with its word. An icon's name is its `aria-label`; the word is hidden, not visually hidden, under 64rem, so no 1 px label box overflows.
  - **Its place and tokens (2026-12-13, R4-overlay-B2, R4-grids-other-1, R4-carried-review-726-12):** 52 tall (`--bulk-bar-h: 52px`, px as a bar keeps its geometry at any text size) at `bottom: --bulk-bar-bottom`: under 48rem `--tabbar-bottom + --tabbar-h + --bottom-bar-gap`, 8 above the tab bar (88 off the foot in the installed app, 78 in a tab), from 48rem 1.5rem; no `env()` of its own. It stands over the content column: from 64rem with the sidebar docked and expanded (`[data-slot=sidebar][data-state=expanded] ~ [data-slot=sidebar-inset] [data-bulk-bar]`, sibling selectors, no `:has()`) it is centred on the column (`left: calc(--sidebar-width + (100% - --sidebar-width) / 2)`) and no wider than the column less 1rem each side; collapsed, or under 64rem, centred on the window. Beside the expanded sidebar under 75rem the column cannot hold the words, so the row stays the 44 circles there. Those rules key on the bar's own hooks (`[data-bulk-bar] :is([data-bulk-action], [data-action="select-all"])`), never a vendored size class such as `.h-8`, and the bar's markup carries no `bottom-*` or height literal of its own (2026-12-14, R5-carried-review-00e-6). Anything that clears the bar composes the same two tokens (the toast's lift, §4.6; the A-Z bar's lift, §4.5.8), never a copy of its arithmetic.
- **Wide shell:** the top row's filter and search dim to 45% and become inert. The trailing group becomes `[Select All] [Edit] [✓ Done]`.
- **The Edit control's states** (`[data-bottom-edit]`, `[data-selection-edit]`):

  | Selected | Appearance | Opens |
  | --- | --- | --- |
  | 0 | Capsule "Edit", `--fill-3`, 45% opacity, `aria-disabled="true"` | n/a |
  | 1 | Capsule "Edit", LG **tinted** (gold) | That item's edit sheet |
  | N ≥ 2 | Capsule "Edit N Channels" (the page's plural noun, tabular N), LG tinted | The bulk-edit sheet |

  The capsule is `--bottom-bar-h` tall on touch and `--toolbar-ctl-h` on the wide shell, with padding-x `--ctl-px`. Its label and width change over `--dur-2`.
- **Outside select mode** there is no Edit control. Tapping a row opens its edit sheet directly, as Mail opens a message.
- **Row actions:**
  - **MUST NOT** draw "…" on rows.
  - **SHOULD** offer the row's actions as a **context menu**: long-press on touch, secondary click on pointer. It uses the menu of §5.9, with the destructive item last. This is Apple's replacement for per-row overflow buttons.

#### 4.5.4 Sheets: one frame for every sheet

The designer's component round (2026-11-28) found two sheet systems: the settings forms' iOS bar, and 21 stock dialogs with a left-aligned title, a footer and an X. Every sheet is now **`views.Sheet`** (`ui/views/modal.templ`); `FormDialog` is a Sheet in the modal region. **MUST:** no view draws a sheet with `dialog.Header`, `dialog.Footer` or the stock X.

- **Frame:** sheet glass, radius 28; the phone's bottom sheet is no glass (below). The hook is `data-form-dialog={size}` (sm 32rem, md 42.5rem, lg 52rem, xl 72rem for a sheet holding a results table) plus `data-sheet={kind}`.
  - **The phone's sheet** (under 40rem, every `dialog-content`, form or not, and the pending frame; 2026-12-30, the owner: "our bottom screen popup modals in mobile view could be stylized more simply to better match Apple's native apps ... the highlighted border is unnecessary since it's at the edge of the screen"): attached to the screen's left, right and bottom edges (`left/right/bottom: 0`), top corners 34 (`--radius-3xl`), foot corners square, covering the tab bar. Its material is the opaque `--platter-solid` (#1c1c1e): no sheen, no blur, no rim, no shadow, and no hairline on its top edge, which the scrim's step alone marks (measured 1.17:1 against a dark page, as a native sheet on black; under `prefers-contrast: more` it takes `inset 0 --hairline 0 --separator`). Inside it `--platter` is `--platter-solid-2` (#2c2c2e), so a group reads one step up; the header and footer bars are the sheet's own fill and the header keeps its lower hairline. The grabber is unchanged. Its fill is drawn 256 below its foot (`--sheet-fill`, four copies of its box by `box-shadow`, each 64 lower), so the drag's rubber band (Dragging, below) lifts it over its own colour and never over the page: a sheet half the screen tall rises 224 under a finger that crosses the whole screen. The home indicator draws over it; only its content clears it, by padding: the body's when it is last `max(1rem, --sab)`, the footer's `max(.75rem, --sab)`, a plain dialog's own `max(1rem, --sab)`. Least contrast inside it, measured: 4.62:1 (the indexer's badge and a score of nothing or less), 5.29 the format's, 5.52 secondary text on a group.
    - Until 2026-12-30 it floated 8 from three edges in the sheet glass with its foot corners concentric with the display (`--sheet-foot-r`, retired), the owner's frame of 2026-12-08 ("selects that come from below ... properly frame the bottom of the screen"). The glass, the rim and the inset went together: an inset frame with no rim reads as a card that missed its edge. The short landscape card, the centred card from 40rem and every alert are as they were.
  - **Height:** as tall as its content, at every size, up to the large detent: `max-height: calc(100dvh - --sheet-top)`, `--sheet-top` = `--sat + .875rem` (76 in the app, 14 in a tab). A long form scrolls inside its body. Never forced to the full height.
  - **The foot hides under it:** while `html[data-with-dialog]` the tab bar, the bottom bar, the bulk bar and the selection bar are `visibility: hidden`; the scrim dims the rest. They hide at the open's first frame and come back only after the sheet has gone (2026-12-14, R6-lens-bottom-1): from the moment a sheet (never an alert) loses `data-open` until its `dialog-close`, or 600 ms at most, modal.js holds `html[data-with-leaving-sheet]`, and the same rule keeps them hidden, so nothing stands over a sheet on its way down. It is no layer fact: `--foot-clear` and the toasts do not read it.
  - **A short landscape phone** (`max-height: 32rem` and `min-width: 640px`): a centred floating card, never a full-height slab: 8 off the foot, no higher than 8 off the top, as wide as its size allows inside the side insets (`100% - sal - sar - 1rem`), radius 28 all round, its bar's padding .5rem and subtitle one line, its last row padded `max(.75rem, --sab)`.
  - **Other bottom surfaces are Sheets under their sheet widths** (2026-12-08, R3-overlay-B5): built by construction, never by imitation. A surface that is a sheet at some widths is a `views.Sheet` there, and takes the frame, the grabber, the bar, the scrim, the scroll lock, the focus trap, Escape, its history entry and the focus home from what every sheet has; no stylesheet draws a sheet frame of its own. Live TV's two: the **Filter** sheet under 64rem (§4.5.2) and the **Add Channels** sheet under 48rem (`SheetDetails`, `FormDialogMd`, `#channels-inspector-sheet`, Done trailing), which holds `#playlist-pane` while it is open (livetv.js moves the pane from the aside into its body and back at its close). Add Channels stands at the large detent from its first frame (2026-12-14, R5-livetv-4; as "Its frame holds" below): a fixed height, `calc(100dvh - --sheet-top - .5rem)` under 40rem (top 76 in the app, 14 in a tab), `min(40rem, 100dvh - 4rem)` from 40 to 48rem, `calc(100dvh - 1rem)` in the landscape card; its skeleton and then its 1,911 rows fill the body and scroll inside it, so nothing moves when the list lands (`[data-inspector-sheet]`, input.css). The Filter sheet stands at its content height up to the large detent. A phone on its side (`max-height: 32rem` and `min-width: 640px`) gets the landscape card for both. (Add New's hit sheet is one too.) From 48rem to 1800px the inspector is Apple's non-modal trailing panel, not a sheet: the page scrolls and the table stays live beside it; it stands inside the safe frame, 8 below the top row that holds the `+` so it never covers its toggle (`top: calc(--sat + --topbar-h + .5rem)` at the least, and 8 below the `+` wherever it stands, by anchor positioning: below 64rem the `+` is in the page head, `right: max(.5rem, sar)`, `bottom: max(.5rem, --sab)`), its Done the tint 600 word on a 44×44 box of its own, which returns the focus to the `+` that opened it; from 1800px it stands beside the table. A page swap clears its fact (`html[data-inspector-open]`).
- **Presenting (2026-12-08; every region and verb since R3-overlay-B2):** the opener dims in the tap's frame; a sheet whose answer takes over 150 ms presents its frame with a spinner, and the answer fills it in place. Every request into a sheet region (`#modal`, `#epg-picker`, `#settings-picker`, `#guide-dialog`, an item page's `#<kind>-modal`), by any verb, from an element not inside an open layer presents: `a[data-modal-open]`, a long choice's pop-up row, an item's Interactive Search (a POST) from its circle or from a row menu's "Interactive Search…". A GET from inside a sheet (a picker's row) presents too; a save posted from inside an open sheet does not, its verb is busy instead. **One busy look:** every visible face of the opener is `aria-busy` and `data-opening` in the tap's own task, and `[data-opening]` is 45% and deaf; nothing else dims an opener (no `.htmx-request` rule of its own). **Deaf means it swallows a press (2026-12-14, R5-overlay-B1):** a pointerdown, mousedown or click inside a `[data-opening]` element ends in modal.js (window, capture), so it reaches neither htmx, nor the stretched row link drawn beneath it, nor a vendored dismissal; the face keeps its pointer events (it was `pointer-events: none`, and a double-click's second click fell through to the row and opened Edit Channel). The Delete alert's busy "…" is the same face. A face is never an element drawn at opacity 0 (a row's stretched hit anchor: a settings row's full-size "Edit") or not drawn at this width (a season row's own Interactive Search on a phone, pressed through the row's menu): its closest visible row (`[data-slot=item]`, a settings list's `[data-slot=card]`, `tr`, `[data-row-ref]`) takes the mark instead, and the frame's title is then the opener's `data-sheet-title`, else the row's own title, never the hidden anchor's words (R4-lens-bottom-2). An opener transparent by design but drawn at opacity 1, so that its focus ring shows (Channels' stretched Edit Channel link), says so with `data-opening-face="row"`: its row takes the mark, the link neither. Past 150 ms `views.SheetPending` presents: this width's frame over the scrim, the bar with Cancel and a title (the opener's `data-sheet-title`, else its `aria-label` or text with a trailing "…" trimmed: "Interactive Search"), and the vendored spinner (24, `--label-2`) in a 10rem body, entering as a sheet does there (from `@starting-style`, the off state of §12, since it is no dialog of the runtime's). **The frame is a presented layer with a history entry** (`{modal: "sheet"}`, R3-settings-1): Back is its Cancel and leaves the page as it was; the sheet that lands takes the frame's entry over with no second push (an addressable route's `#modal=` entry replaces it); Cancel or Escape pops the entry first; Forward onto it reopens nothing. The answer lands with no second slide (`data-instant`), and the focus the frame held goes straight to the sheet, never to `<body>` between them; when it stands at another height its bar starts where the frame's stood and glides to its own detent over `--dur-3` (`sheet-detent`; none under reduced motion). Cancel, Escape, Back or a press on its scrim aborts the request itself (its XHR, wherever its `hx-sync` keeps it) and gives the focus back to the opener, or, when the opener is not drawn at this width, to the control pressed for it (a row menu's row). A second press while one is on its way replaces it, and a press while a sheet is leaving opens once it has gone: an open is never dropped, unless it was asked from inside the sheet that is leaving. The replacing press's opener is the record's from then on: its faces dim, and the sheet that lands goes home to it (tile A, then tile B: B). **One press, one open, one entry (2026-12-14, R5-overlay-B1):** the same opener asked again while its request is on its way or its sheet is up is the first open, folded into it, never a second request or a second history entry; and the second press of a double-click or a double tap is never a dismissal attempt on a scrim that rose under it. **A double press keeps its opener (2026-12-14, R6-overlay-B2):** a press on no control within 500 ms of the last one replaces nothing and takes no focus, and a second press on the spot of a menu row's, once the menu has closed, is that press again, swallowed whole (on a phone it had opened the link under the row); so Edit…, Delete… or Images… double-clicked goes home to its "…" trigger. **The pending frame is modal from its first frame (2026-12-14, R6-livetv-1):** it holds the page's scroll lock while it stands, and lets it go as it leaves (the sheet that lands has taken its own); the page no longer scrolls behind the spinner.
- **Bar** (`[data-sheet-bar]`): a three-column grid, `minmax(max-content, 1fr) minmax(0, max-content) minmax(max-content, 1fr)`: the two ends equal while there is room (the title centred), each its words' width when there is not, the title the rest.
  - The title is Headline 600, centred, and the **short name** ("Edit Movie", "Interactive Search", "Kassa"). **MUST NOT** chain context with " - ".
  - **One line; as many as its words need at large text (R4-settings-3):** when the title's box is narrower than its words (125% and 150% text on a phone), it wraps to as many balanced lines as its words need (`text-wrap: balance`, `overflow-wrap: normal`, never broken inside a word, no clamp) and the bar grows, Cancel and the verb centred on the block. It never ellipsises a sheet's name. The bar's insets do not grow with the text: they are tokens in px (2026-12-13, R4-carried-review-726-12): the header's side padding `--sheet-bar-px` (12), the ends' `--sheet-bar-end-px` (14, at every tier), the gap `--sheet-bar-gap` (8), so at 100% the bar is as it was (44 on a phone).
  - The context goes in the subtitle under it, centred, Footnote `--label-2`, at most 2 lines ("Andor · 1x01 · Aired Feb 18, 2022"); `sheetLine` joins its parts with " · ".
  - **A settings Edit sheet's subtitle is its record's own name** ("amenzb", R5-settings-6), as every item's Edit sheet reads; a built-in record's is "Built-in Quality Profile"; an Add sheet's is its kind's help. The title stays "Edit Indexer".
  - **MUST:** a sentence that states a rule ("Built-in profiles cannot be edited.", "The path and kind cannot change once created.") is not the subtitle: it is the first group's footer (`[data-section-footer]`, Footnote `--label-2`, never clamped; round 2), after the platter (§7.3).
- **Kinds:**

| Kind | Leading | Trailing | Body |
| --- | --- | --- | --- |
| Edit (`SheetEdit`) | Cancel: tint, 400 | the verb (Save, Apply, Move) as the prominent capsule, no glyph | groups; a delete is the last row, centred and red, confirmed by the alert |
| Details (`SheetDetails`) | empty | Done: tint text, 600, no capsule | groups or a table platter; tabs are a full-width segmented control, the body's first row; with tabs, it stands at the Picker's fixed height (R6-overlay-B5), so a segment change never moves it |
| Picker (`SheetPicker`) | Cancel | empty | the app's search capsule when there are more than about 10 choices, then one group of rows; a tap chooses and closes; the current one has a tint check |

- **A long settings choice is a Picker (2026-12-08, R1-settings-2):** a settings select of more than 30 options (`views.PickerOver`; the Indexer's Definition, about 750) is not a menu but a pop-up row: the label leading, the chosen option's label trailing in `--label-2` (unset as a pop-up reads, §5.3: "None" for an optional field, "Choose…" in `--label-3` for a required one), `chevron-right` at 14, the hidden input beside it. A press loads `GET /settings/choices/{kind}/{field}?current=` into `#settings-picker`, a Picker sheet (`FormDialogSm`, the field's label as its title) stacked over the form sheet with its own Back entry. Its rows are one line each, the name in Body and a Footnote `--label-2` hint trailing (a definition's "en-US · Public"), 44 tall on touch and 32 on the pointer, `content-visibility: auto`; the search filters them on the client. A tap fills the input, dispatches its `change` (a `[data-dynamic]` section refetches itself) and closes; the focus returns to the pop-up row. 13 to 30 options stay a pop-up for now, even on touch.
  - **Its rows (2026-12-08, R3-settings-14):** an optional field's first row is "None" and carries the check while the pop-up row reads "None"; a required field has no "None" row, and its pop-up row reads "Choose…" until a row is chosen.
  - **Its frame holds (R3-settings-3):** a Picker with a search field (`[data-sheet-search]`) has a fixed height: under 40rem the large detent, `calc(100dvh - --sheet-top - .5rem)` (top 76 in the app); from 40rem `min(40rem, 100dvh - 4rem)`. Its rows scroll inside the body; typing never changes the sheet's rect. A search with no row shows, in the rows' place, the vendored Empty with Add New's words, "No Results for “q”" over "Check the spelling or try a new search.", Footnote `--label-2`, centred, 24 below the search capsule.
  - **Live TV's pickers are Pickers (2026-12-13, R4-overlay-B3):** the Category and the Guide Channel / Plex Lineup sheets carry `[data-sheet-search]` and take this frame. The Category search is settings.js's `[data-choices-filter]` (rows carry `data-choice` and a lower-cased `data-choice-text`; the hidden vendored Empty is `pickerEmpty`); the Guide Channel search is the server's, and an answer with no match renders the same Empty with the query inside `#epg-choices-<name>`. Its field opens holding the channel's name and, on a pointer screen, `[data-select-on-focus]` selects it whole at the focus (settings.js), so typing replaces it.
  - **Its close is one path (R3-carried-overlay-B2-regression-1, -2):** a row (tap, double-click, Enter), Escape, Back, the scrim and Cancel all close it the same way: a second activation while it leaves is ignored, `#settings-picker` is emptied once its exit is done (dialog-close, with a fallback), and the focus goes to the pop-up row (`#f-<field>-trigger`).

- **Body:** groups (`[data-sheet-group-header]` then `[data-sheet-group]`): a Footnote 600 header inset by `--platter-pad`, a platter of hairline rows; a switch row's label leads and its switch trails; a pop-up stands beside its label from 30rem of sheet (the one threshold, below). A table in a sheet is a filled platter, never an outlined box. No button in the body commits the sheet.
  - A group has one definition (2026-12-08, R2-owner-sheet-group-gap): `[data-sheet-group]` in `modal.css`, rows abutting with a centred hairline between them, no `gap` and no block padding; no page or feature redefines it (input.css's unscoped Edit Channel `gap: .75rem; padding: .75rem 1rem` is gone). A sheet's own row kinds go inside it (Edit Channel's picker rows `[data-sheet-picker]`, its URL row `[data-link-row]`). Edit Channel and the Links sheet are built as Edit N Channels is (2026-12-08, R3-overlay-B5): every group a `<h3 data-sheet-group-header>` over one `[data-sheet-group]`, so one sheet shows one fill; no `[data-group-header]` or `[data-filter-rows]` stands in either. Edit Channel's groups are General, Guide, Stream and Advanced (the All Settings link's group, headed as every group is). A switch row puts its Switch before its label in the markup, so the group's row-reverse draws the label leading. Edit Channel's form is `novalidate`.
  - A row-list's head (`[data-rows-head]`: a field's label and its Add, R1-settings-12; R6-owner-tiers, 2026-12-14) is one line at every width: Add trails, whole, centred on the label's first line, and the label wraps beside it where it must, never clipped; Add never takes a line of its own.
  - **A list of objects is one inset group per item (owner, 2026-12-14; R6-owner-tiers; HIG grouped inset lists, one level of grouping):** a section holding an array of objects (a quality profile's tiers, size and bitrate limits, a usenet client's servers and connection pools, a subtitle profile's languages, an IPTV provider's filters and lineup categories) is a column of groups, `--group-gap` apart: the fields between lists one group, and each item of a list a group of its own at the platter's inset and radius (`[data-row-group]`), the items .75rem apart; never a card, a card footer or a group inside a group. An item's first row names it, Body 600: its position in `--label-2`, " · ", then its title field's value (its Name; else the field named as the item is, else its first required field), or "New tier" in `--label-3` while that is empty (the noun is the list's label in the singular, else "item"); settings.js keeps number and name live as items come and go and as the field is typed. **Its Remove trails that first row (2026-12-14, the designer's ruling on the owner's "The tiers layout lost the ability to remove items"):** the word "Remove" in `--red-text`, Body 400, no fill, its word ending at the rows' trailing inset, the row's whole height (`--row-min`, 44 on touch) and at least as wide; a press dims it to 40% (iOS's text buttons), a pointer's hover fills a `--radius-md` tint. The name ellipsises before it, never under it. The heading is the name alone (`[data-row-title]`, `role="heading"`), so VoiceOver reads "2 · WEB 1080p, heading", then "Remove tier 2, WEB 1080p, button"; after a Remove the focus goes to the title of the item that took its place (else the one before, else the list's Add), never to the page and never to another Remove a second Enter would press. No Remove row stands under the fields. Why there and not elsewhere: (1) a last row stood up to 422 px under its name on a phone (a tier's textarea), so with one tier's top and the next one's in view the red word sat closer to the next header than to its own and the owner did not find it; beside the name the action and what it acts on are one phrase at every item height (HIG, grouped lists: a row's trailing accessory acts on that row). (2) Not swipe-to-delete or an Edit mode: the sheet is already the edit mode (Cancel and Save), a second mode inside it is a mode in a mode, and a swipe is hidden, has no pointer or keyboard form and fights the fields' own drags and the sheet's dismiss (HIG: a swipe action always has a visible equivalent). (3) Accidental presses are cheap: nothing is written until Save, and Cancel (with the changed-form guard) brings the item back, so Remove asks no confirmation, as iOS's form deletions ask none; the header row holds no field, so a press meant for a field cannot land on it. A list's head stands outside the groups as a group header (Footnote 600 `--label-2`, its help a Footnote under it) with Add trailing; a list titled as its section is draws no second title, whatever else the section holds (2026-12-14, R6-closeout-tiers-1: a quality profile's Tiers, and a subtitle profile's Languages beside its "Language equals" field): its Add trails on the section's own header line, just before the disclosure chevron, which keeps the trailing column every other section's chevron stands in (R6-closeout-tiers-3; the header is title, Add, chevron, the title's one button spanning all three, so it stays one tab stop with the chevron inside it). A record to read (a built-in profile) draws no Add and no Remove, and an empty list reads "None". **A missing Remove is never left to read as broken (2026-12-14):** where its Add would stand, in the list's head (the help's place, which a record to read hides), each of its lists says why and what to do instead, Footnote `--label-2` (`[data-rows-locked]`, `views.lockedNote`): "The tiers of a built-in quality profile cannot be changed. To use other tiers, add a quality profile of your own." The server refuses every change to a built-in record and the ui has no copy of one, so the sentence offers none.
- **Closing:** no X, no footer. Escape, Back, the bar's word and the scrim close it, asking first when the form changed. **The scrim is a dismissal attempt (2026-12-13, the designer's ruling R3-overlay-B2):** a press on it never reaches the page and never drops the focus; modal.js holds it (pointerdown and mousedown, capture) and closes the topmost layer by its own Cancel or Done, so an unguarded or unchanged sheet closes, a changed guarded one asks "Discard changes?", an alert stays (its scrim does nothing), the pending frame cancels its request, and a sheet whose verb is on its way does nothing. Over a stacked picker only the picker closes. **An outside press peels one pop-up (2026-12-14, R6-add-flow-1):** with a select, a menu or a popover open over the layer, a press on the scrim closes that pop-up only, by its own Escape (the focus goes back to its trigger), touch and mouse alike; the next press on the scrim is the layer's dismissal attempt. "Discard changes?" first closes every open pop-up, so an alert never stands beside one. Every sheet renders the vendored pointer dismissal off: the scrim is modal.js's one mechanism. **The guard is the sheet's own:** every `SheetEdit` with a form (`FormID`) carries `data-modal-guard` whatever its caller asked (FormDialog's `Guard` is true in effect); its baseline is retaken after each settle until the first input, so a field a section fills on open is no change. The region's dialog keeps the same rule (2026-12-14, R5-overlay-B1): the baseline is the sheet as it stands after the last swap into it settled; only the person's trusted input, change, or key in a field (or an input a control raises inside their press) ends the retaking, and no swap of the server's markup counts as one. **A page-level sheet starts clean:** closed without its verb (Cancel, Escape, Back, the scrim, a discard), its form is reset (`form.reset()`, then a `change` on each control), so the next open shows the saved values, never the abandoned ones. **A failure lands in the sheet:** a save with no answer to show (a status with no body, no connection, a timeout) fills the sheet's error slot, the body's first child (`[data-sheet-error]`, from its `<template>`): "It was not saved." over why ("Not allowed.", "Could not reach Clustarr.", "Clustarr did not answer in time."), focused, every value kept, no toast. **Its frame holds: the bar never moves** (2026-12-14, R5-add-flow-1): just before anything fills an open sheet's error slot (`[data-sheet-error]`, Add New's `[data-add-error]`: the server's FormError retargeted into it, or feedback.js's no-answer fill) the sheet takes its present height in px (`data-frame-held`), so the error comes in at the top of the body, which scrolls to it (smoothly, at once under reduced motion; the server's FormError too, since 2026-12-14), and the bar, Cancel and the verb stay under the finger that pressed (a refused Add on phone-app rose 106 px before). A sheet already at its cap changes nothing; its close and its next open let the frame go, and it stands at its content's height again. **A failure after the sheet left is a toast (2026-12-14, R6-add-flow-2):** when the answer's slot lies in a sheet that is no longer open (Escape while "Adding…"), the slot stays empty and one error toast is raised, titled by the form's `data-fail-title` (Add New: "Not Added") over the reason ("Not allowed.", else the connection sentence); with the sheet open nothing changes. **Add New announces (R6-add-flow-3):** "Searching…" is `aria-hidden`; the page's one status line (`#add-status`, `role="status"`, `sr-only`, outside the results) is filled out of band by every search answer: "N Results" ("1 Result"), "No Results for “q”" or "Search Failed". **Nothing opens from a sheet that is gone:** an open, a confirm or a request asked from a sheet that has closed or is closing is dropped. **MUST (2026-12-08):** every presented sheet and alert has a history entry of its own (`{modal: "sheet"}`, the URL unchanged; an addressable `#modal=` route keeps its hash entry), so Back closes the topmost layer and stays on the page; a kept form puts its entry back, and the next Back asks again. A close by any other route (Escape, Cancel, Done, a save, an alert's action) takes its entry with it first, so no Back lands on a sheet that is gone; a page that a sheet's answer navigates to is pushed only after. Menus take no entry. **Escape and Back peel one layer (2026-12-14, R5-overlay-B1):** Escape closes the topmost layer only, wherever the focus is (on `<body>`, or in a lower layer): an alert over a sheet closes, the focus goes to the sheet's control that opened it (its Delete), and the next Escape closes the sheet. Back with a select, a menu or a context menu open over the topmost layer closes the pop-up only, by its own dismissal (Escape's path, so the focus goes back to its trigger), and puts the layer's entry back with its mark and depth; the layer is untouched and nothing is asked. The next Back is the layer's: an unchanged sheet closes, a changed one asks "Discard changes?". A pop-up on a page with no layer under it keeps the rule above: Back leaves the page. **One history for every layer (2026-12-13, R4-overlay-B1):** modal.js is the only history code a sheet has. Every layer's entry carries its mark and its depth (`{modal, depth}`), and Back closes the layers above where it lands by that mark and depth, never by comparing URLs. A replace while a layer's entry is on top (htmx's snapshot) keeps the mark, the depth and a `#modal=` hash; a push from the layer's own content (an `hx-push-url` whose target is not the page) adds no entry but takes the layer's entry over, and the address follows at the close (§4.5.2). **Forward reopens nothing, at any address:** a pop onto an entry no open layer holds (a closed sheet's, a `#modal=` address after its sheet closed) is stepped off at once, onto the page's own entry: nothing opens, nothing is fetched, the history's length does not change, and the next Back leaves the page. A `#modal=` address opens its sheet only at a document load (a cold load, a reload, a shared link). **The page behind is inert:** while a sheet, an alert or the pending frame is presented, every child of `<body>` but the topmost layer's portal is `inert`, the toast viewport, live regions (`[aria-live]`, `#action-status`) and popup portals (a select's list, a menu) excepted, and a lower layer's portal is inert under the one above it (a picker over a form, an alert over a sheet). The change waits for the layers' own motion to end (inert restyles the whole page: 150 ms on Channels), and a close that gives the focus back takes it back first; exactly what was set is taken back, never an `inert` modal.js did not add. Tab and Shift+Tab wrap inside the topmost layer (from the last control to the first, Cancel or Done, and back); the vendored focus guards are never a stop. Another modal surface (the tablet drawer) uses the same mechanism: `clustarr.modal.hold(el)` and `release(el)`, which also lock the page's scroll.
- **Dragging (2026-12-14, the owner: a phone sheet's grabber drags to dismiss, as on iOS; the designer's ruling R6-overlay-B3):** under 40rem with a coarse pointer, the topmost open sheet or the pending frame (never an alert, never the landscape card, never a lower sheet: over a Definition or Live TV picker only the picker moves) follows a finger that starts on its grabber strip (its top 24 px) or its bar, or in its body when the body (and any list in it) stands at its top and the finger first moves down; a body scrolled away from its top scrolls, decided at the touch's start. A touch on a field, a select's trigger, a switch, a slider or a link never drags; a touch becomes a drag past `--sheet-drag-slop` (6px) of vertical travel, more vertical than across, so a button under it stays a tap (Cancel, Save). Down it follows 1:1; up it rubber-bands, `-d * (1 - 1 / (0.55 * |dy| / d + 1))` with `d` the room above it (its height, at most its top: 45 px for a 200 px pull at the large detent in the app), never off the screen. The scrim follows, `1 - min(1, offset / height)`. Released past the lesser of `--sheet-drag-distance` (140px) and `--sheet-drag-fraction` (0.35) of its height, or at `--sheet-drag-velocity` (0.5 px/ms) or more downward over its last 80 ms (a flick), it closes by its own word (the bar's Cancel or Done, the one the scrim presses; the frame's Cancel), so a changed form asks "Discard changes?" and the sheet springs back to rest under the alert, and every other dismissal's history entry, focus home and foot apply. Its exit (`--dur-3`, `--ease-sheet`) runs from where the finger left it, never from rest. Released short, it springs back over `--dur-3` on `--ease-sheet`, the scrim back to full. Reduce Motion: it still follows the finger; the spring back is instant and the dismissal is the opacity exit where it stands. Only the strip and the bar are `touch-action: none`; the body keeps its own scrolling, and the page's touch listener is non-passive only for a touch that may become a drag. The four tokens are input.css's (`:root`), read at each gesture: starting values, to be tuned on an iPhone. `ui/static/sheetdrag.js`.
- **Add New (2026-12-08, the designer's ruling R2-overlay-B3): each result's Add opens an edit sheet; the result never moves.** The hit's Add (the vendored size, 44 on touch, `data-add-open`) is the trigger of a `SheetEdit` of its own, `FormDialogSm`: "Cancel | Add Movie | Add" over `sheetLine(title, release or year, source)` ("Alien Autopsy · 2006"). No span, no reflow, no fixed hit: the grid stands still under the scrim, and the sheet takes the frame, Back, Escape and focus as every sheet does. Its body is an error slot (`#add-error-<id>`), then two groups: the pop-ups (Root Folder, Quality Profile, Monitor, the kind's own: Minimum Availability, Series Type, Kind, Audible Region, Monitor New Items) and the booleans as switch rows (Season Folders, Search for Cutoff Unmet, Monitored, Start Search…), labels in title case. The form posts with htmx: the verb reads "Adding…" and is `aria-busy` while it is on its way (`SheetProps.SubmitBusy`), a success goes where the plain form's 303 goes (`HX-Redirect`), and a refusal lands as the `FormError` in the slot, focused, with the sheet and every choice kept and no navigation; a request with no answer (a status, no connection) shows the page's own "It was not added" there instead of a toast. A refused post without script reopens that hit's sheet with the reason in its slot. The results region: an emptied field is the page's own empty state ("Find an Author"), shown by the theme with no request (the invitation stands beside the results, `[data-add-invite]`, and the field's `:placeholder-shown` swaps the two; R4-content-B3), below two characters nothing at all (2026-12-14, R5-add-flow-3): the field's trigger asks only from two (`input[target.value.trim().length>1]`), so no request goes, no message is drawn and the results' place keeps what it showed (before any answer it holds the invitation too), and neither asks a provider; the field and the invitation name the thing by its own word, "Search for an artist by name", "Search for an author by name", and "by title" for a movie, a series, a book, a comic and an audiobook (R5-add-flow-4); while a search is on its way (`#add-searching.htmx-request`) the invitation is hidden, so "Searching…" is the one message, and results already shown stay at full opacity until the new ones land; a hit is a flex column filling its grid cell, its Add (or "In Library") in a foot row the Add button's height (`[data-add-foot]`, `margin-top: auto`), so every Add of a grid row shares one top edge; no hits is "No Results for “q”" over "Check the spelling or try a new search."; a search that failed is the vendored Empty: "Search Failed" over why ("Check your connection and try again.") and a gray (`VariantSecondary`) "Try Again" capsule that asks again with the box's query. The query rides the page's URL (`?q=`, `HX-Replace-Url`), and the box's value rides its history snapshot, so after Back, Forward or a reload the field and the results agree. **The kind switch keeps the query (2026-12-13, R4-add-flow-2):** a page's kind switch (Books' Author | Book) carries the box's value at the press (`hx-include` of the box while its placeholder is not shown), so the new kind opens at `?kind=<k>&q=<q>` with the box holding q and searches it once; an empty box opens the new kind's invitation with no search and no `q` in the address. **The switch keeps the focus (2026-12-14, R5-add-flow-2):** after a kind switch the focus is on the new page's toggle for the kind just chosen (`[data-add-kind=<k>]`, `aria-pressed` true, `id` `add-kind-<k>`, which htmx sends as `HX-Trigger`; that page renders `autofocus` on the toggle, not on the field), its ring shown only if the press was a key; a touch raises no keyboard. The field keeps its `autofocus` on a cold load and on an arrival from the sidebar. **The scrim covers the sidebar** as every sheet's does: the hit's sheet is portalled to `<body>`, its overlay (80) above the docked sidebar (40), which reads at 0.55 of its resting luma; a press there is a scrim press, closing the sheet with no navigation.
- **One threshold, "from 30rem of sheet" (2026-12-13, R3-carried-review-05e-4):** every layout in a sheet that changes with its width changes at one value, stated here only: the container query reads the body's content box, so it is `@container modal (width >= 27rem)` (a 30rem sheet less its 1.5rem padding each side). Pop-ups beside their labels, their help and refusal in the control's column (§5.3) and a map row's columns move there (a row-list's head is one line at every width, R6-owner-tiers); `modal.css` holds no other container width (its viewport queries place the sheet, not its rows). An sm sheet's pop-ups stand beside their labels on a desktop, a phone's stack.
- **Focus on open:** the sheet itself, and an alert its container every time (tabindex -1, no ring; Tab then reaches its first control, Cancel in a plain alert). A sheet whose purpose is one text entry (Save Filter's name, a picker's search) autofocuses that field on a pointer screen; a settings form sheet its first field there. **The focus never rests on `<body>` while a layer is open (2026-12-14, R5-overlay-B1):** a layer never opens inert (the inert modal.js set on its root or an ancestor, under the layer presented before it, is taken back in the open's own task, before its focus manager moves the focus in), and a focus that falls to `<body>` under an open sheet, alert, pending frame or stacked picker (its node swapped away, made inert, or a move that landed on nothing) goes to the topmost layer in the next frame: a Picker's search field (`[data-sheet-search]`, or any `[autofocus]`) on a pointer screen, else the layer itself, with no ring. A Picker's rows arriving after its open never take the search field's focus away.
- **Focus on close (2026-12-08):** back to the control that opened the layer (for a fetched sheet, the opener whose request landed, however it was pressed): the "…" trigger for a menu's item (the item is gone with its menu), the row a context menu was opened on, the row's own control again after a poll redrew it. An alert over a sheet goes back to what opened it inside the sheet, else the sheet. A control with no id that a redraw replaced is found again by its request (its `hx-get`, else `hx-post`, else `href`; 2026-12-14, R6-lens-input-2): a Guide tile redrawn under its programme sheet takes the focus back. A ring only when the opening press was a key.

**Edit sheets, in particular:**

- **Every edit sheet posts through htmx, as Add's does** (R3-overlay-B3, 2026-12-13): the item Edit sheet (every kind) and Images carry `hx-post` with `hx-swap="none"`, `hx-sync="this:drop"` and `hx-disabled-elt` on the bar's verb (`[type='submit'][form='<id>']`), which reads "Saving…" (`SubmitBusy`); the form's `method` and `action` stay for no script. A success answers `HX-Redirect` to where the plain form's 303 went; a refusal with a reason the person can correct answers `views.FormError` into the sheet's `[data-sheet-error]` (`HX-Retarget: previous [data-sheet-error]`); any other failure keeps its status and feedback.js writes it into the same slot. No full-page replacement and no navigation on a failed save. Save Filter never posts (it keeps the view in this browser's storage). **The Delete alert** posts the same way into `#action-status`, closes at the tap (its verb carries the alert's close, as an iOS alert does), dims the page's "…" until the answer with the one busy look (2026-12-13, R4-overlay-B2, R4-carried-item-video-2: its form names the faces, `data-busy-for="[data-act-more], [data-act-overflow]"`, and feedback.js gives the visible ones `data-opening` and `aria-busy` at the request and takes them away at the answer; no `hx-on` and no script in the view), follows `HX-Redirect` to the library on success, and on failure raises one error toast titled by the form's `data-fail-title` ("Not Deleted") with the reason ("Not allowed." for a 403) and puts the focus back on the visible "…". A menu row's form (`actionHost`) claims no `hx-disabled-elt`: no button names it. The artist sheet's Primary types, Secondary types and Release statuses are each an `<h3 data-sheet-group-header>` over a `[data-sheet-group]` of `<label>` rows (name leading in Body, the vendored Checkbox trailing, 44 tall on touch, hairlines between): the whole row is the hit region.
- **Single item:** the form sheet of design spec §3.10, "Edit Channel", with Cancel / title / Save. Destructive actions sit in the last group as a centred red row ("Delete Channel").
- **Bulk:** "Edit N Channels", built as its single sheet is (2026-12-08, R1-livetv-4): each `<h3 data-sheet-group-header>` over one `[data-sheet-group]` platter of hairline rows, groups `--group-gap` apart. General: State (`Leave As Is | Active | Inactive` trailing) and Group (a text field trailing, placeholder "Leave As Is", a clear button: a group may be a new name). Numbering: a Renumber switch row and Start At (its 7rem field beside its label, shown only while Renumber is on), the order said in the group's footer. "Copy N Stream URLs" is a centred plain-tint Body 400 row alone in its platter; "Delete N Channels" the last.
  - Every field starts at **"Leave As Is"** (a pop-up's first option, or a three-way segmented control `Leave As Is | On | Off`). Save sends only the fields that changed.
  - Bulk-only commands (renumbering, copying) are rows in their own group.
  - Delete is the last group ("Delete N Channels"), confirmed by an alert whose destructive button repeats the count.

**The destructive confirm is the alert, and only the alert** (`alertdialog`, panel glass): 320 wide, centred, no X; the title a centred question naming the object or the count ("Delete “Arrival”?", "Delete 3 Movies?"); on a tab of two kinds (Books, Audiobooks) the count names each kind in the grid's order ("Delete 1 Author and 1 Book?", the button "Delete 2 Items"; one kind, "Delete 2 Books?"), and a card's Delete button names its own kind ("Delete Book") (R6-overlay-B5); the message Footnote, speaking of what the title names: one item's "Its folder stays on disk unless you delete it too." and "This permanently deletes its folder and cannot be undone.", a selection's "Their folders …" and "… every selected folder …" (R4-grids-other-5; each form on the span as `data-singular` / `data-plural`, written at every open); options as checkbox rows under it; Cancel and the destructive button side by side at `--ctl-h`, the destructive one red text on `--fill-2`, repeating the object ("Delete Movie", "Delete 3 Movies").

#### 4.5.5 Hooks and CSS

```css
[data-bottom-bar] {
  position: fixed; z-index: 35; display: flex; gap: var(--bottom-bar-gap); align-items: center;
  inset-inline: var(--bottom-bar-inset);
  bottom: var(--bottom-bar-bottom);
}
@media (width >= 48rem) { :root { --bottom-bar-bottom: max(1rem, var(--sab)); }
                          [data-bottom-bar] { inset-inline: 0; margin-inline: auto; width: min(40rem, 100% - 2 * var(--page-gutter)); } }
@media (width >= 64rem) { [data-bottom-bar] { display: none; } }
[data-bottom-bar] > * { height: var(--bottom-bar-h); }
:is([data-bottom-filter], [data-bottom-edit]:not([data-label])) { width: var(--bottom-bar-h); border-radius: 50%; }
[data-bottom-search] { flex: 1 1 auto; border-radius: 9999px; }
[data-selecting] [data-bottom-bar] :is([data-bottom-filter], [data-bottom-search]) { display: none; }
:is([data-bottom-edit], [data-selection-count]) { display: none; }
[data-selecting] :is([data-bottom-edit], [data-selection-count]) { display: flex; }
/* As shipped (round 10): a selection-only foot bar hides the tab bar's search only while selecting. */
body:has([data-bottom-bar]:not([data-selection-only]), [data-selecting] [data-bottom-bar]) [data-tabbar] [data-find-open-button] { display: none; }
/* An open sheet hides the phone's foot, so nothing stands over it or shows as it is dragged
   (2026-12-08; a fact on <html>, never a :has() on <body>: docs/claude/ui.md, "Cheap :has"). */
html:is([data-with-dialog], [data-with-pending-sheet]) :is([data-tabbar], [data-bottom-bar], [data-bulk-bar], [data-selection-bar]) { visibility: hidden; }
/* The phone's sheet (§4.5.4, Frame). */
:root { --sheet-top: calc(var(--sat) + 0.875rem);
  --sheet-fill: 0 4rem 0 var(--platter-solid), 0 8rem 0 var(--platter-solid), 0 12rem 0 var(--platter-solid), 0 16rem 0 var(--platter-solid); }
@media (width < 40rem) {
  [data-slot="dialog-content"] { left: 0; right: 0; bottom: 0; top: auto; height: auto;
    max-height: calc(100dvh - var(--sheet-top));
    border-radius: var(--radius-3xl) var(--radius-3xl) 0 0;
    background: var(--platter-solid); backdrop-filter: none; box-shadow: var(--sheet-fill);
    --platter: var(--platter-solid-2);
    transition-duration: var(--dur-4); transition-timing-function: var(--ease-sheet); }
  [data-slot="dialog-content"][data-ending-style] { transition-duration: var(--dur-3); }
}
/* Every overlay moves by transition, never keyframes (§12; 2026-12-13, R4-overlay-B2): the open
   resting style is the end state, the runtime's [data-starting-style] / [data-ending-style] (and
   [data-closed], a menu is drawn closed while it is positioned) the off state, so a close during
   the open reverses from where it is. */
:is([data-slot="dialog-content"], [data-slot="dialog-overlay"], [data-slot="alert-dialog-content"], [data-slot="alert-dialog-overlay"]) {
  animation: none; transition-property: opacity, transform; transition-duration: var(--dur-3); transition-timing-function: var(--ease-out); }
[data-slot="dialog-content"]:is([data-starting-style], [data-ending-style], [data-closed]) { opacity: 0; transform: scale(0.96); }
@media (width < 40rem) {
  [data-slot="dialog-content"]:is([data-starting-style], [data-ending-style], [data-closed]) { opacity: 1; transform: translateY(100%); } }
@media (width >= 40rem) and (pointer: coarse) {
  [data-slot="dialog-content"]:is([data-starting-style], [data-ending-style], [data-closed]) { opacity: 1; transform: translateY(calc(50dvh + 50%)); } }
```

#### 4.5.6 Where these patterns go

| Page | Grouped icon controls | Bottom search and filter bar | Select, then one Edit |
| --- | --- | --- | --- |
| Live TV › Channels | **now** | **now** | **now** |
| Collections, Import Lists, Settings categories | **now** (Select becomes `list-checks`) | Collections next round (its list is longer than one screen) | **built** (round 9, `ui/static/listselect.js`, `ui/views/listselect.templ`): rows open their sheet; Select, then "Edit N Collections" / "Edit N Import Lists" / "Edit N Indexers" opens a bulk sheet. Its fields are Enabled (Leave As Is / On / Off) where the kind has it and Collections' visibility (Library Recommended, Home, Friends' Home), with Delete N last. A kind without either offers Delete N alone, the footer under it in Footnote `--label-2`: "To change settings, edit one Quality Profile at a time." (R3-settings-4). A built-in row (`data-built-in="true"`) cannot be selected: in select mode its circle is drawn at 30% with `aria-disabled`, a press or Space on it does nothing, and Select All passes it by. |
| Hubs | **now** | no | no: Hubs' **Edit** is reorder mode ("Hubs' reorder", §4.5.3), and selection would compete with it |
| Sources | **now** | no (a handful of rows) | no: few rows; each opens its sheet |
| Activity lists (Downloads, Transcodes, Subtitles, Markers) | **now** | next round: filter circle = state and client; search = title | no: their verbs are Pause, Retry and Remove, not edits. They keep the selection bar of design spec §5.8. |
| Library grids (all kinds) | **now** (`plus`, `list-checks`; Filter and Sort move into the filter circle once the bar lands) | next round, on compact and narrow widths: filter circle = today's Filter and Sort; search = "Search Movies" | no: media verbs (Monitor, Search, Delete) keep the Photos-style selection bar |
| Season, album, author lists | **now** | no (short lists) | no (selection bar) |
| Unmatched, Dashboard, item pages | **now** | no | no |
| Add New (results) | no (the search field is the page's one control) | no | no: a result's Add opens its own edit sheet (§4.5.4, Add New) |

---

#### 4.5.7 Context menus (the owner and the designer, 2026-11-28)

A right-click on a pointer, or a 500ms long-press on touch (cancelled by 10px of movement), opens a row's menu. **MUST:** a context menu is an accelerator, never the only path to an action: everything in it is also a tap away (the item's page or sheet), on a visible "…", or in Select.

- **Beside Select:** a tap opens; a right-click or long-press opens the menu for that one row; Select is for several. While a list is selecting (or Hubs is editing) there is no menu: a press toggles the row.
- **The mirror rule:** a row's menu holds exactly the actions the item already has, with the same labels, in this order: Open (and Open in New Tab, pointer only), the item's actions, Select, then a separator and the destructive action in red, ending in "…". An item that opens a sheet or asks first ends in "…". Items that do not apply to the row are hidden.
- **Where:** library posters, a season's episode rows, an artist's and an author's Manage rows and their album and book tiles, Collections, Settings category rows, Import List cards, Channels, Hubs and Downloads. **Album and book tiles (2026-12-13, R4-item-other-1):** a tile opens its Manage row's menu (Open in New Tab, Search, Interactive Search…, Monitor or Unmonitor; no Select, a tile has no select mode), the header on touch naming the album or book. The album group (the Books section) is the scope (`data-row-menu`), holding the grid and the disclosure; each tile names its row's ref (`data-rm-row`), and rowmenu.js reads the row's facts and presses the row's controls, the disclosure closed or not, while the ring (the art's, 2 off it) or the pressed fill (over the art) and the focus on Escape are the tile's. **Posters (interim, 2026-11-28):** the menu is a correct subset (Open in New Tab, Search, Monitor or Unmonitor, Refresh & Scan, Select, Delete…); Edit…, Images…, Interactive Search… and Rename stay on the item page until the grid can open those sheets by URL, and then the poster menu mirrors the item page in full. **None** on album tracks, the sidebar, the Library and Settings roots, Dashboard tiles, Guide cells, search results, or an item page's hero (it has "…").
- **Look:** the menu family (§5.9), 200 to 280 wide (at least 250 on touch). On touch a header names the row (Caption 600 `--label-2`); there is no lift preview on the web. The row a menu is open on takes the focus ring at its own shape on a pointer, the pressed fill on touch.
- **Destructive items** open the same alert as everywhere else; nothing is deleted from the menu itself.
- **Build:** shadcn-templ's context menu. A list renders one menu (`views.rowMenu`) and names it on its scope (`data-row-menu`); `ui/static/rowmenu.js` fills it for the row pressed and moves the trigger marker onto that row. An item says what it does (`data-rm-act`: open, open-tab, edit, proxy a row's own control, post through the list's bulk route, delete, copy, select) and when it shows (`data-rm-when`).
- **The long-press consumes its lift (2026-12-13, R3-grids-video-3):** the touch that opened a menu ends in nothing else. Its `touchend` is cancelled (a window capture listener, `passive: false`), so no compatibility mousedown, mouseup or click follows; the vendored dismissal took that mousedown, landing on the menu's own backdrop, for a press outside and closed the menu 0 ms after the lift. The browser's own long-press `contextmenu` for the held touch is cancelled too, and a click within 800 ms is still dropped where a `touchend` cannot be cancelled. A tap under 500 ms opens the row, and 10 px of movement (from the finger's own point, not the menu's shifted one) cancels the press, as before. The menu then stays until a row is chosen, a tap lands outside it (which closes it and does nothing else), or Escape, which hands the focus back to the row's link. A close a kept tab's copy of the menu announces while this one opens is not this menu's.
- **A proxied row needs no hover (2026-12-13, R3-grids-other-1):** a poster's Search, Monitor or Unmonitor, Refresh & Scan and Delete… are the grid's one action bar (`[data-card-actions]`), which the menu places in the card it was opened on through `window.clustarr.cardBar.place` (library.js), silently: no tooltip, no bar drawn on touch (it draws only for a hovering pointer or the keyboard's focus), parked again when a touch's menu closes. So a poster's menu is the full subset on touch, on a tablet and on a desktop right-click with no pointer move before it, never Select alone.

#### 4.5.8 The library's index: the A-Z bar and the fast-scroll handle (the owner and the designer, 2026-12-08)

Every width has an index on a library grid. From 64rem it is the A-Z bar (`views.jumpBar`, after Plex Web's): the letters on the trailing edge and a thumb that drags like a scrollbar's, moved by a transform, never its `top` (2026-12-09: a top that moved at every scroll was a layout shift each time). Under 64rem (every phone, a phone in landscape, a tablet in portrait) it is the **fast-scroll handle** (`views.jumpHandle`), after the Plex app on an iPhone (the owner: "When moved, it allows quickly navigating through the alphabet similar to the scroll mechanic in desktop - with the current letter displayed on the left as a circle component (similar to button) with the letter in the middle"). One script drives both (`ui/static/jump.js`): one card list, one mapping.

**The A-Z bar on the keyboard (2026-12-13, the designer's ruling R4-content-B1, R4-lens-input-4):** the bar comes before the grid in the markup (after the view bar; it is fixed, so nothing moves on screen) and is **one Tab stop**, a roving tabindex: the letter at the scroll's place (the letter the first card on screen files under), else the first letter with titles, is `tabindex="0"` and every other `-1`; it does not move while focus is in the bar. ↑ and ↓ move focus to the previous or next letter, Home and End to the first and the last, Enter or Space jumps as a click does. A letter puts its first card's top 4 px under the chrome's foot (the top bar, and the toolbar where it stands in its row), and after a keyboard jump focus goes to that card's link (`preventScroll`), so Tab goes on from there. The fast-scroll handle under 64rem is unchanged.

- **Where:** a fixed track (`[data-jump-scrub]`, 0 wide, no touches of its own) on the trailing edge, inside `env(safe-area-inset-right)`: from `--chrome-top + .5rem` (8 below the navigation row) to `--tabbar-bottom + --tabbar-h + .5rem` (8 above the tab bar); in the tablet shell `max(--tabbar-bottom, --sab) + .5rem`; while selecting, 8 above the bulk bar. Never under the status bar, the navigation row, the tab bar, the bulk bar or the home indicator, and it never widens the page. It is a foot element as the bars are (2026-12-14, R6-closeout-review-3): `visibility: hidden` while a sheet is up or leaving and under the pending frame (`html:is([data-with-dialog], [data-with-leaving-sheet], [data-with-pending-sheet], [data-search-mode])`), so it never comes back through the glass of a sheet on its way down.
- **The handle:** a vertical capsule, 32 × 44, 6 from the edge, its hit 44 × 44 (§5.10; a `::before` 6 wider each side); the `chevrons-up-down` glyph at `--ctl-icon`, `--label-1`. LG regular **control** glass in the chrome's dim (`--lg-tint-control-dim`: content is always under it). It is **interactive glass** (§12.1): it is in the list, lights from the press and flexes by `--press-flex` while held (`[data-dragging]` holds the press through the pointer capture).
- **Where it rests and when it shows:** it rides the track as the page's scroll indicator would (its place is the scroll's, by the mapping below). It shows while the page scrolls (`[data-shown]`, fading in over `--dur-2`, 4 px in from the edge) and fades over `--dur-3` 1.5 s after the last scroll, as Plex's and iOS's do; held or focused from the keyboard it stays. It takes a touch while shown and while it fades (`[data-fading]`: what can be seen can be held, and a grab shows it again); faded, a press on the poster under it opens the poster.
- **Its gesture, and nothing else:** `touch-action: none` on the handle alone, a pointer capture for the drag, the page's own panning everywhere else. A drag follows the finger from where it was grabbed.
- **The mapping:** the A-Z thumb's, counted in rows of cards: the handle's place over its travel, times the rows the tab can scroll through (the tab's whole count, `data-total`, not only the placed cards), is the row put 4 px under the track's top; the handle's foot is the page's foot. The scroll is applied once a frame. Letting go leaves the grid where the drag put it: the landing's correction measures from the track's top, never the viewport's.
- **The letter circle:** while held, a circle `--ctl-h-lg` (50) across, 12 (`--toolbar-gap`) to the handle's leading side and centred on it, follows the finger; it holds the letter of the first title in view, Title 2 700, centred. LG regular **panel** glass (it carries a glyph of text, like a popover). A readout, not a control: no pointer events, `aria-hidden`, not interactive glass. It comes in with the grab (opacity over `--dur-2`, `scale` .85 → 1 on `--ease-spring`) and fades with the release.
- **A sort with no letters** (year, added, status, Z to A): no bar on the wide shell, as before; under 64rem the handle still fast-scrolls, with no circle. Its value is the place ("50%").
- **While the grid fills:** the page already holds every row (§4.5.1, "Rows still to come"), so the handle's range and place are the whole tab's from the first frame; a row not placed yet scrolls to its place among the Skeleton's rows, and the handle is `[data-pending]` (the circle already names the target's letter); as cards arrive the grid moves on toward it, never back. Let go before it arrives, it lands when it does, as a letter does.
- **A grid under three screens tall** has no index (2026-12-14, R5-grids-other-6, for the A-Z bar too): no handle, and no A-Z bar (`[data-jump-bar][data-short]`, `display: none`, so no letter is drawn or focusable, and the page's own scrollbar stays). jump.js's one test, the tab's rows (`data-total`) times the row pitch against three screens, decides both, at `clustarr:grid-layout` and at a resize; a bar going short gives up any focus inside it first.
- **A letter is a finger wide on a touch screen** (2026-12-14, R5-grids-video-3): from 64rem on `(pointer: coarse)` (an iPad in landscape) each letter's hit is a `::before` `--hit-touch` (44) wide from its trailing edge toward the content; its height, the pitch of the letters, is unchanged. The thumb, a drag control, stands over the letter at the scroll's place and keeps its own hit.
- **A column change keeps the reader's card** (2026-12-14, R5-grids-video-1, after Photos' pinch): a poster size, Show Details, and a resize or a rotation that changes the grid's width keep the first card at or below the chrome's foot (the top bar, and the toolbar where it stands in its row) the same distance below it, put back in the same task before a paint and held until every later mover has moved (2026-12-14, R6-carried-grids-video-1): the menu that made the change is closed and its scroll lock released, a `clustarr:grid-layout` of the change has been handled, and the card has stood within half a pixel of its place for six frames in a row (a card drawn at the old width keeps its remembered size while content-visibility skips it, and is laid out again a frame or more later), 2 s at most; a wheel, a touch's move, a scrolling key (not an arrow inside an open menu), a scrollbar press or a press on the index lets go. A poster size is a choice and closes Options, as a menu's radio item does on macOS and iOS (focus back on Options from the keyboard). A control in the library's sticky toolbar never scrolls the page when it takes focus (a negative `scroll-margin-top` as tall as the top scroll padding): Options' focus moved the page 500 px up. A Sort or a Filter shows the new order from its first card: the scroll is 0 once the swap lands and stays 0 through the fill, and no Back's pending scroll applies to the new view. At the top the page stays at the top; while the grid fills the card is one it has. The card stays the reader's through the next change while it has not moved. `clustarr:grid-layout` fires after it is put back.
- **Out of the way:** hidden (`visibility`) while `html[data-with-dialog]` or `html[data-search-mode]`; under every menu (z 20, a menu's 90); select mode keeps it, above the bulk bar.
- **Accessible:** `role="slider"`, `aria-orientation="vertical"`, named "Scroll Movies" (the tab's name), `aria-valuenow` 0 to 100 and `aria-valuetext` the letter (the place without letters); `tabindex="0"`, but only on a grid long enough to show it: it is rendered `tabindex="-1"` and `aria-hidden`, and the script lets it in once it measures the grid (a short grid, or a page without the script, has no invisible control). From a keyboard: ↑ and ↓ step a letter (a screen without letters), Page Up and Page Down a screen, Home and End the ends. The circle is not announced.
- **Reduced motion:** opacity only; nothing slides, scales or flexes.

### 4.6 The installed app (iOS and iPadOS; the owner, 2026-12-01: "make the UI a PWA")

Safari's Add to Home Screen opens the ui standalone. It reads `/manifest.webmanifest` (`ui/manifest.go`) and Apple's web-app tags in every page's head (`ui/views/layout.templ`). There is no service worker: the ui is live data, and a cache would only serve it stale.

- **Status bar:** `black-translucent`. The page draws under it, as art extends under the chrome; `default` and `black` reserve an opaque strip.
  - Behind it is the one tint anywhere (§9.3), always on, so it never "changes"; it is the status bar's height (`--sat-bar`).
  - **iOS's own top blur (iOS 26.0 to 27.2):** an installed web app gets a scroll-edge blur over the status bar and about 40pt below it, drawn above the page, which no page can hide or draw over. On an iPhone the chrome clears it: `--sat` there is the inset plus `--pocket-clear` (40px), so the navigation row and every other top-anchored value stand below the band while art still runs under it (2026-12-13). From iOS 27.3 the blur ends at the status bar's foot and the row stands directly under the status bar, as it does on an iPad: the clearance is not applied there (2026-12-30).
- **Every top-anchored value is its browser value + `--sat`** (`env(safe-area-inset-top)`, 0 in a tab). That covers:
  - the phone's navigation row and the library's actions (sticky at `--nav-row-top`);
  - the tablet's first row (`.5rem + sat`) and its navigation row (`3.75rem + sat`);
  - the wide shell's row, its fixed trailing actions, the header search, and the sidebar panel (`.5rem + sat` top, `max(.5rem, sab)` foot);
  - `--chrome-top`, the edge's `--edge-h` and `--edge-mid`, and sheets' max-height.
  - Acceptance: the library's actions stand level with the back control, at rest and stuck, on every device.
- **The tab bar rides into the home indicator's safe area:** `--tabbar-bottom: max(12px, sab − 12px)`, which is 22 on a Face ID iPhone.
  - Everything stacked on it derives from it: the bottom bar, the selection bar, toasts, the page's foot padding.
  - **One foot clearance, `--foot-clear`** (2026-12-13, R4-content-B5, R4-lens-input-1, R4-carried-review-726-6): where the highest foot bar showing ends, from the window's foot. Under 48rem it is the tab bar's top, `--tabbar-bottom + --tabbar-h`; with the bottom bar (`html[data-with-bottom-bar]`) `--bottom-bar-bottom + --bottom-bar-h`, the bar's own tokens at every width; from 48rem it is the bottom bar's top when it shows at the foot, else 0 (from 64rem the bottom bar is in the top row). Keyed on the html facts, never a `:has()`; a sheet that covers the bars sets it on the toast viewport under `html[data-with-dialog]`, never on the root (2026-12-31, §14.2 C15: on the root each open and close restyled the document). The selection bars lift their readers, not the root (2026-12-14, R6-carried-review-f4f-3): while the library's bulk bar or a table's selection bar shows (`html[data-with-bulk-bar]`, `html[data-with-selection-bar]`, facts that stay for feedback.js), the toast viewport takes `--foot-clear: calc(var(--bulk-bar-bottom) + var(--bulk-bar-h))` on itself (under 48rem not under a sheet), the A-Z scrub keeps its `#library-page[data-selecting]` lift, and html's `scroll-padding-bottom` is the constant `max(--foot-clear, --bulk-bar-bottom + --bulk-bar-h) + 8px`, so a focused control clears the highest foot bar any page can show. No rule whose subject is `<html>` is keyed on a bar fact: a change to the root's computed style restyles the document. Under 48rem `--bulk-bar-bottom` is `var(--bottom-bar-bottom)`, one token (R6-carried-review-f4f-4); from 48rem 1.5rem.
  - **Toasts stand 12 above it** (under 48rem): one rule, `bottom: calc(var(--foot-clear) + 12px)`, so a toast never covers the bulk bar's "…" or a selection bar's verbs. **From 48rem a toast stands inside the safe area** (2026-12-14, R5-lens-bottom-4): `bottom: max(1rem, calc(var(--sab) + .5rem), calc(var(--foot-clear) + 12px))`, so it clears the home indicator by 8 and a foot bar by 12, never closer than 16 to the edge (phone-land 29, tablet-app 28, desktop 16). **Its trailing side clears the inset at every width:** `right: max(1rem, calc(var(--sar) + .5rem))` (phone-land 70 against a 62 inset), and under 40rem, where the vendored viewport is anchored on both sides, `left: max(1rem, calc(var(--sal) + .5rem))`.
  - **Focus is never under a bar:** `html { scroll-padding-top: var(--scroll-pad-top); scroll-padding-bottom: var(--scroll-pad-bottom) }`, the two paddings named once on `:root` (2026-12-14, R6-closeout-review-4): `--scroll-pad-top` is `calc(var(--chrome-top) + 8px)` (`--edge-h` with the navigation row collapsed) and `--scroll-pad-bottom` the constant `calc(max(var(--foot-clear), var(--bulk-bar-bottom) + var(--bulk-bar-h)) + 8px)`. Every negative scroll margin that puts a control's area under them reads the same tokens, never their arithmetic again: the library toolbar's controls (`scroll-margin-top: calc(-1 * var(--scroll-pad-top))`) and the items of a select opened anchored to its trigger (`[data-slot="select-content"][data-align-trigger="false"]`, the collection editor's Field: `scroll-margin-block` of minus both, so revealing its selected item never moves the page, R6-collections-users-3), whose listbox takes both back as its own `scroll-padding-block`, so the arrow keys keep the active item in the list (the margins alone left it 100 px out of view). A select of the default kind takes no margin: its touch open moves nothing, and a margin would hide its keyboard focus. So a control that takes focus is scrolled clear of the sticky chrome and the foot bars (HIG Keyboards; Tab put 8 stops under the tab bar on the phone's Dashboard). Where the sticky chrome's real bottom differs from `--chrome-top` on a size class, the token is corrected, not the padding. `window.scrollTo` (the index's jumps) does not read it.
  - **The lift is the bar's tokens, and a toast stands under every popup** (2026-12-13, R4-overlay-B2, R4-lens-bottom-3, R4-carried-overlay-B1-regression-1, R4-carried-review-726-12): the selection bar's lift is `calc(var(--foot-clear) + 12px)` (§4.5.3), no `env()` and no copy of a literal; R4-content-B5 folds every lift into one rule over `--foot-clear`, and while a sheet or its pending frame covers the foot (`html[data-with-dialog]`, `html[data-with-pending-sheet]`) no bar is drawn, so `--foot-clear` is `--sab` and a toast raised over the sheet stands 12 above the home indicator. The toast viewport is z-index 85: over sheets and alerts (81) and the pending frame (82), under every menu, select and popover (90), which take the presses where they overlap one. **Presenting a layer closes the toasts on screen:** feedback.js watches `html[data-with-dialog]` and `html[data-with-pending-sheet]` come on, and an alert's `dialog-open-change`, and closes them through the vendored toast's own close (`window.templ.toast.close()`); a toast raised while the layer is up shows as usual. **A toast closed by a layer fades where it stands** (2026-12-14, R5-carried-overlay-B2-regression-1): feedback.js marks it `data-layer-dismissed` with the transform it has (`--toast-held-transform`) and holds the viewport's foot (`data-foot-held`) until it has gone, then calls the close; it leaves by opacity alone over `--dur-1` on `--ease-out`, reduced motion the same, never the component's slide down at full opacity across the rising sheet (it crossed the sheet's fields for 0.5 s; now gone in about 100 ms, its top unmoved). A toast closed by its timeout, its swipe or its own close keeps the component's exit.
  - Nothing is drawn for the home indicator, which adapts its own colour.
- **Landscape iPhone** lands in the tablet shell; the page gutters add `env(safe-area-inset-left/right)`. Art, the backdrop and the edges stay full-bleed: an item page's hero takes the side insets into its negative margins as well as the gutter (`margin-inline: calc(-1 * (var(--page-gutter) + var(--sal)))` and the same with `--sar`; 2026-12-14, R5-item-video-1), so its art runs to the screen's edge under the sensor and the corners, and only its content keeps the gutter and the inset.
- **Icon:** the mark (hub and satellites, no disc or ring: a circle in the squircle is a non-concentric nested shape) at 80% on a full-bleed `#2b3034 → #131618` gradient, opaque so iOS fills no corner black.
  - The maskable icon has the mark at 66% on the same gradient.
  - Sources: `ui/static/icons/*.svg`; `make icons` renders the 180 touch icon and the 192, 512 and maskable 512.
  - The favicon keeps the disc: favicons are not masked.
- **Launch screens:** the canvas `#050507` alone, no mark and no text (HIG). Safari ignores the manifest's `background_color`, so without them an installed app flashes white.
  - One per listed iPhone and iPad screen, each orientation (`views.LaunchScreens`), drawn on first request and cached.
- **Colours:** `background_color` and `theme_color` are the canvas, `#050507`.

## 5. Controls: size families

Every interactive control belongs to one family per size. The family sets height, padding, label style, glyph size and gap. A view picks a family through the component's `Size` prop, never by writing a height.

### 5.1 Family tokens (all **new** except where named)

| Token | Touch | Pointer | Meaning |
| --- | --- | --- | --- |
| `--hit-min` | 44px | 28px | Minimum hit region (§5.10) |
| `--ctl-h-mini` | 28px | 24px | Mini: inline, inside dense rows only |
| `--ctl-h-sm` | 36px | 28px | Small |
| `--ctl-h` | 44px | 34px | Regular (the default) |
| `--ctl-h-lg` | 50px | 44px | Large: a sheet's or empty state's single call to action |
| `--ctl-px-sm` / `--ctl-px` / `--ctl-px-lg` | 14 / 20 / 24px | 12 / 16 / 22px | Horizontal padding of a labelled capsule |
| `--ctl-fs-sm` / `--ctl-fs` / `--ctl-fs-lg` | 15 / 17 / 17px | 13 / 14 / 15px | Label size (Control small / Control / Headline) |
| `--ctl-icon-sm` / `--ctl-icon` / `--ctl-icon-lg` | 16 / 20 / 22px | 14 / 16 / 18px | Glyph size |
| `--ctl-gap-sm` / `--ctl-gap` / `--ctl-gap-lg` | 4 / 6 / 8px | 4 / 6 / 8px | Glyph-to-label gap |

**Why these heights:**

- **Touch regular is 44**, Apple's default target *(HIG)*.
- **Touch large is 50**: iOS's large prominent buttons are about 50pt tall *(measured; Apple does not publish iOS control heights, HIG Buttons gives them only for visionOS)*.
- **Pointer regular is 34**, between macOS's regular control and an iPad pointer target. A 28px-tall regular control in a 1440px browser reads as cramped. 34 also matches the pointer field height, so a field and a button in one row line up.

### 5.2 Buttons (`.group\/button`, i.e. `[data-slot="button"]` and every trigger spread onto a button)

| Family | Vendored size | Height | Padding-x | Label | Glyph | Shape |
| --- | --- | --- | --- | --- | --- | --- |
| mini | `xs`, `icon-xs` (`.h-6`, `.size-6`) | `--ctl-h-mini` | 10 | Caption 1 600 (12) | 12 | capsule or circle |
| small | `sm`, `icon-sm` (`.h-8`, `.size-8`) | `--ctl-h-sm` | `--ctl-px-sm` | `--ctl-fs-sm` 600 | `--ctl-icon-sm` | capsule or circle |
| regular | `default`, `icon` (`.h-9`, `.size-9`) | `--ctl-h` | `--ctl-px` | `--ctl-fs` 600 | `--ctl-icon` | capsule or circle |
| large | `lg`, `icon-lg` (`.h-10`, `.size-10`) | `--ctl-h-lg` | `--ctl-px-lg` | `--ctl-fs-lg` 600 | `--ctl-icon-lg` | capsule or circle |

- **MUST:**
  - an icon-only button is a circle with width equal to height;
  - a labelled button is a capsule;
  - a content cell drawn as a button (`.h-auto`: guide programmes, poster tiles) is a rounded rectangle at `--radius-sm`.
- **MUST:** the family sets the label size, whatever the variant. Today a regular touch capsule's label is 17 in the hero and 15 in "Edit" and "Add" (§15, item 5).
- **MUST:** one prominent (`default`, gold) button is visible per view. The bar for a second one is very high *(HIG: "Keep the number of prominent buttons to one or two per view")*.
- **MUST (2026-12-08, round 2):** an item page's bar has one rule for every kind (movie, series, artist, album, author, book, comic, audiobook, and since 2026-12-09 the episode and the issue, `rowSearchFirst`). Search is the tinted capsule only while the item is monitored and lacks a wanted file (`cards.LeafWanted` and a library status of missing; a container counts a monitored child missing). Otherwise Refresh & Scan leads as a gray glass capsule and Search is a row of the "…". The "…" is the bar's only other menu.
- **MUST:** in a sheet's navigation bar, Cancel is a plain button at weight **400** and the confirming action is **600** (Apple's convention). This is the one allowed exception to buttons being 600.
- **MUST:** a mini button is not used on touch as a standalone target. Mini exists for dense desktop rows. On touch it renders at `--ctl-h-mini` (28, Apple's iOS minimum *(HIG)*) and takes the §5.10 hit extension.

### 5.3 Text fields, search fields and pop-ups

| Control | Hook | Height | Padding | Value text | Radius | Glyph |
| --- | --- | --- | --- | --- | --- | --- |
| Text field | `[data-slot="input"]`, `[data-slot="input-group"]` | `--field-h` **(new)** = `--ctl-h` (44 / 34) | 0 12 | Control 400, but **17px touch** so iOS does not zoom (it zooms under 16) | `--field-r` **(new)** = 12 / 10 | n/a |
| Small field | `[data-size="sm"]`, the sidebar search | `--ctl-h-sm` (36 / 28) | 0 10 | Control small 400 | 10 / 8 | n/a |
| Textarea | `[data-slot="textarea"]` | min 88 | 10 12 | Control 400, `--lh-body` | 12 / 10 | n/a |
| Search field | `input[type=search]`, `[data-search-field]` | `--field-h` | start 36 / 32, end 12 | Control 400 | capsule | `search` at `--ctl-icon-sm`, inset 12, `--label-2` |
| Large search (page's primary control, Add) | `[data-search-field="large"]` **(new)** | 44 / 44 | start 40, end 12 | Control 400 | capsule | `search` at 18, inset 14 |
| Pop-up button | `[data-slot="select-trigger"]`, `select[data-segment-select]` | `--field-h` (in a segmented position: `--seg-h`) | 0 10 0 12 | Control 400 (600 when it stands in for a segmented control) | as a field (capsule in segment position) | trailing `chevrons-up-down` 14, `--label-2` |

- **MUST:** a field, pop-up and button that share a row share one family height. Today pointer fields are 34 in Channels and 36 in Settings (§15, item 9).
- **MUST:** a field's line-height is its style's leading (22 / 20), never 20 for a 17px value.
- **MUST:** a read-only value is text (Body, `--label-2`), not a disabled input. One exception: a record the server refuses every change to (a built-in quality profile, R3-settings-5) is a `SheetDetails` sheet ("Done", no Save, no Delete row) whose groups' fields sit in a `<fieldset disabled>` each (one per group, so its sections still open and close), and no label carries the required marker.
- **One required marker (2026-12-08, R3-settings-6):** every editable required field's label ends in the same element, `<span data-required-mark class="text-destructive" aria-hidden="true">*</span>` (`views.requiredMark`): Name and Namespace as Protocol, Path, Kind and Host. A read-only field carries none. **Required only where its block applies (2026-12-14, R6-settings-1, -2):** a control is required (the `required` attribute, the marker, `aria-required` on a pop-up row) only when its CRD field is required and every object between it and the spec root is required too; a row of a row list counts as the root (it exists because the person added it). A field the kind draws only while a condition holds (`forms.Kind.Only`) keeps its own requirement, since it is drawn, and so checked, only while its block applies: a torrent proxy's Host and Port appear, required, once a proxy type is chosen. So the anime defaults' profile, the usenet autoscale limits, a video profile's audio languages and an IPTV provider's Plex guide are optional, as their forms' `Ensure` drops an unfilled block; the unset presentation follows the same effective value.
- **A built-in record is a record to read (2026-12-13, R4-settings-2):** its sheet is titled by the record's own name with the subtitle "Built-in Quality Profile", its first group's footer states "Built-in profiles cannot be edited.", every control in `[data-read-only]` is disabled (the vendored Switch gets `Disabled`, row templates too; a CSS backstop sets `pointer-events: none` on its switches) and drawn at opacity .5, and field help is not drawn. Done, Escape, Back and the scrim close it without asking.
- **A pop-up's value ends in an ellipsis (R4-item-video-1):** `[data-slot=select-value]` may shrink (`min-width: 0`, `overflow: hidden`, `white-space: nowrap`, `text-overflow: ellipsis`), so the chevron never slices a glyph; every `selectcomp.Select` passes `Items`, so a closed pop-up reads its option's label, never its value (the album Release's unset option reads "Automatic").
- **A Name field in the person's words (R4-collections-users-7):** an add form's Name placeholder is "Required" and its help (Footnote, `--label-2`) "Lowercase letters, numbers and hyphens. It cannot change later."; an edit's read-only Name has neither. A check group and a map are group rows with the field's .75rem inset; a row list (a list of objects) is not: it is one inset group per item (§4.5.4).
- **Field edges at increased contrast (R4-lens-input-5):** under `prefers-contrast: more` an input, input group, textarea, pop-up, picker field and an unchecked switch's track take `inset 0 0 0 1px var(--label-3)`; a refused field's 2px red inset still wins. **Focused, it keeps the edge and adds the halo** (2026-12-14, R5-carried-review-00e-1): `inset 0 0 0 1px var(--label-3), 0 0 0 3px var(--tint-ring)`, for a field at `:focus-visible` and an input group at `:has(:focus-visible)`. Four controls swap the edge for edge plus halo when focused: an input, a textarea, a pop-up's trigger (`select-trigger`) and an input group (`:has(:focus-visible)`); only they leave the edge rule (`:not(:focus-visible)`), so it never takes their halo away. A picker field (`[data-picker-field]`) and an unchecked switch keep the edge at `:focus-visible` and show their own focus ring beside it (2026-12-14, R6-carried-review-f4f-5). The edge is the field's, never an inner control's: an input group's control and the bottom bar's search (`[data-bottom-search] input`), inside a capsule with an edge of its own, take none.
- **One unset presentation (2026-12-08, R3-settings-14):** an optional pop-up with nothing chosen reads "None", its first option, as a value reads; a required one has no such option and reads "Choose…" in `--label-3`. No "—". A long choice's pop-up row and its Picker follow the same rule (§4.5.4).
- **A row-list's new row (R3-settings-13):** after Add, the row is scrolled into view inside the sheet's body (`block: nearest`, smooth unless reduced motion), then its first field takes the focus (R5-settings-5), so both fields stand above the sheet's foot; an item of a list of objects focuses its title field (its Name) instead, so its header follows the typing (R6-owner-tiers). A map row (key/value) under 30rem of sheet (§4.5.4, the one threshold) stacks: the key on a line with Remove trailing it, the value the line under it; from 30rem the key takes 40% and the value 60%. **A map row is a row of the platter (R5-settings-5):** `padding-block: .5rem`, the group's hairline between consecutive rows, and its two fields named by the map's columns: `forms.Control.KeyLabel` and `ValueLabel` are each field's placeholder and `aria-label` ("Key" and "Value"; a download client's category folders are "Kind" and "Folder", the label "Category folders"). **Remove names its row (2026-12-14, R6-settings-6):** every `[data-remove-row]` of a map is `aria-label` "Remove row {n} of {field label}" ("Remove row 2 of Category folders"), n counted from 1 in its `[data-rows-list]`; settings.js sets it when a form lands and after every Add and Remove, so the rows renumber. The visible word stays "Remove". An item of a list of objects reads "Remove", trailing its header, and is named "Remove tier {n}, {its name}" (R6-owner-tiers; the server names it too, so it reads right before the script runs), renumbered the same way with its header.
- **The keyboard fits the data (R5-settings-3, HIG Entering data):** `forms.Entry` on each control, drawn by `views.entryAttrs`. An identifier, path, address, key, cron expression, duration, pattern, tag, language code, one-per-line list or map key and value has `autocapitalize="none" autocorrect="off" spellcheck="false"`; a full web address (a `uri` Format, a pattern opening `https?`, a field named `...URL`) is `type="url"`, any other address-like field (`endpoint`, `server`, `logo`) `inputmode="url"`; an integer is `inputmode="numeric"`, a decimal `inputmode="decimal"`. Prose keeps the platform defaults: a channel's display Name, its Group, a tuner's friendly name (`forms.prose`).
- **A rule the form states is checked before submit (R5-settings-7):** the control carries an HTML `pattern` and its `data-invalid-message`; settings.js reads `validity` (pattern and type mismatch included), so a refusal draws the one Invalid style below, opens its section and takes the focus. A schema `Pattern` is emitted as the CRD states it (`forms.HTMLPattern`: `^`/`$` dropped, since the attribute matches the whole value; a side left open gains `.*`; a class's `-`, `|` and brackets escaped for the browser's `v` flag). Where the CRD has none: Name `[a-z0-9]([a-z0-9\-]{0,61}[a-z0-9])?` (add only), a root folder's path `/data/media/.+`, a cron field five fields or a descriptor (`@daily`, `@every 6h`), a duration `0` or Go units (`15m`, `1h30m`); a `type="url"` says "Use a full address, like https://example.com."
- **Invalid (2026-12-08, R1-settings-6): one style for every control, never the browser's bubble.**
  - Every settings form (`[data-settings-form]`) is `novalidate`; `ui/static/settings.js` checks each control at submit (capture, before htmx) and stops a refused one.
  - Each refused control gets `aria-invalid="true"` on what the person sees: a select's `[data-slot=select-trigger]` for its hidden input, a pop-up row (`[data-picker-field]`) for its input, a switch for its checkbox, else the control. It draws `box-shadow: inset 0 0 0 2px var(--red)` inside its own shape (a field keeps `--field-r`), its border transparent; there is no halo and nothing else turns red.
  - Under the field: `<p data-invalid-message class="text-footnote">` in `--red-text`, holding the control's `data-invalid-message` when it has one (a pop-up: "Choose one.") else the app's own sentence for the refusal, never the browser's `validationMessage` (one voice whatever the browser's locale, 2026-12-14, R6-settings-5): a missing value "Enter a value." ("Choose one." for a choice); a number out of range "Use a number from {min} to {max}." (one bound: "Use a number of at least {min}." or "Use a number no more than {max}."); a fraction where a whole number is wanted "Use a whole number."; text in a number field "Use a number."; a `type="url"` mismatch "Use a full address, like https://example.com."; any other mismatch "Check the format.". Its id is added to the control's `aria-describedby`. From 30rem of sheet (§4.5.4, the one threshold) it sits in the control's column.
  - The first refused control's collapsed section opens, the control scrolls to the middle of the sheet's body (smooth; at once under reduced motion) and takes the focus. The scroll waits until the control has a box (a frame at a time, at most 20, R6-settings-1), and a control more than one body height away is reached at once to within one body height, the rest gliding, so it stands in the body's visible rect within 800 ms. Typing in it or a new choice takes its mark and message away.

### 5.4 Switch (`[data-slot="switch"]`, `[data-slot="switch-thumb"]`)

**One switch per tier.** The shape is iOS 26's Liquid Glass switch: a wide track with a capsule knob.

| Token **(new)** | Touch | Pointer |
| --- | --- | --- |
| `--switch-w` × `--switch-h` | 63 × 28 | 45 × 20 |
| `--knob-w` × `--knob-h` | 37 × 24 | 26 × 16 |
| inset | 2 | 2 |
| knob travel | 22 | 15 |
| knob while pressed | 52 × 36 clear Liquid Glass capsule, overflowing the track, centred on the knob (§9.3) *(measured)* | 37 × 26, the same |

- **Touch geometry:** iOS 26 UISwitch measures 63×28 pt with a 37×24 knob *(measured; see [liquid-glass-electron #3](https://github.com/CharlExMachina/liquid-glass-electron/pull/3) and [Spenders #86](https://github.com/Ziadk7474/Spenders/pull/86); 51×31 before iOS 26)*.
- **Pointer geometry:** the same 2.25 aspect ratio, scaled to the macOS small-control height.
- **MUST:**
  - `[data-size="sm"]` has **no effect** on either tier;
  - the off track is `--fill-1` and the on track is `--tint` *(HIG: "you might want to use your app's accent color")*;
  - the knob is white with `--shadow-1`;
  - the switch has a 44 hit region on touch (§5.10).
- **MUST:** a switch appears only **in a list or form row** *(HIG iOS: "Use the switch toggle style only in a list row. Outside of a list, use a button that behaves like a toggle")*. Outside a row, a boolean is a filter chip (§5.7).
- **SHOULD:** in dense desktop tables (Hubs, Collections, Channels) the switch stays the pointer switch. Apple's macOS "mini switch in a grouped form" rationale *(HIG Toggles)* is served by the pointer size already.

### 5.5 Checkbox and selection mark

| Control | Hook | Size | Shape | On state |
| --- | --- | --- | --- | --- |
| Selection mark (Select mode) | `[data-select-box]`, `[data-channel-select]` | 22 / 18 | circle, 1.5px `--label-3` ring | `--tint` fill with an `--on-tint` check |
| Checkbox (pointer forms only, rare) | `[data-slot="checkbox"]` | 16 | `--radius-xs` (5) | `--tint` fill with an `--on-tint` check |

- **MUST:** a boolean in a form is a switch row. A checkbox stays only where macOS would keep one: a hierarchy of sub-options under a switch *(HIG Toggles)*.
- **MUST:** the selection mark has a 44 hit region on touch.
- **A library card's mark is always laid out** (2026-12-09, R3-grids-video-5): no element of its own but the card's `::after`, the ticked check its `::before` (2026-12-31); `opacity: 0; visibility: hidden` at rest, `opacity: 1; visibility: visible` while `#library-page[data-selecting]`, fading over `--dur-2 --ease-out` (at once under Reduce Motion). Entering or leaving Select changes paint, never a card's geometry. Select holds the art still (no lift, no tilt) by a rule on the art, never on the card: on the card it restyled all 1,295 cards of a filled Movies at each toggle, about 60 of the toggle's 90 ms of style; the art of a card off screen is not styled until it is drawn (`content-visibility: auto`).

### 5.6 Segmented control (`[data-slot="tabs-list"]`, `[data-slot="toggle-group"]`, `[data-section-strip]`)

| Token **(new)** | Touch | Pointer |
| --- | --- | --- |
| `--seg-h` (track) | 36 | 32 |
| `--seg-item-h` (segment) | 32 | 28 |
| track padding | 2 | 2 |
| `--seg-px` | 14 | 14 |
| label | Control small 600 (15) | Control small 600 (13) |
| line-height | `--lh-control-sm` | `--lh-control-sm` |

- **MUST:** a segment's line-height is the style's. Today section-strip links compute 22.5 while tabs compute 20 (§15, item 17).
- Counts inside a segment are plain text: `--label-2`, tabular, 6px after the label, no capsule.
- A range picker's out-of-band swap is `hx-swap-oob="morph"`, so the segment pressed keeps the focus (2026-12-08).
- When a filter control overflows its container, it becomes a pop-up button at `--seg-h` (design spec §3.3). A section strip scrolls instead.

### 5.7 Filter chip (a toggle button, `[data-chip]` **(new hook)**, today `label[data-slot]` in Channels)

| Token | Touch | Pointer |
| --- | --- | --- |
| `--chip-h` **(new)** | 32 | 28 |
| padding-x | 14 | 12 |
| label | Control small 600 | Control small 600 |
| off | `--fill-3`, `--label-1` | same |
| on | `--tint-fill`, `--tint` label | same |

- **MUST:** a chip is a capsule, has a 44 hit region on touch, and exposes `aria-pressed`. It never contains a checkbox.

### 5.8 Badge (`[data-slot="badge"]`)

- **Size:** 20 tall on both tiers, padding-x 8, Caption 1 600 (12/16, centred in 20), capsule, glyph 12 with a 4px gap.
- **MUST:**
  - a badge marks **state**, never data;
  - a badge is never interactive;
  - tone comes from the status roles (§10);
  - the gold tint never fills a badge.
- **SHOULD:** use at most two badges per row.
- **Exception (the owner, 2026-12-30: "for items like EPUB (format), the KiB count, indexer source, etc - it might look better to use shadcn-templ's badge component"):** in an interactive search's rows (§7.2) the six facts a release is chosen by are badges, data and more than two to a row: the format or quality filled (`secondary`), the size, the score, the indexer, the protocol and the release group outlined (`outline`). They are the vendored badge untoned, never a status role's colour, and no other row prints data as badges.
- **Amended the same day (the owner: "The badges should be colored/styled based on the information they hold. So EPUB and AZW3 would be styled the same as the format. Score should contain just the score number and a relevant icon"; the designer's mapping):** in those rows a badge is drawn by the **kind** of fact it holds, never by its value, the stylesheet's by `data-fact`.
  - **Two hues to a row and no more**, on the two facts with a small fixed vocabulary: the format or quality `color-mix(in srgb, var(--indigo) 16%, transparent)` under `--indigo-text`, the protocol `color-mix(in srgb, var(--purple) 14%, transparent)` under `--purple-text`. Indigo and purple are clear of every status role and of the gold tint; teal and mint sit by green, cyan by blue, brown by gold, pink by red, so none of those is a fact's.
  - **The rest are told apart by fill and outline:** the size and the score on `--fill-3` in `--label-1`, the indexer on `--fill-3` in `--label-2`, the release group an outline (`--separator-strong`) in `--label-2`.
  - **The score** is a 12px `gauge` and its number, no plus and a true minus ("−5"), the word "Score" for a screen reader alone. A score of nothing or less is `--label-2`, in the badge and in the table's column alike; it is a rank and no state, so never red or green.
  - **Measured** (2026-12-30, Chromium, the pixels behind each badge on a phone's sheet and a desktop's page): the least contrast is 5.4:1 (the indexer), the indigo 6.8:1, the purple 7.2:1.
- **One casing (the owner, 2026-12-30: "The badge text should also be the same casing - so probably lowercase (except for something like MiB or KiB which needs the casing preserved)"):** in those rows, list and table, every badge is drawn in lower case (`text-transform`), but the size and the score, whose units carry meaning ("MiB", "1.25M"). The text is its source's: a name or a token written otherwise ("NTb", "MyAnonamouse", "WEBDL-1080p", "EPUB") keeps its own casing as the badge's `title`, since a browser may copy and announce what is drawn. Text that is no badge keeps its casing, the table's indexer too. The designer's note, once: lower case is not Apple's habit in a capsule, which keeps a name as its owner writes it; one casing still beats a mix, and the alternative, should this be undone, is source casing, never capitals.
- **A score from ten thousand has a short form** for the list under 40rem: three significant figures and a unit ("1.25M", "−10K"), the number in full as the badge's `title`; from 40rem and in the table it is whole. The list is in the rank's order already, and "1,250,300" is a third of a phone's row.
- **A badge's text is cut inside it** (`[data-badge-text]`, an ellipsis) only when its line is full, and only a name's: the format or quality, the indexer, the group. The size, the score and the protocol are never cut.

### 5.9 Menus (`[data-slot$="-content"]` menus, `[data-slot$="-item"]`)

- **MUST (2026-11-28):** one menu family for every dropdown, menubar menu, "…" menu, select list and the find's results: panel padding 6, items at `--menu-item-h`, `--menu-item-r` and `--menu-item-px`, Control size at weight 400.
- **MUST:** one leading column. Every select's items, and every item and label of a menu in which any item has a check or a glyph, keep 20px at the leading edge; checks and glyphs both stand in it, so every title starts at one x.
- An item that opens a sheet or asks for confirmation ends in "…", and the menu closes before the sheet opens. A label says what the row does and to what (the album's rows read "Preview Rename…" and "Rename Artist's Files": they rename the artist's folder), and every row's label sits in a `span.flex-1`, so the ellipsis rule applies to all of them. A destructive item is last, in red, after a separator.
- An item page's "…" is a dropdown menu whose rows drive what stands beside the menu: a hidden form (`data-submit-form`) or a sheet or alert (`data-open-dialog`), never a sheet nested in the menu.
- **MUST (2026-12-13, R3-lens-input-8):** an exclusive choice is the vendored radio group (`menubar.RadioGroup` / `RadioItem`: `menuitemradio`, `aria-checked`, exactly one checked a group), never plain items with a check drawn for the eye: the poster sizes, and the library's Sort and Filter presets (`views.viewChoices`, `data-view-choices`). A view choice is controlled (the check moves with the page it brings), carries its swap (`hx-get` into `#library-page`, its URL in `data-href`), and closes its menu at the choice (library.js, by the vendored dismissal's Escape, so the focus goes back to the trigger). No second role is added to a vendored item.

| Token **(new)** | Touch | Pointer |
| --- | --- | --- |
| `--menu-item-h` | 44 | 32 |
| item padding | 0 12 | 0 10 |
| item label | Control 400 | Control 400 |
| item glyph | 20, leading, gap 12 | 16, leading, gap 10 |
| menu padding | 6 | 6 |
| menu radius / item radius (`--menu-r` / `--menu-item-r`, every menu: dropdown, menubar and its submenus, select, context menu and its submenus; 2026-12-13, R4-overlay-B2, R4-lens-bottom-6: the context menu took 14 on touch) | 18 / 12 (concentric: 18 − 6) | 14 / 8 (14 − 6) |
| separator | hairline `--separator-strong`, margin 6 4 | same |

- **MUST:** a destructive item is last, after a separator, in `--red-text`, glyph included.
- **MUST:** the menu is at least 200 wide, at most 280; a select's list 200 (or its trigger's width) to 320. A row's label is one line with an ellipsis when it is too long (a select's item text; a menu label in a `span.flex-1`); only a row that opens a sheet or asks first ends in "…" (an item page's "Interactive Search…", "Edit…", "Delete…"), and the glyphs stand in one leading column (the Links "More" menu draws every brand mark at 16 x 16, `object-contain`, so every title starts at one x; R3-overlay-B3, 2026-12-13).
- **MUST (the safe frame, 2026-12-08):** every anchored popup (select, menu, context menu, popover, tooltip) is placed inside a collision frame: top `sat + 8`; left and right `max(8, sal / sar)`; bottom `8 + max(sab, the height of whichever tab bar, bottom bar or bulk bar shows)`. It flips to the roomier side, is capped to the frame (`--available-height`) and scrolls inside itself with overscroll contained (a popover only when capped). It never sits under the status bar, over the tab bar or in the home-indicator band. The frame is measured again after every position, so a rotation refits an open popup; a popup whose anchor has left the screen closes. `ui/static/portals.js` gives the frame by wrapping the vendored `useAnchorPositioning`; the components stay vendored.
- **MUST (2026-12-14, R5-lens-bottom-1): an open popup holds the page still at every input; the touch that closes it moves nothing.** A menu, a select, a context menu and, on a coarse pointer, a popover lock the page's scroll while open (the vendored lock; portals.js asks the vendored `useAnchoredPopupScrollLock` for a mouse open's lock on a touch open too, and takes the lock for a popover while its popup is `data-open`). A lock let go while a finger is down waits for the lift and 150 ms more (a swipe's fling runs past the lift), so a swipe beside an open Sort menu closes it and scrolls nothing (it scrolled 335 to 1,159 px). The dismissal is unchanged, nothing stops a touch (the long-press menu still consumes its own lift, §4.5.7), and on a fine pointer the popover keeps closing as the page scrolls.
- **A poll never closes what the person opened** (2026-12-14, R5-activity-dashboard-2): a list poller's answer (Activity's, the Dashboard's summary) that lands while a row's menu, popover or context menu is open is dropped whole, and one poll follows within a second of the last float's close (dashboard.js).
- **MUST (a popover on a phone, 2026-12-13, R4-overlay-B2, R4-activity-dashboard-4):** under 40rem a popover is no wider than the safe frame, `max-width: calc(100vw - max(8px, --sal) - max(8px, --sar))` (`--sal` / `--sar` are the side insets), so its two side gaps are equal (8 and 8, not 8 and 24); Activity's row Details (`[data-row-info-content]`) takes the frame's whole width there.

### 5.10 Hit regions

- **MUST:** a control drawn smaller than `--hit-min` extends its hit region invisibly, on every tier, through a pseudo-element; the drawn control never grows (the one exception is the glass pill's icon segments on touch, below). There are three kinds, each one list in `ui/static/input.css` with one selector per line, so a later change adds a line (2026-12-08, round 2):
  - **(a) Standalone controls extend on both axes, centred:** `content: ""; position: absolute; left: 50%; top: 50%; translate: -50% -50%; width: max(100%, var(--hit-min)); height: max(100%, var(--hit-min))`. The list: `.group/button`, `[data-slot="button"]` (an anchor drawn as a button), `[data-slot="toggle"]`, `switch`, `checkbox`, the dialog, popover and dropdown-menu triggers, `[data-select-box]`, `[data-select-toggle]`, `[data-chip]`, `[data-channel-select]`, `[data-action]`, `[data-inspector-toggle]`, `[data-clamp-more]`, `[data-see-all]`, the hero's provider marks, and (round 2, overlay-B4) `[data-slot="collapsible-trigger"]` (a settings section's header: since R3-settings-10 one button holding the title and the chevron, a drawing), `[data-picker-link]` (Channels' guide and stream links), `[data-add-in-library]` and a user's name link (`[data-user] [data-slot="item-title"] > a`), and (R3-content-B3, 2026-12-13) `[data-links-more]`, `[data-select-all]`, `[data-select-row]` and `a[data-imageset-source]`, and (R3-content-B2) `[data-channel-select-all]` (Channels' Select All circle in the head), and (2026-12-14, R6-carried-content-B4-regression-2) `a[data-issue-title]` (a comic's issue title, also in list (c)). The selection bar's circles are `--hit-touch` (44 on every tier), never `calc(3.25rem - 8px)` and never `--hit-min`, which is 28 on the pointer tier. A control's own `min-height` never stands in for a line of this list (`[data-add-in-library]` lost its `2.75rem`).
  - **(b) Controls side by side extend vertically only** (`width: 100%; height: max(100%, var(--hit-min))`): tabs and toggle-group triggers, the tablet tab bar's links, menubar triggers, the `.glass-pill` segments, `details > summary`, `[data-series-link]`, `[data-artist-link]` and `[data-parent-link]` (the season page's link to its series), and (R3-content-B3) `a[data-season-link]`, `a[data-author-link]`, `a[data-comic-link]` and the tablet drawer's brand link `a[data-brand]`; each is also in the position list (c).
  - **(c) `position: relative` is written only through** `:where(<list>):not(.absolute, .fixed, .sticky, [data-card-link])`, so a control that is already positioned keeps its position. Where an element's `::before` already draws something (the " · " separators of `[data-hero-meta] > *`, `[data-episode-meta] > * + *`, `[data-add-meta] > * + *`, `[data-track-file] > * + *`), its hit region is `::after`; one element never carries two. From each control's centre, `elementFromPoint` at 21 px each way lands on the control itself.
  - **(d) A link that clips its own text** (an ellipsis is `overflow: hidden`, which would clip a pseudo-element too) carries its region as padding: `padding-block: max(0px, (var(--hit-min) - 1lh) / 2)` with the same negative `margin-block`, and `position: relative` so it stands over the line under it (`a[data-row-title]` on Activity, the Dashboard's row titles). A native `<select>` takes no pseudo-element either: `select[data-segment-select]`'s region is a transparent border to the minimum, given back by a negative margin, its capsule the padding box.
  - **Table titles on touch are stretched links** (R3-content-B3, 2026-12-13; the episode row's rule, 2026-12-08): on the touch tier (`not ((hover: hover) and (pointer: fine))`) `a[data-album-title]` and `a[data-book-title]` (an artist's albums, an author's books) and `a[data-row-title]` (Activity's rows) draw their `::after` at `inset: 0` over the `tr` or the row (`position: relative`), so a press anywhere on the row opens it; the row's own controls (`button`, other links, popover and menu triggers) stand at `z-index: 1` above it; the link is inert while selecting (`--select-pass`). Activity's title drops rule (d)'s padding there, and the pointer tier keeps the title alone and every drawn control where it was.
  - **Prev and Next on touch** are drawn at `--hit-min` (44) each with 8 between them (the 1px rule included), so neither region lands on the other; the pointer tier keeps the 40 circles.
  - **The Select bar stands above the table under it** (`[data-select-bar] { position: relative; z-index: 1 }`), so the Select toggle's 44 region is not taken by the first row or head that comes later in the stacking order. A hit region that a neighbour takes is fixed at the ancestor, never by growing the control.
  - **No control sits in a visually hidden header** (2026-12-13, R4-content-B5, R4-carried-item-video-8): a table's Select All is the toolbar group's visible capsule (§4.5.3), not a mark in its head, which on the season page was `sr-only`, so no sighted reader had it. The head's first cell names the column for a screen reader alone.
  - **A list's selection mark answers on 44** (2026-12-13, R4-content-B5, R4-collections-users-3): `[data-select-scope] [data-select-mark]::before` is a centred square of `max(100%, var(--hit-min))`, as the table rows' circles have; the mark is `display: none` at rest, so the region takes the pointer only while the list selects (Collections, Import Lists, the Settings categories). Channels' circle on the table tier stands over the faded switch and the row's link while selecting (`z-index: 2`, as a phone's does), so its checkbox's 44 is its own.
- **One hit pseudo-element per control** (2026-12-08): the region is `::before`; where `::before` draws something it is `::after`; never both. A truncating link (d) or a native select has none.
- **MUST (2026-12-08, round 2): nothing clips a hit region.** Where an ancestor's overflow would clip one, the ancestor makes room or stops clipping; never `overflow-clip-margin` (Safari ignores it).
  - **A scroller makes room:** a segmented list (`tabs-list`, `toggle-group`, the section strip) scrolls (`overflow-x: auto`), so it is padded on the block axis to the minimum, `padding-block: max(0px, (var(--hit-min) - var(--seg-h)) / 2)` (4 on touch, 0 on the pointer tier), with the same negative `margin-block` (in the components layer, so a view's own margin utility still wins); its track is its content box (`background-clip: content-box`) and its segments keep their 2 px inset by their own margins, so nothing drawn moves. A tab panel after a list, and the content under a list that ends its header, stand that pad further away, so a row title's region (d) below never meets a segment's.
  - **An ancestor that only rounds its own background stops clipping:** a grouped list (`[data-grouped]`, its first and last rows taking its corners for their hover fill), a settings sheet's section card (it draws nothing), a user row's title (`overflow-x: clip`, so the name keeps its one line).
  - **A stretched row link stays under the row's controls:** a season row's Monitor is `z-index: 1` over the season link's `::after` (it took every press on the circle, so a tap on Monitor opened the season).
- **The pitch is the minimum (2026-12-08):** two small controls side by side stand at least 44 centre to centre, so their regions meet at the gap's middle and never overlap: a row's two action circles (36 + 8, their joined group's borders dropped, so each region centres on its circle), the season row's two searches on touch (36 + 8) and an issue row's two searches on touch (`[data-issue-actions]`, the same `column-gap: calc(var(--hit-min) - var(--ctl-h-sm))` as `.season-header > [data-slot="item-actions"]`), the selection bar's 44 circles at gap 0 (§4.5.3), the toolbar group's segments (§4.5.1, a 49 pitch).
- **On touch no mini control stands alone** (§5.2): a settings row's Remove is drawn in the small family (36), as its Add is, never 28; the pointer tier keeps 24.
- **The glass pill on touch** (iOS 26's grouped toolbar items are 44 wide): inside `@media not ((hover: hover) and (pointer: fine))` each segment of a `.glass-pill` has `min-width: var(--hit-min)`; its lens stays 8 under the pill's height, 36 in a 44 capsule (in a bar `calc(var(--toolbar-ctl-h) - 8px)`, `--toolbar-ctl-h` being 44px on touch and 40px on the pointer tier, §4.3), and its hit region covers the pill's 4 px padding (rule b). The pill of Filter, Sort and Options grows from 120 to 144 wide on a phone; nothing else changes.
- **An episode row is one target on touch** (the pointer tier is unchanged): the row (`tr[data-episode]`) is `position: relative` and its title link's `::after` is `inset: 0`, so a press anywhere on the row opens the episode, like an iOS cell with a disclosure chevron. The chevron is a drawing (`<span aria-hidden="true">`), never a second link. What is interactive in the row (the select mark) is `position: relative; z-index: 1`; while `[data-selecting]` the stretched link is `pointer-events: none`, so the press selects the row.
- **The Links cell (2026-12-08, round 2)** reads the same on every kind: three provider links inline, then "More" (`data-links-more`), a text pull-down in the tint with `chevron-down` (the vendored dropdown) holding the rest. No pill repeats the label "Links". A discography heading is its label alone ("Albums", "EPs"); the count stays an attribute.
- **A wrapping link** in the Information grid's Links cell is, on touch, `inline-flex; align-items: center; min-height: var(--hit-min)`, so wrapped lines stand 44 apart; it draws no fill, so nothing visibly grows.
- Two extended targets **MUST NOT** overlap. Where two small controls sit side by side, the gap between them is at least `--hit-min` minus their size, or the pair sits in a group whose own size meets `--hit-min`.
- **Drawn under 44 on touch, each with a region that meets `--hit-min`** (measured 2026-12-08 on phone-app; `elementFromPoint` 21 px each way from the centre lands on the control): a download's Pause and More circles 36, the season row's Monitor, Search and Interactive Search circles 36, switches 63×28, segmented triggers 32, row titles 22. The Channels "…" is gone (a row opens its sheet; Select is the toolbar's). The settings disclosure headers and a book's "Show N editions" are drawn 44 tall; a settings section's header is one such button, its title and its chevron (an `aria-hidden` drawing) inside, with `aria-expanded` and `aria-controls`, one tab stop a section (2026-12-08, R3-settings-10: the separate 18-px "Show or hide" chevron button is gone). (§15 item 4 keeps the audit as it was.)
- **The touch census** (`s.invariants()`, small-touch-target) also counts a control partly under a fixed bar (the tab bar, Channels' search bar) or behind an open sheet, whose test points land on the bar or the sheet: a press there is the bar's, as it should be. Scrolled clear, each passes.

---

## 6. Icons (symbols)

The UI draws lucide glyphs, which stand in for SF Symbols. Their geometry is a 24-unit viewBox with a stroke.

### 6.1 Weight

Apple matches a symbol's weight to the adjacent text *(HIG SF Symbols)*. In lucide, weight is `stroke-width` in viewBox units:

| Adjacent text weight | `stroke-width` | Token **(new)** |
| --- | --- | --- |
| 400 or 500 (rows, sidebar, menu items, inline text) | 1.75 | `--symbol-regular` |
| 600 (button labels, segment labels, toolbar) | 2 | `--symbol-semibold` |
| 700 (titles) | 2.25 | `--symbol-bold` |
| Empty-state illustration (44px) | 1.5 | `--symbol-light-large` |

- **MUST:** the theme sets `stroke-width` by context. Views never set it, and no value outside the table appears.

### 6.2 Size

The glyph is about 1.15× the label's font size, rounded to the size set:

| Allowed glyph sizes (px) | 12 | 14 | 16 | 18 | 20 | 22 | 24 | 28 | 44 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Tailwind | `size-3` | `size-3.5` | `size-4` | `size-4.5` | `size-5` | `size-5.5` | `size-6` | `size-7` | `size-11` |

| Context | Touch | Pointer |
| --- | --- | --- |
| Badge, Caption line | 12 | 12 |
| Footnote line, chevron in a row | 14 | 12 |
| Small control | 16 | 14 |
| Regular control, toolbar circle, hero circle | 20 | 16 |
| Large control | 22 | 18 |
| Sidebar row | 22 | 18 |
| Tab bar | 24 | n/a |
| Icon tile (white on colour) | 16 in a 28 tile; 12 in a 20 tile | same |
| Row disclosure chevron (`chevron-right`) | 14, `--label-3`, weight 600 | 12 |
| Empty state | 44, `--label-2` | 44 |

- **MUST:** a glyph inside a control takes `--ctl-icon*` from its family through the theme. The view writes `@icon.Icon(name)()` with **no size class**.
- **MUST:** a glyph outside a control uses a size from the set. Today `size-[18px]` and `size-[22px]` appear: use `size-4.5` and `size-5.5`.
- **MUST:** an icon-only control's padding is `(height − glyph) / 2`, which the circle shape gives automatically: 44 − 20 = 12, 34 − 16 = 9, 28 − 14 = 7.
- **MUST:** the glyph-to-label gap is the family's `--ctl-gap*`.

### 6.3 Glyph tiles (`[data-icon-tile]`)

| Tile | Size | Radius | Glyph | Use |
| --- | --- | --- | --- | --- |
| regular | 28 | 7 (0.25 of the side, like Apple's Settings icons) | 16 white, stroke 2 | Leading media of a list row |
| small **(new)** | 20 | 5 | 12 white, stroke 2 | Beside a Footnote or Subheadline label: dashboard tiles, card headers |

- Today the dashboard draws 24 at radius 10 (§15, item 15).
- **MUST:** a tile's fill is a system colour token, never a palette step.

---

## 7. Lists and tables

### 7.1 Inset grouped list (`[data-grouped]`, rows `[data-slot="item"]`)

| Token | Touch | Pointer | Notes |
| --- | --- | --- | --- |
| platter radius | `--r-panel` 20 | 20 | One radius for every page-level platter. Today grouped lists are 14 (§15, item 7). |
| platter radius inside a sheet | 14 | 14 | `--radius-lg`. The sheet body is inset 24, so concentricity does not apply (the component round, 2026-11-28) |
| `--row-min` (one line) | 44 | 40 | Apple's default row height is 44 *(UIKit)*; our pointer rows are taller than macOS's (about 24) because web rows carry art and two lines. |
| `--row-py` **(new)** | 10 | 8 | Block padding |
| `--row-px` **(new)** = `--platter-pad` | 16 | 20 | **Both sides.** Today leading is 16 and trailing 14 (§15, item 12). |
| `--row-gap` **(new)** | 12 | 12 | Leading media to text; text to trailing |
| trailing gap | 8 | 8 | Between value, accessory and chevron |
| separator | hairline `--separator` | same | Inset to the text's leading edge (`--row-px` + media + `--row-gap`); none after the last row |
| hover / pressed / selected | `--pressed` on press | `--hover`, `--pressed`, `--tint-fill` | Fills, never borders |

- **MUST:** leading media centres on the row when the text is one or two lines; in a taller row it aligns its top with the title (the Sources rows).

**Leading media sizes:** icon tile 28; poster 40×60 at radius 6; square art 48 at radius 8; still 112×63 at radius 8; channel logo 32 on `--fill-4` at radius 7; avatar 40 (circle).

**Trailing order:** value, then status glyph, then the "…" (pointer, on row hover only), then the chevron. **MUST:** a row that opens something ends in a chevron; a row that does not, has none.

- **MUST:** a row whose whole surface opens something (a settings list's card, an Import Lists card, a season's header, a collection's row) is opened by one anchor, `data-row-open` (or its kind's own: `data-card-link`, `data-season-open`), whose hit covers the row, and the row rings inside when that anchor has keyboard focus (§13, item 2). A title anchor never carries `data-row-link`, which floats it over the row's leading art; in Select mode the row's press marks it and its anchor does not navigate (2026-12-14, R5-collections-users-1).
- **MUST:** a count in a row's words reads through `countOf` ("1 entry", "1,204 programmes"), never a bare `%d <plural>`; a season's search outcome reads "Searched: None approved" in `--label-2` when it approved nothing, and only a search that approved something is green (2026-12-14, R5-item-video-4).

**The Users list** (the owner and the designer, 2026-12-30: "the buttons go off the screen and do not fit nicely in the containers", "less margin on the left for managed users").

- **Under 40rem a row is an iOS list row:** one target, its editor (the name's link covers the row; the avatar is no target of its own), then the trailing "…" (a `--ctl-h-sm` circle, always drawn on touch) and the chevron. Its words are the name with the state's badge, then one line each in Footnote `--label-2`, cut at the row's width: who it is, the share in words ("3 libraries · Downloads · Live TV"), a restriction. Feature badges, the libraries' disclosure and the row's text buttons are not drawn there.
- **The "…" opens the list's one row menu** (§4.5.7; `users-menu`, `invites-menu`), which a long-press and a right-click open too: Edit (Edit Profile on the owner's row), Change Image…, then Remove… in red; an invite's is Copy Link, Edit, Delete…. Each item presses the row's own undrawn control, so an action has one implementation and its alert is the usual one.
- **From 40rem a row keeps its buttons,** badges and disclosure, as before.
- **A managed member starts where the owner does under 40rem** (the 40 px indent is spent on text there): the owner's platter groups them and "Managed" opens the member's second line. The hairline keeps to the text's leading edge. From 40rem the member's row starts where the owner's name does.
- **A restriction's line** joins the library types under one rule ("Movies, TV: only G, TV-G, TV-Y and 31 more") and names three of a list longer than four; the pointer's title and the editor have every one.
- **Add User** is a pull-down on the page's grouped controls (§4.5.1): Invite Plex User, Add Managed User. Add Managed User is a page, not a sheet (it holds the share's whole form): Name ("Required"), Restriction Profile (None, Younger Kid, Older Kid, Teen), the share, the profile, then "Add" and "Cancel".
- Guards: `TestAUsersRowIsOneTargetWithItsActionsInTheRowMenu`, `TestAPhonesUsersRowHidesTheButtonsTheMenuHolds`, `TestTheUsersPageOffersBothWaysToAddAUser`.

### 7.2 Tables (`[data-slot="table"]`)

| Token **(new)** | Touch | Pointer |
| --- | --- | --- |
| `--th-h` | 32 | 32 |
| `--td-min` | 44 | 40 |
| cell padding-x | 12; first and last `--platter-pad` | same |
| header | Footnote 600 `--label-2`, sentence case, a hairline under it | same |

- **MUST:** columns drop by **container** width (design spec §6.19), and the row's "…" never leaves the viewport.
- **MUST:** on compact width, a table with one subject per row renders as a list (§7.1), without column heads. Today the Channels and Collections phone views show heads over a list (§15, item 18).
- **MUST (2026-12-08, round 2):** an item page's Manage tables (an artist's albums, an author's books) are list rows below 48rem: the select circle when selecting, the title on one line (Body, ellipsized, at least 60% of the row) over a Footnote subtitle in `--label-2` ("Missing · 2026"), and a trailing "…" (`data-rm-more`, drawn at `--ctl-h-sm`, hit 44) that opens the page's one shared row menu (`leafRowMenu`: Open in New Tab, Search, Interactive Search…, Monitor, Select). A row stays within 40 elements. Wider, the table keeps its columns and the "…" and subtitle hide. The Manage disclosure is a full-width row at `--row-min` whose chevron turns 90° open.
- **MUST:** a leading number column (`[data-num-cell]`: episodes, tracks) is at least `--num-col` (2ch), right-aligned, tabular, `--label-2` at Body size, `--row-gap` before the text, on the first line's baseline. The row's separator starts at the text.
- **MUST (2026-12-09, R3-item-other-2):** a book's Editions are list rows below 40rem, as the Manage tables are: two lines in the inset list, the title a link stretched over the row (Body), then "Format · Publisher · 320 pages · 1956" in Footnote `--label-2`, the parts it has, with no orphan separator; the row's one cell takes the platter's inset both sides; the Open Library id is the wider table's alone (its hit the row's height on touch), and nothing scrolls sideways. At every width a column empty on every edition (Language, as often as not) is not drawn.
- **MUST (2026-12-09, R3-item-video-4):** Select changes no row geometry and no row's paint beyond its own fill. A cell that rests in Select mode (the episode row's chevron, its hover glyphs) hides its contents (`[data-row-accessory]`), never the cell, so a selected row's `--tint-fill` and its hairline run to the platter's inner edge.
- **MUST (the owner and the designer, 2026-12-30): the releases of an interactive search** (`[data-releases]` in `[data-search-panel]`, `ui/views/search_tables.templ`, `ui/views/releases.go`). The panel is a container (`releases`) and its rows answer to its own width, since one panel stands in a phone's sheet, a desktop's sheet and a page of its own.
  - **Under 64rem a release is a list row** in a platter: the name, then its lines, and the download control in a 44 slot of its own, centred on the row. Nothing scrolls sideways and no column heads are drawn (the name's and the download's stay for a screen reader).
  - **The name** is Footnote 600 (the owner: "the first row of text for the phone view looks too large to me"), never clamped, and says only what its lines do not (the owner: "minimal info in the title - possibly just the Author and title, maybe year"): a closing `[tag]` that is the quality and a closing `-GROUP` that is the parsed group leave. A reduced name keeps the release's own in its `title`. It may break after a "." or "_" and never before a digit ("H.265"). Only the name and its year are the link to the indexer's page, in the label's colour with a 12px arrow that stays on the year's line.
  - **A book's and an audiobook's name is read into its parts** (the owner, 2026-12-30: "For Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook - we should parse the title and display it as we are the others. We should also parse the edition/published ie (Everyman's Library Classics) (2005) - and display the year and edition accordingly"; `ui/views/release_name.go`). The reading is the release parser's own (`pkg/release`), so a row names a release as its decision read it; a scene name, which has no shape, is read by the searched item's author, whose words are found in it in either order and taken out. The parts: the **title** is the name; the **year** follows it in `--label-2` at weight 400, no brackets; the **author** is the by-line; each bracketed group that is no tag is the **edition**, a Footnote line of its own in `--label-2`, two lines at most and never a badge (it is free text, and a long one breaks a capsule); what else the reading took out and no badge says (a narrator, "Unabridged", a tag such as "RETAIL") follows the badges as text. An album's "Artist - Album (Year)" gives its by-line and its closing year the same way. A video release's name is never read: what is left of it is its source and its codec. A name with nothing to read stays as the indexer gave it.
  - **The by-line** is a line of its own under the name, from the row's start, one line, cut (the owner, 2026-12-30: "Title / Author / (badge)(badge)(badge) / 2 years - ext data"). For a day it stood at the end of the name's line when the pair fit ("We can align the author name to the right when there's enough space"), which set it right in one row and left in the next.
  - **The lines under the name**, each from the row's one left edge: the by-line; the edition; the badges; one line of text; a rejection. The rhythm is 2 between the lines of text, 6 above the badges, 4 between their two lines, 6 above the text, 4 above a rejection.
  - **The badges** are the six facts a release is chosen by (the owner: "the source, the download type, the size, the release group (if relevant - but parsed into another pill/label), the format, and the score - this is the main relevant info for determining which to download"), each drawn by its kind (§5.8), on two lines under 40rem: what it is (format or quality, size, score), then how it comes (protocol, indexer, release group). The protocol leads its line because its three words are nearly one width, so the indexer starts at nearly one place from row to row; the names, whose lengths vary, end the line. From 40rem the two lines are one, in that order. A badge follows the one before it 6 apart at its own width; a line never wraps and holds nothing but badges; a fact a release lacks leaves no hole. Under 22.5rem of panel (a phone 375 wide) the badges stand 4 apart with an inset of 6, so "bluray-1080p", "58.00 GiB" and "−2,500" are whole on one line.
    - **MUST NOT: badges in columns shared from row to row.** Built and withdrawn on 2026-12-30 (the designer's first ruling; the owner, of the result: "the badge alignment does not look good"; the designer, shown it: "the gaps carry no meaning"): a track as wide as one row's "myanonamouse" left 60 to 70 of nothing after every "epub". Columns belong to the table, whose heads explain them. What lines up in the list is the row's left edge.
  - **The text line** holds no badge (the owner: "so we don't have multi rows of badges with the time in the same row"): the age first, then a torrent's peers, a video release's languages or an audiobook's estimated bitrate, what the name's reading took out and no badge says, and the posted parts, in `--label-2` with " · " between two. It breaks between two facts, and no line begins or ends with a dot: every fact leads with its dot in a box 14 wide, and the line starts 14 before its place and is cut there (`clip-path`). A row with none of these draws no line.
  - **A rejection is one line** under the text, the vendored `trace` collapsible: a 12px glyph (a clock for a reason that may pass, a warning tinted `--status-warn` for one that stands), every reason as one sentence cut with an ellipsis, a chevron (the owner: "on one line with the icon and cut off - with the ability to click it to view the full text"). A press stops cutting the line: the same text in full, a reason a line and 4 between two, the glyph and the chevron on the first, and nothing printed again beneath (the owner, 2026-12-30: "the warning text appears to be duplicated - can we have the dropdown simply reveal the remaining text instead of re-printing the first line?"). The trace's panel is kept empty and undrawn: the vendored collapsible names a line by its panel's id. It is never a tooltip and never red; a failed download's reason is the same line in `--status-fail`. An open line stays open through the panel's two-second swaps (`shell.js`).
  - **The download control** keeps one id and one place through four states: the download glyph (tint; `--label-2` on a rejected release, whose press asks first in an alert that names the release and gives each reason a line, "Download Anyway"), a spinner while it is asked, a check in `--status-ok` once handed over, and a retry glyph in `--status-fail` after a failure.
  - **From 64rem it is a table**, `table-layout: fixed`: the name's column takes what the fixed ones leave and is never under 24rem; cells are Subheadline and may wrap, every one starting on the name's first line; the name is Subheadline 500, its by-line and edition under it; the list's badges hide and the text line under the name keeps what no column says (the notes, the parts; the age and the peers under 76rem); a line whose every fact a column says is not drawn. Columns are Title, the kind's own (Quality and Languages; Quality; Format and Bitrate; Format, the release group's badge under the format's or the quality's), Size, Age, Source (the indexer over its protocol's badge, 8rem so "MyAnonamouse" is one line), Peers, Score (6rem, the number in full). Age and Peers are columns from 76rem and facts on the line under the name below it.
  - **The other titles' band** is a full-width row at `--row-min` whose chevron turns open, and what is open is the server's to know (`?others=open` on the poll, the filter, the grab and the band's own link): the panel swaps itself whole while a search runs, so a band the page had opened would shut under the reader. A closed band draws no row.
  - A season search's filter is the row's width under 40rem, two equal segments.
- **MUST:** a hidden leading or trailing column (select, edit-only) hands the platter inset to the cell beside it.
- **MUST:** a data row is at least `--td-min`. Today album tracks are 38 on touch (§15, item 13).

### 7.3 Grouped-list header and footer

- **Header:** Footnote 600 `--label-2`, sentence case.
  - Inset to align with the row text: `padding-inline: var(--row-px)`.
  - `--group-header-gap` above the platter.
- **Footer:** Footnote 400 `--label-2`, the same inset, `--group-header-gap` below the platter.
  - A settings sheet's group Help and its Footer (R5-settings-4) are footers: `<p data-section-footer>` after the platter, never inside it and never a `card-description` in the header, `--group-header-gap` below the platter, the second `.25rem` below the first, inset `--platter-pad`, hidden with the section. A sentence that explains one field is that field's help under its row (the Indexer's Cardigann definition). A settings form's rule sentence and a switch row's help (`[data-switch-help]`, the full width of the row, under it) are footers. A library row of a share is its checkbox and its title only (R4-collections-users-5, 2026-12-13): the type and the ratings show once, in the Restrictions section's per-type preview (`[data-share-type-preview]`).
  - **Activity's rows (§7.1's table without a table, R4-activity-dashboard-1, 2026-12-13):** every row is `[data-activity-row]`. The name cell's title block grows (`flex-1`) and the Details (i) is its trailing accessory, so the (i) has one left edge in every row of a list. A card narrower than 22rem (`@container activity`) restacks a row: the name block across both columns with the (i) at its end, then the line in column 1 and the state with the actions as one right-aligned group in column 2 (`[data-activity-end]`). Users (Library › Users, `[data-page-head-actions]` one `[data-toolbar-group]` of Invite User, New Invite Link and Sharing Defaults) follows §4.5.1.
- **MUST:** the header stands outside the platter. Column heads for a desktop switch matrix sit in the header row, right-aligned over their columns.
- **A form row's label is a name (2026-12-14, R6-settings-3):** a name, optionally followed by a unit in brackets: (%), (bytes), (bytes/s), (cron). A default is the field's placeholder (`forms.Kind.Placeholders` where the CRD states none: Direct's Downloads at once 2, Largest file 8Gi, Source timeout 60s, Stall timeout 30m) and an explanation its one help line ("Seeding at once" with "…; 0 means no limit."). Every row of a section has a help line where its siblings do (Direct's seven as Torrent's). `TestEveryLabelIsAName` holds it. A group title says its thing once, in sentence case, with no footer that repeats its row: the Indexer's "Custom definition" holds "Definition name", "A definition you keep yourself, used in place of a bundled one."; no form says "cluster object". A reference to another record is a pop-up in its own group: a root folder's "Anime root folder" sits in Anime after its profile, offering root folders of the form's own kind, None first.

---

### 7.4 Availability mark (the owner and the designer, 2026-11-28)

The owner: "some kind of indicator we can cleanly add to show complete, missing, unmonitored, monitored like we had before" (a 4px status stripe until the Liquid Glass redesign). It is `projection.Availability` and `views.cardStatus`.

- **The bar:** every library poster carries one along the art's foot.
  - Flush with the bottom edge and full width (the owner, 2026-11-28: "the color on the posters should be in the same location as the selected item highlight on the bottom"; the designer ruled it the art's own foot, the selection ring standing outside it). The art's rounded corners clip it; no scrim. On a `rgba(0,0,0,.55)` track with a keyline above it (`0 -1px 0 rgba(0,0,0,.4)`), so red reads on red art.
  - **Quiet** (the owner: "a bit less vibrant and more subtle"): `--status-bar-h` 3 tall, each status colour taken `--avail-mute` (35%) toward the dark canvas in oklch. Increase Contrast restores the full colours at 4.
  - A portrait's bar and a season row's are capsules with a 0.5px light edge: a circle has no foot, and a row's bar is an accessory.
  - Its segments run leading to trailing with 1px gaps: on disk `--green` (`--orange` when below the cutoff and an upgrade is wanted), in flight `--blue`, wanted and missing `--red`. With nothing tracked, one `--gray` segment (70%) the bar's width: the bare black track drew nothing on dark or black-and-white art, and grey is the unmonitored bar the owner remembers.
  - Any segment is at least 3px.
  - **On a library card the bar is one element** (2026-12-31): its first and last segments are its `::before` and `::after` (`data-a`, `data-z`, grown by `--g1` and `--g2`), only a third between them an element; the same flex items, so the gaps and the minimum hold. A tile and a season's row keep a span per segment.
  - **Hover:** the pointer's action bar stands on the stripe (`bottom: --status-bar-h`), which stays; only the glyph gives way. Marks blinking out as the pointer crosses a row are noise.
- **Selection and focus stand outside the art:**
  - Selected: `outline: 3px solid --tint`, `outline-offset: 2px`, whole round the art and concentric with its corner; the mark (§5.5) in the art's top-trailing corner at 8, its `--on-tint` check drawn (the rating tab, part of the poster image, holds the top-leading corner).
  - Keyboard focus: the app's 2px `--tint` outline at 2px, on the lifted art; the card's link draws none of its own.
  - The grid's paint containment (`content-visibility: auto`) clips at a card's box, so each card keeps `--ring-room` (8 phone, 12 from 40rem) round its art: the ring and the 5% focus lift paint whole, never reaching a neighbour's art across the gap.
  - The stripe stays visible while selected: people select by state.
- **Units:** a movie (and every one-file kind) is one unit; a series' units are its episodes, a container's its children.
  - **MUST:** only monitored releases are tracked (the owner, 2026-11-28: "we should only track monitored releases"; Sonarr's and Lidarr's progress rule). A unit is on the bar only when it is on disk, in flight, or monitored, released and missing. An unaired, unreleased or unwanted unit is not counted at all, so a series with every aired episode on disk is a full bar.
  - **MUST:** monitored means as the controllers read it (`itemread.Monitored`): an album is monitored only while its artist is, a book its author, an issue its comic, an episode its series. The child's phase carries the gate (`Unmonitored`; `projection.LeafWanted`), and a container's counts are its rollup's. The fan-out creates every child with its own flag on, so a child's own flag alone is never the reading.
- **The glyph:** one at most, a `--status-glyph` (18 or 20) circle in the art's bottom-trailing corner, `--status-inset` (4 compact, 6 regular) above the bar, at the full status colour, by priority:
  - deleting: trash, and the card at 40%;
  - in flight: a turning quarter ring, still under Reduce Motion;
  - missing: a plain ↓ (`arrow-down`, 12) red;
  - below cutoff: a plain ↑ (`arrow-up`, 12) orange. Never `circle-arrow-*` in the backed circle: a ring inside a ring.
- **Monitoring is the dim.**
  - **MUST:** the dim means nothing here is wanted, never missing.
  - The art of an item nothing in which is wanted is `saturate(0) brightness(.65)` (`.75` under Increase Contrast), its mark at full strength above it; monitored draws nothing extra.
  - A container (artist, author, comic) is wanted while it is monitored: its flag gates every child. (Withdrawn the same day: "wanted while any child is monitored" read the children's own flags without the gate. It drew an unmonitored artist's 6,872 default-on albums as wanted and red when none is ever searched.)
- **Never colour alone:** length says how much is here, the glyph which exception applies, the dim whether it is wanted. The card's accessible name says it in words ("41 of 62 episodes, 2 downloading, missing 19, Unmonitored"): a count is of what is tracked, and is left out when nothing is. The details line says "Unmonitored" only when it is, and a parent's count.
  - Counts beside the mark count the same way: a season's "files of tracked" (its episodes alone while none is tracked), an album group's heading, an author's Books fact.
  - A row's status cell reads "Unmonitored", never "Missing", for a child its container gates.
- **Where:**
  - library posters, and the album and book tiles on an artist's and an author's page;
  - a portrait's bar: the portrait's base, not an underline of its name. 40% of the circle (at least 48), centred, its top 8 under the circle, the name 12 under it; the glyph at the circle's 45° point;
  - season rows: a 64-wide capsule as a trailing accessory in one column, 12 before the first button; a passing badge ("Searched: 5 approved") stands before it, 8 off, never between it and the buttons (from 40rem; under 40rem it is the subtitle's words after the count, "12 episodes · 5 approved" in the badge's tone, "Searched:" for a screen reader alone, so the title keeps one line and the count stays whole: 2026-12-09, R3-item-video-5; the subtitle is a flex line that wraps by its parts, and a badge wider than what is left takes the next line and wraps its own words in its box, never an ellipsis, so the row grows at 375 and stays 79 at 402: 2026-12-13, R4-carried-item-video-5); no glyph, the title `--label-2` when the season is unmonitored. Its segments are the poster's: files, in flight, missing (monitored, its series too, aired), read from the season's episodes within the bound a container's page reads its children to. Over the bound a season has no bar, and its count is of all its episodes.
- **The glyph's circle** is opaque: `--platter-solid` (`#1c1c1e`, the colour the bar's segments are muted toward) with a 0.5px `rgba(255,255,255,.22)` edge and no shadow; never glass, clear or blurred (the owner, 2026-12-31: "Take blur off scrolling content ... A solid fill on the marks keeps glass for the fixed bars only"; the designer's ruling of the same day). It was `rgba(0,0,0,.55)` over `blur(8px)`, one backdrop pass per poster while a grid scrolls. Nothing translucent replaces it: without the blur a poster's lettering crosses the glyph, at .78 still. A red glyph reads on red art, and the arrow holds about 5:1 on every poster. Increase Contrast raises the edge to .5 as the bar's; Reduce Transparency changes nothing (it is opaque already). The item page's clear-glass hero buttons and a season row's actions still blur and scroll: a deferral the owner knows of.
  - **None** on episode and track rows, the Library root, an item's hero, the season head or search results: they say their status in words.

### 7.5 Artwork placeholders (the owner and the designer, 2026-12-08)

The owner: "We also need placeholders for library items like movies, series, etc until the image loads", then, of a first build: "Consider using the following for the placeholder content as a start: https://shadcn-templ.com/docs/components/skeleton". Until then a slot was a flat `--fill-4` box on the dark canvas (a wall of near-black empty boxes) and the hero, the banner and the desktop's art had nothing at all. A slot now has two looks: **loading** is shadcn-templ's Skeleton, **final** (no art, or a failed load) is the tile and the kind's glyph, as iOS 26's TV, Music and Books apps stand in for artwork they do not have. It is `views.artSkeleton`, `input.css` "Artwork placeholders", and `art.js`.

- **Loading: the Skeleton.** A library card's is its poster's own `::before` (2026-12-31, "Slim the card"), no element, keyed on the card's `data-poster="art"`, with the fill, shape, wait, pulse and end below. Every other slot whose image can load holds `@skeleton.Skeleton` (the vendored component, `data-slot="skeleton"`, through `views.artSkeleton`, `aria-hidden`, and `data-art-skeleton`, the stylesheet's own hook) before its image. The stylesheet fills the slot with it, `inset: 0`, under the image (`z-index: -1` in the slot's own stacking context), in the slot's shape: its corners (`border-radius: inherit`, and the art's own clip), the poster's 2:3, a square cover, a portrait's circle, a 16:9 still. No glyph rides on it: a glyph says "this is a film, and there is no picture", which is final; on a loading tile it would flash on every poster a scroll brings in, and the change from pulse to glyph is what tells a failed load from a slow one.
  - **Its colour:** in a slot the Skeleton is themed to the art's own opaque tile, `--art-fill`, not the app's `[data-slot="skeleton"]` `--fill-4` line: on the canvas that is the near-black wall it replaces. At the pulse's trough the canvas, or the glass behind the slot, shows through it, so it belongs to whatever it sits on.
  - **Its pulse: for a wait someone sees.** The Skeleton is still, at full strength, until `art.js` marks its slot `data-art-wait`: on screen (a card `content-visibility` skips is passed over unread, `checkVisibility`) and its image not landed one second after the page last settled or scrolled. Then it runs the component's own pulse, untouched in timing (Tailwind's `pulse`: opacity 1 to .5 and back, 2 s, the ease of `--animate-pulse`), at most `--art-pulse-runs` (15) times, 30 s, so a slot whose mark was missed, or whose image never answers, goes still by itself; a still Skeleton reads as an empty tile. An image that lands within the second never pulses (a flicker of pulse on every poster says nothing), and while the page scrolls no new pulse starts: the page's movement is the motion, and the ones still loading pulse a second after it rests. Why (QA, 2026-12-08): a pulse from the first paint started one composited animation on every card a scroll renders, 1,099 in a 12-step scroll of Movies, and cost the grid's scroll +57% style (trace thread time, medians of six; QA measured +54% fill and +90% scroll style). A still Skeleton costs what the grid did without it.
  - **It ends when the image lands or fails:** the slot's mark hides the Skeleton and stills it (`visibility: hidden; animation: none`), so no animation runs under loaded art and art with an alpha channel shows the page through. Hidden rather than removed: a box leaving the layout on every landing cost a scroll through Movies 41% more layout. A failure is marked at once; landings are marked together when the page is idle (at most half a second later), because a mark per image cost the same scroll a style pass per landing (102 passes to the base's 62) and under opaque art a still Skeleton is not seen.
- **Final: the tile and the glyph, static.**
  - **No art** (the server knows: `data-art-empty` on the slot, or a card's `data-poster="none"`): the tile and the glyph. A 2:3 poster (a library card, a book tile) adds the item's title under the glyph, Footnote 500 `--label-2`, three lines at most, as the TV app's title card names a film it has no art for. Square art (an artist, an album, an audiobook) draws the glyph alone, as the Music app does; its name is under it on the page. Elsewhere (an item's own page, a thumbnail) the name is beside the art already. A slot with no art holds no Skeleton: nothing is loading.
  - **Failed** (`data-art-failed`): the tile and the glyph; the image is hidden, never the browser's broken-image glyph, never its alt text in the slot (the alt stays for VoiceOver).
- **The tile:** `--art-fill` = `--platter-solid-2` (`#2c2c2e`, Apple's systemGray5 in dark), opaque: the art it stands in for is opaque, and a translucent tile took a different tint from the UltraBlur under each card. The loading Skeleton is the same colour, so loading, failed and no art are one family: pulsing, still with a glyph.
- **The glyph:** the kind's (the one its tab and Add New draw: Lucide at the empty state's 1.5 weight, §6.1), centred, `--art-ink` = `--label-4` (`--label-3` under Increase Contrast), 30% of the slot's width and never over 44 (the empty-state size). It is part of the art and scales with it, so it is the one glyph outside §6.2's set.

| Kind | Glyph |
| --- | --- |
| movie | `film` |
| series, episode, season | `tv` |
| artist, author | `user-round` |
| album | `music` |
| book | `book` |
| comic, issue | `book-image` |
| audiobook | `headphones` |
| none named | `image` |

- **Thumbnails** (Find's results; under 48 wide): the Skeleton while loading, the tile alone when final. The row names the item. A collection's row, its members and the image preview are images that are their own slot (below).
- **An image that is its own slot** (the hero's art: the phone's banner and the wide hero's art, which `detail.templ` draws; a collection's thumbnails and image preview): the tile drawn as the image's own background, so the image's own mask fades it into the page as it fades the art, and, on the same wait (`img[data-art-wait]`), the Skeleton's pulse (`var(--animate-pulse)`, the same 15 runs) on the image's own box, ended by the same mark. No glyph on art that wide. It does not depend on the banner's box. The hero takes the component itself once `detail.templ` can change (a follow-up): until then a slow, progressively drawn backdrop pulses as it draws.
- **The page backdrop:** none. Its stand-in is the canvas it fades into; a tile behind a blur at 55% only greyed the page.
- **Not art:** the sidebar's mark (a same-origin SVG of 22), a provider's logo, a title logo (transparent art, drawn over the banner's stand-in; `art.js` marks it, and one that fails is not drawn, never a broken glyph and its alt text over the hero, and keeps its box: the title in type stands in it: on a wide hero the page's heading, which the logo kept for a screen reader alone, in the hero's Display style; on a phone the banner's own title, `[data-hero-banner-title]`, `aria-hidden`, centred at the logo's foot), Live TV's logos and programme images (Live TV draws its own static tiles). **While a title logo loads the page is not untitled** (2026-12-09, R3-item-video-6): a logo on screen and not landed a second after the page settled is marked `data-art-wait` as any slot is, and while it waits the same title in type stands in its box; when it lands the logo fades in over `--dur-2` `--ease-out` as the type fades out (a dissolve; under Reduce Motion it is instant, since the reduced-motion guard at the foot of `input.css` cuts every transition to 1 ms, and that stands). A logo that lands within the second, a cached one, never shows the type. Neither moves anything: the logo's box is its size from the first frame (the phone's 6rem by 72%, the wide hero's 9rem tall by `min(26rem, 80cqw)`, its art contained at the foot, `object-position: left bottom` on the wide hero), and the type is laid out absolutely in it from the first frame, only its opacity changing, so neither the logo's landing, its failure nor the type is a layout shift. A provider's mark, drawn at a fixed height with an auto width, carries its file's shape as `width` and `height` (`views.ProviderMarkSize`), so it is as wide before it lands as after.
- **Arrival: a cut.** The image paints over the Skeleton as it lands; the mark then takes the Skeleton away under it. MUST: nothing hides an image until a script has seen it load; the Skeleton is under the image, never over it, so an image no script saw still shows. A fade is ruled out for the reasons of the first build: it hides the image on a mark the grid's morph strips, and a fade begun at the load event flashes a progressive image already painted.
- **Reduce Motion:** the Skeleton holds still at full strength (`animation: none`), still taken away on arrival. **Reduce Transparency:** unchanged (the tile is opaque; the trough's see-through is the animation's, which Reduce Motion removes).
- **The marks are dependable** (`art.js`): one capture listener for `load` and `error` on `document` marks the slot (`data-art-loaded`, batched as above: the Skeleton hidden and still, the tile cleared so art with an alpha channel shows the page through itself, never the tile; `data-art-failed`: the image hidden, the tile and glyph shown). `#page-keep` is in the document, so a kept tab's images are marked as they land. A slot whose image is `complete` but unmarked is swept: every image complete when `art.js` runs (a cached image, one complete before the script), the swapped part after every `htmx:afterSettle` (a boosted page, a kept tab put back, which library.js settles) and `htmx:historyRestore`, and, through a `MutationObserver` on the two marks alone, any slot a morph strips (idiomorph syncs a card's attributes to the server's, which carry none, and the image it keeps answers no second load). A new card the fill inserts, and a digest `art.js` swaps in, fire their own load. The wait check sweeps too: a second after every settle and every scroll, any image on the page that is complete but unmarked is marked (QA, 2026-12-08, had seen a tablet keep 16 slots unmarked for some seconds after a big scroll, their load events queued behind a busy main thread; rerun, none). A mark still missed leaves the Skeleton under the art, still. An image's alt text is never drawn in its slot (`color: transparent`); a failed image no script marked (no script at all) shows the browser's broken-image glyph, the one case left.
- **States follow the art:** a library card's dim (§7.4) is on its poster slot, so the Skeleton and the tile dim with it; an album or book tile dims its children (the Skeleton among them) and its own tile and glyph. Selection rings, focus lifts and the pointer tilt act on the art box, which holds the slot.
- **Cost:** one element per slot that can load but a library card, which spends none since 2026-12-31; before that (Movies, filled: 20,564 to 21,859 elements); the glyph is the slot's `::after` (the art's `::before` is the parallax sheen). QA (2026-12-08) measured the second build against the grid without placeholders: fill style +54%, scroll style +90%, scroll task +27%. The causes, measured one at a time (CDP trace thread time, medians of five or six, desktop, Movies, images real): the pulse from the first paint (one composited animation started per rendered card, 1,099 in a 12-step scroll; a still Skeleton cost what the base did), a mark per landing (a style pass each), and a Skeleton leaving the layout on each mark. Neither the stacking context nor the selectors were measurable, though the rules now end in hooks of their own. With the wait, the batched landings and the hidden Skeleton, against the base: no pulse started by the fill or the scroll; fill style +6%, scroll style -3%, scroll layout 0%, scroll task +2% (trace); QA's own counters, medians of six interleaved: fill style 0%, fill task +1%, scroll style +6%, scroll task +1%. CLS on arrival is 0: every slot reserves its shape.
- **Hooks:** `[data-art-slot]` on the slot, its value the item's kind (which picks the glyph; `""` for the tile alone); a library card's `[data-card-poster]`, its card's `data-kind` picking the glyph and its `data-poster` saying whether it has art (and drawing its Skeleton as `::before`); `data-art-empty` on a slot with no art; `[data-art-skeleton]` on the Skeleton, the slot's child (every rule ends in a hook of its own, never an `:is()` list the browser cannot file under one attribute and so tries on every element a 1,295-card grid styles); `data-art-wait` on a slot whose wait is seen (`art.js`); `img[data-art-slot]` for an image that is its own slot; `[data-hero-banner] > img`, `[data-hero-art] > img`. `[data-art-none]` is the no-art title. Guard: `TestEveryItemImageStandsInASlot` (every item image a page renders, through the server, stands in a hooked slot; a wrapping slot whose image can load holds one Skeleton before it; a slot with no art holds none and says so; the stylesheet draws each state, keeps the Skeleton still until `data-art-wait`, gives way to the title when a logo fails, keys no rule on an `:is()` list, and draws a glyph for every kind).

### 7.6 A page's frame before its data (the Dashboard, 2026-12-31)

The owner: "Send the Dashboard's shell first ... the page can render at once and load them after" ("Approve").

- **The frame is the page.** `GET /dashboard` sends the header, the tiles, every card with its title and tab labels, and the charts' cards, and reads nothing. Only what is not known yet is a skeleton: a tile's number and line, the status sentence, a tab's count, a live card's open panel, a chart. It is the vendored Skeleton (`data-slot="skeleton"`, its `--fill-4`), with `data-dashboard-skeleton`: a block for a panel or a chart, and for a line of text its span (`views.skeletonText`), as tall as the line.
- **Never "nothing here".** No frame says "Nothing is downloading.", "No data in this range." or a 0. A first summary that fails leaves the frame and says so in the status line; a later failure swaps nothing.
- **Motion:** the component's pulse, at most `--art-pulse-runs` (15) times; still under Reduce Motion.
- **Sizes.** A skeleton is as tall as this browser last drew the thing it stands for (cookie `clustarr_dash`: heights, the status sentence's width, each live card's open tab; `dashboard.js` writes it, `ui/dashboard.go` reads it), so nothing moves when the data lands. A first visit has the defaults: a live card one row (76), a chart its own height.
- **Inert.** A live card's tabs are `inert` until its rows land, and the frame's open tab is not sent to the server: the answer opens the first tab with rows.
- **A chart is drawn near the screen.** Its frame holds it in a `<template>` with a skeleton until the frame is within a screen of the viewport.

## 8. Radii and concentricity

| Token | Value | Used for |
| --- | --- | --- |
| `--radius-xs` | 5 | Checkbox, kbd, 20 tile |
| `--radius-sm` | 8 | Menu items (pointer), thumbnails ≤ 64, album art in rows, guide cells, content buttons |
| `--radius-md` | 10 | Fields (pointer), sidebar rows, posters (`--r-poster`) |
| `--radius-lg` | 14 | Menus (pointer), popovers, stills |
| (new) `--radius-menu-touch` | 18 | Menus and selects on touch |
| `--radius-xl` = `--r-panel` | 20 | Every page-level platter and card, grouped lists, the sidebar panel |
| `--radius-2xl` = `--r-sheet` | 28 | Sheets, dialogs |
| `--radius-3xl` | 34 | The phone's bottom sheet's top corners (its foot is square: it meets the screen's edges; §4.5.4) |
| capsule | 9999px | Every button, chip, badge, segment, search field, toolbar group, tab bar, pager, switch |
| circle | 50% | Icon-only buttons, avatars, artist and author photos, the selection mark |
| tile | 0.25 × side | Glyph tiles |

- **MUST:** a nested rounded rectangle's radius is the outer radius minus the inset: menu 14 − 6 = 8; sheet 28 − 12 = 16; sidebar 20 − 10 = 10.
- **MUST:** views use only the named steps (`rounded-xs` … `rounded-3xl`, `rounded-full`, `rounded-none`).
  - Bare `rounded` (Tailwind's 4px) and `rounded-[…]` are banned.
  - A partial-corner class (`rounded-t-*`) needs an allow-list entry.
- **MUST:** a raw `border-radius` in CSS is `9999px`, `50%`, `inherit`, or a `var(--radius-*|--r-*)`. Today `8px`, `12px`, `7px`, `22px` and `18px` appear as literals.

---

## 9. Materials

Apple draws two kinds of material, and this section follows that split exactly *(HIG Materials)*:

- **Liquid Glass** is "a distinct functional layer for controls and navigation elements … that floats above the content layer". It has two variants: **regular** ("blurs and adjusts the luminosity of background content … Use the regular variant when … components have a significant amount of text, such as alerts, sidebars, or popovers") and **clear** ("highly translucent … for components that float above media backgrounds").
- **Standard materials** are "for elements in the content layer". iOS has four: **ultra-thin, thin, regular (default) and thick**. There is no ultra-thick on iOS. "Thicker materials … provide better contrast for text and other elements with fine features. Thinner materials … help people retain their context."

Three rules follow:

- **MUST NOT** use Liquid Glass in the content layer *(HIG: "Don't use Liquid Glass in the content layer")*.
- The one exception: a content control's transient part (a switch knob while pressed) takes clear glass *(HIG: "controls … like sliders and toggles … take on a Liquid Glass appearance … when a person activates it")*.
- **MUST** use Liquid Glass sparingly, only on the functional elements listed in §9.3 *(HIG: "Use Liquid Glass effects sparingly")*.

### 9.1 Liquid Glass tokens (new; they replace `--glass-*`, `--glass-menu-*`, `--glass-thick-*`, `--glass-clear-*`, `--lens-*`)

Apple's regular glass is **size-adaptive**: it "appears more opaque in larger elements like sidebars to preserve legibility" *(HIG Color, Liquid Glass color)*. So regular glass is one recipe with four size steps. The step depends on what the element is, not on which component draws it.

```css
:root {
  /* Regular Liquid Glass, by size */
  --lg-filter-control: blur(8px) saturate(1.9) brightness(1.02);   /* <= 60px tall: circles, capsules, toolbar groups */
  --lg-filter-bar:     blur(12px) saturate(1.9) brightness(0.98);  /* tab bars, selection bar, pinned strip */
  --lg-filter-panel:   blur(24px) saturate(1.8) brightness(0.94);  /* sidebar, menus, popovers, alerts, toasts */
  --lg-tint-control: rgba(44, 44, 50, 0.30);
  --lg-tint-bar:     rgba(36, 36, 42, 0.44);
  --lg-tint-panel:   rgba(30, 30, 36, 0.62);
  --lg-tint-sheet:   rgba(28, 28, 32, 0.78);   /* sheets and dialogs: forms need the most opacity */
  --lg-sheen: linear-gradient(180deg, rgba(255,255,255,0.10) 0%, rgba(255,255,255,0.02) 45%, rgba(255,255,255,0.04) 100%);
  --lg-edge:  inset 0 0 0 0.5px rgba(255,255,255,0.42), inset 0 1px 3px rgba(255,255,255,0.18), inset 0 -1px 1px rgba(255,255,255,0.06);
  --lg-light-angle: 135deg;                       /* the light comes from the top leading corner */
  --lg-rim: linear-gradient(var(--lg-light-angle), rgba(255,255,255,0.55) 0%, rgba(255,255,255,0.10) 30%,
            rgba(255,255,255,0) 50%, rgba(255,255,255,0.10) 70%, rgba(255,255,255,0.35) 100%);
  /* The light of interactive glass (hover and press) is §12.1's, not a token here. */

  /* Clear Liquid Glass */
  --lg-clear-filter: blur(3px) saturate(1.6) brightness(1.05);
  --lg-clear-tint: rgba(255, 255, 255, 0.06);
  --lg-clear-dim: rgba(0, 0, 0, 0.35);            /* HIG: "a dark dimming layer of 35% opacity" over bright content */
  --lg-clear-edge: inset 0 0 0 0.5px rgba(255,255,255,0.55), inset 0 1px 2px rgba(255,255,255,0.30);
  --lg-clear-shadow-text: 0 1px 8px rgba(0, 0, 0, 0.45);

  /* Tinted Liquid Glass: the one prominent action */
  --lg-tinted: linear-gradient(180deg, var(--tint-hi), var(--tint));

  /* The lens: the selected item inside a glass or filled container */
  --lg-lens-bg: rgba(255, 255, 255, 0.16);
  --lg-lens-edge: inset 0 0 0 0.5px rgba(255,255,255,0.30), inset 0 1px 0 rgba(255,255,255,0.22), 0 3px 8px rgba(0,0,0,0.14);
}
```

### 9.2 Standard material tokens (new, content layer)

```css
:root {
  --mat-ultrathin: rgba(28, 28, 30, 0.30);  --mat-ultrathin-filter: blur(16px) saturate(1.6);
  --mat-thin:      rgba(28, 28, 30, 0.50);  --mat-thin-filter:      blur(20px) saturate(1.6);
  --mat-regular:   rgba(28, 28, 30, 0.68);  --mat-regular-filter:   blur(24px) saturate(1.5);
  --mat-thick:     rgba(28, 28, 30, 0.84);  --mat-thick-filter:     blur(30px) saturate(1.4);
  --platter: var(--mat-regular);            /* see "pre-blurred" below */
}
```

- Apple publishes no numeric recipe for any material. These values are ours, tuned so each step's text contrast sits where Apple describes it. Thick holds Footnote text at 4.5:1 over a white poster; ultra-thin only holds glyphs.
- **The platter is the regular material, pre-blurred.** Behind every platter sits the canvas or the page's fixed, already-blurred art backdrop. Neither scrolls relative to the platter, so blurring it again changes nothing visible and costs a compositing layer. A platter therefore draws the regular material's tint with `backdrop-filter: none`.
- **MUST:** a content surface that real content scrolls *under* (a sticky header or column) takes the full material, filter included.

### 9.3 Which surface takes which material

| Surface | Layer | Material | Hook |
| --- | --- | --- | --- |
| Sidebar panel (desktop; tablet overlay) | functional | LG regular, **panel** | `[data-slot="sidebar-inner"]`, `[data-mobile][data-slot="sheet-content"]` |
| Phone tab bar and its search circle; tablet top tab bar | functional | LG regular, **bar** | `[data-tabbar]`, `[data-tabbar-search]` |
| Toolbar groups and circles, back capsule, prev/next capsule, page actions | functional | LG regular, **control** | `[data-toolbar] [data-slot="button-group"]`, `[data-back]`, `[data-neighbours]`, `[data-page-actions] .group\/button` |
| Section strip, pinned in the chrome | functional | LG regular, **bar** | `[data-section-strip][data-pinned]` |
| Section strip or segmented control in content | content | none: a `--fill-3` track with the lens | `[data-slot="tabs-list"]` |
| Menus, selects, popovers, tooltips, header search results | functional | LG regular, **panel** | `[data-slot$="menu-content"]`, `[data-slot="select-content"]`, `[data-slot="popover-content"]`, `[data-slot="tooltip-content"]`, `#library-find-results` |
| Toasts, `#action-status` | functional | LG regular, **panel** | `[data-slot="toast"]` |
| Alerts | functional | LG regular, **panel** *(HIG names alerts)* | `[data-slot="alert-dialog-content"]` |
| Sheets and dialogs, including the phone bottom sheet | functional | LG regular, **sheet** | `[data-slot="dialog-content"]`, `[data-slot="sheet-content"]` |
| Selection bar, bulk bar | functional | LG regular, **bar** | `[data-selection-bar] > *`, `[data-bulk-bar]` |
| The one prominent action | functional | LG **tinted** (gold) | `.group\/button.bg-primary` |
| Selected segment, tab, toolbar toggle, pager page | functional | **lens** | `[data-active]`, `[aria-pressed=true]`, `[aria-current=page]` in a glass or fill track |
| Controls over artwork: hero circles, poster status glyphs, rating chip | functional | LG **clear**; **plus the 35% dim** over posters (bright art); **no dim** over the hero's scrim (already dark) | `[data-hero] .group\/button`, `[data-glass="clear"]`, `[data-glass="clear"][data-dim]` |
| Chrome controls over content: the bar's circles, groups, back capsule, prev/next and search, the tablet tab bar, the sidebar toggle | functional | LG **regular + the 35% dim**, whenever content is under the bar (scrolled, or a bleeding hero at rest). Never clear + dim: that measured 2.2:1 on white art (the designer, 2026-12-01) | `--lg-tint-control-dim`, `--lg-tint-bar-dim` |
| Switch knob while pressed | content control, transient | LG **clear**, knob widens to 52×36 on touch, 37×26 on pointer *(measured)* | `[data-slot="switch"]:active [data-slot="switch-thumb"]` |
| Cards, grouped lists, file rows, stat tiles, guide programme cells | content | standard **regular**, pre-blurred | `[data-slot="card"]`, `[data-grouped]`, `[data-platter]` |
| Nested platter (a card in a card or sheet) | content | `--fill-4`, no edge | `[data-slot="card"] [data-slot="card"]` |
| Live TV guide hours strip (sticky under the chrome at `--chrome-top`, its corner over the channel column; programmes scroll under it; 2026-12-08) | content | standard **thick**, with filter | `[data-guide-hours-bar]`, `[data-guide-corner]`, `[data-guide-hours]` |
| Live TV guide channel column (sticky; dense logos and numbers) | content | standard **thick**, with filter | `[data-guide-channels]` **(new hook)** |
| Live TV guide tile not yet loaded (2026-12-08: the guide is never blank) | content | `--fill-4` placeholder cells, 8 radius, 2 inset, at the 90-px row and 225-px half-hour pitch; a far band's strip the same (R3-content-B2) | `[data-guide-tile]:not([data-loaded])`, `[data-guide-strip]` |
| Live TV guide band's heads not yet loaded (R3-content-B2) | content | a logo tile and two bars per 90-px row on `--fill-4`, in the column | `[data-guide-band]:not([data-loaded])` |
| Sticky table headers | content | standard **regular**, with filter | `[data-slot="table-header"][data-sticky]` |
| Hero over art: title, metadata, overview | content | **no material**: text on the art's scrim gradient | `[data-hero]` |
| Scroll edges under the bars | n/a | Apple's scroll-edge effect, not a material: **blur only, never a tint**. The top bar has a 20px strong layer and a 6px tail; the tab bar 12px (§4.4, "Bars have no fill") | `[data-topbar]`, `[data-tablet-bar]`, `[data-tabbar]` `::before`/`::after` |
| Behind the installed app's status bar | n/a | the one tint: `rgba(5,5,7,.5)` fading to clear over the status bar's height (`--sat`), always on; white status-bar glyphs cannot adapt | `body::before` |
| Dim behind a sheet | n/a | `rgba(0,0,0,0.45)`, **no blur** | `[data-slot$="-overlay"]` |

### 9.4 Recipes (theme CSS)

Every functional surface uses one rule set. The size step comes from a hook or the slot list:

```css
/* Base: zero specificity (:where), so each size step below overrides it; still unlayered, so it beats utilities. */
:where([data-glass], [data-slot="sidebar-inner"], [data-slot$="menu-content"], [data-slot="select-content"],
    [data-slot="popover-content"], [data-slot="tooltip-content"], [data-slot="toast"], [id="library-find-results"],
    [data-slot="dialog-content"], [data-slot="alert-dialog-content"], [data-slot="sheet-content"]) {
  --_tint: var(--lg-tint-control); --_filter: var(--lg-filter-control); --_shadow: var(--shadow-2);
  background: var(--lg-sheen), var(--_tint);
  backdrop-filter: var(--_filter);
  box-shadow: var(--lg-edge), var(--_shadow);
  border: 0;
}
:is([data-glass="bar"], [data-tabbar], [data-selection-bar] > *, [data-bulk-bar], [data-section-strip][data-pinned]) {
  --_tint: var(--lg-tint-bar); --_filter: var(--lg-filter-bar);
}
:is([data-glass="panel"], [data-slot="sidebar-inner"], [data-slot$="menu-content"], [data-slot="select-content"],
    [data-slot="popover-content"], [data-slot="tooltip-content"], [data-slot="toast"], [id="library-find-results"],
    [data-slot="alert-dialog-content"]) {
  --_tint: var(--lg-tint-panel); --_filter: var(--lg-filter-panel); --_shadow: var(--shadow-3);
}
:is([data-glass="sheet"], [data-slot="dialog-content"], [data-slot="sheet-content"]) {
  --_tint: var(--lg-tint-sheet); --_filter: var(--lg-filter-panel); --_shadow: var(--shadow-4);
}
[data-glass="clear"] {
  background: var(--lg-clear-tint); backdrop-filter: var(--lg-clear-filter);
  box-shadow: var(--lg-clear-edge), var(--shadow-1); color: #fff;
}
[data-glass="clear"][data-dim] { background: linear-gradient(var(--lg-clear-dim), var(--lg-clear-dim)), var(--lg-clear-tint); }
[data-glass="clear"] :is(svg, span) { filter: drop-shadow(var(--lg-clear-shadow-text)); }

/* Specular rim: a masked gradient border. Pure CSS; Safari 15.4+, Firefox 53+, Chromium 120+. */
:where([data-glass]:not([data-glass="clear"]), [data-tabbar], [data-slot="sidebar-inner"])::after {
  content: ""; position: absolute; inset: 0; border-radius: inherit; padding: 1px; pointer-events: none;
  background: var(--lg-rim);
  mask: linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0);
  mask-composite: exclude;
}
@layer components { :where([data-glass], [data-tabbar]) { position: relative; isolation: isolate; } }

/* Hover and press on interactive glass: §12.1 (input.css, "Interactive Liquid Glass") */

/* Lens */
:is([data-slot="tabs-trigger"][data-active], [data-slot="toggle-group-item"][data-state="on"], [aria-pressed="true"], [data-tabbar] [aria-current="page"]) {
  background: var(--lg-lens-bg); box-shadow: var(--lg-lens-edge);
}

/* Content-layer materials */
[data-material="ultrathin"] { background: var(--mat-ultrathin); backdrop-filter: var(--mat-ultrathin-filter); }
[data-material="thin"]      { background: var(--mat-thin);      backdrop-filter: var(--mat-thin-filter); }
[data-material="regular"], [data-slot="table-header"][data-sticky] { background: var(--mat-regular); backdrop-filter: var(--mat-regular-filter); }
[data-material="thick"], [data-guide] :is([data-guide-channels], [data-guide-hours-bar]) { background: var(--mat-thick); backdrop-filter: var(--mat-thick-filter); }
:is([data-slot="card"], [data-grouped], [data-platter], .panel) { background: var(--platter); backdrop-filter: none; }
```

- **MUST:**
  - the base list stays inside `:where()`, and no list uses an ID selector. `:is()` takes its most specific argument, so one `#id` in it would outrank every size step;
  - a functional surface takes its look only from these rules;
  - a view marks a custom functional element with `data-glass="control|bar|panel|sheet|clear"`, and a custom content surface with `data-material="ultrathin|thin|regular|thick"`.
- **Glare.** Interactive glass lights under the pointer and under a press (§12.1). `ui/static/glass.js` sets `--lx` and `--ly` on the control: on a `pointerdown` of any kind, where the press landed; under a mouse, `--lx` follows the pointer (rAF-throttled) and `--ly` is `0%`, the top edge. Without the script, the light starts at the top centre.
- **SHOULD NOT** drive `--lg-light-angle` from the pointer. On macOS the light on Liquid Glass does not chase the pointer; the angle stays fixed at the top leading corner.

### 9.5 Vibrancy: labels, fills and separators on materials

Apple: "Regardless of the material you choose, use vibrant colors on top of it." Labels use label, secondary, tertiary and quaternary; "avoid using quaternary on top of the thin and ultraThin materials, because the contrast is too low". Fills use fill, secondary and tertiary. Separators have "a single, default vibrancy value" *(HIG Materials)*.

A browser has no vibrancy blend that keeps text legible. The faithful stand-in is a set of white-based translucent colours that take their hue from the material beneath:

| Token **(new)** | Value | Use on Liquid Glass and on materials |
| --- | --- | --- |
| `--vibrant-label-1` | `rgba(255,255,255,0.96)` | Primary text and glyphs on any glass or material |
| `--vibrant-label-2` | `rgba(255,255,255,0.70)` | Secondary text (menu descriptions, sidebar counts, the inactive tab bar) |
| `--vibrant-label-3` | `rgba(255,255,255,0.44)` | Tertiary: placeholders, disabled, chevrons |
| `--vibrant-label-4` | `rgba(255,255,255,0.26)` | Decorative only. **MUST NOT** appear on clear glass, ultra-thin or thin. |
| `--vibrant-fill-1` | `rgba(255,255,255,0.22)` | Pressed fill on glass |
| `--vibrant-fill-2` | `rgba(255,255,255,0.16)` | Hover fill on glass; the lens |
| `--vibrant-fill-3` | `rgba(255,255,255,0.10)` | Fields and tracks inside glass (the sidebar search, a pinned segmented track) |
| `--vibrant-separator` | `rgba(255,255,255,0.18)` | Hairlines inside menus, sheets, sidebars and bars |

- **MUST:** on any Liquid Glass or standard material, text, glyphs, fills and separators use the `--vibrant-*` tokens.
- On platters and the canvas they use `--label-*`, `--fill-*` and `--separator`.
- Over clear glass, symbols and text are white with `--lg-clear-shadow-text`. Apple's clear glass is meant to carry symbols, not text.

### 9.6 Accessibility settings

- **Reduce Transparency** *(HIG: glass appearance "can differ in response to … reduce transparency or increase contrast")*:
  - every `--lg-tint-*` and `--mat-*` becomes opaque: `#1c1c1e` for control, bar and thin, `#2c2c2e` for panel, sheet, regular and thick;
  - `backdrop-filter: none`;
  - the rim becomes a 1px `--vibrant-separator`;
  - clear glass becomes `rgba(0,0,0,0.6)` with a 1px rim;
  - glass that re-points its own tint and filter by size (a bar, a panel, a sheet, §9.3) is opaque too (R3-content-B3, 2026-12-13): `--lg-filter-control`, `--lg-filter-bar` and `--lg-filter-panel` are `none`; the phone tab bar and its search circle take no `backdrop-filter`, and the guide's sticky hours bar, channel column and corner are `background: var(--platter-solid); backdrop-filter: none`. Normal mode is unchanged (`nav.glass` keeps `blur(12px) saturate(1.9)`).
  - **every material tint is opaque at the root** (the designer, 2026-12-14, R5-item-video-2), so no surface is listed one by one: `--lg-tint-control` and `--lg-tint-control-dim` are `--platter-solid-2` (#2c2c2e); `--lg-tint-bar`, `--lg-tint-bar-dim`, `--lg-tint-panel` and `--lg-tint-sheet` are `--platter-solid` (#1c1c1e). The block follows the :root that sets the -dim tints and the Increase Contrast block that raises them. The top bar's glass (the back capsule, prev and next, the search circle, the tablet's sections capsule and sidebar toggle), every `.glass` and `.glass-pill`, the tab bar and the hero's buttons compute an opaque fill and no `backdrop-filter`.
- **Increase Contrast:**
  - a field takes a 1px `--label-3` edge, and a focused one that edge and its 3px `--tint-ring` halo together, never one for the other (§5.3);
  - tints gain 0.15 alpha;
  - `--lg-edge` and the rim become `inset 0 0 0 1px rgba(255,255,255,0.5)`;
  - `--vibrant-label-2` becomes 0.85 and `--vibrant-label-3` becomes 0.6;
  - system colours switch to their accessible values (§10.3).

### 9.7 Refraction and the liquid-glass-react techniques

I read [rdev/liquid-glass-react](https://github.com/rdev/liquid-glass-react) (MIT): `src/index.tsx`, `src/shader-utils.ts`, and `src/utils.ts`, which holds the displacement maps as JPEG data URIs. How it builds its glass:

- **Refraction:** a layer carrying `backdrop-filter: blur() saturate()` also carries `filter: url(#svg)`. The SVG filter loads a displacement map with `feImage` and runs `feDisplacementMap`, three times with slightly different scales, one per colour channel. `feColorMatrix` isolates the channels, `feBlend mode=screen` recombines them, and an edge mask built from the map confines this chromatic aberration to the rim.
- **Maps and modes:** `standard`, `polar` and `prominent` are different static maps. `shader` builds a map on a canvas from a rounded-rectangle signed distance field with a smoothstep edge band.
- **Elasticity:** pointer tracking within 200px of the glass stretches it with `scaleX`/`scaleY` and drags it toward the pointer.
- **Specular border:** two 1.5px masked borders (`mask-composite: exclude`) with an angled linear gradient whose angle follows the pointer, blended `screen` and `overlay`, plus inset 0.5px white rims.
- **Glare:** on hover and press, radial white highlights from the top centre, blended `overlay`.
- **Over light:** an `overLight` mode adds a black 20% layer.
- **Browser support:** the README says "Safari and Firefox only partially support the effect (displacement will not be visible)", and the code skips the filter on Firefox outright.

| Technique | Verdict | Why |
| --- | --- | --- |
| Specular rim (masked gradient border) | **Adopt, all browsers** | Pure CSS (`mask-composite: exclude`), works in Safari, Firefox and Chromium. It reads as Liquid Glass's lit edge. One `::after` per surface, with a fixed angle (§9.4). The pointer-driven angle is rejected (§9.4). |
| Inset edge highlights (0.5px white rim, 1–3px inner glow) | **Adopt, all browsers** | `--lg-edge` |
| Hover and press light (radial highlight) | **Adopt, all browsers** | The control's `::after` under its label (`z-index: -1` in its own stacking context), or a background layer on a control whose `::after` is its edge light; no blend mode. The `::before` stays the hit region (§5.10). Its strength and reach are the registered properties `--light-a` and `--light-r`, so they transition (§12.1). |
| Text shadow under content on glass | **Adopt, clear glass only** | Legibility over art, as `drop-shadow(var(--lg-clear-shadow-text))` |
| "Over light" dark layer | **Adopt, as HIG's 35% dim** | `[data-dim]` on clear glass over posters and the top of the phone hero |
| Displacement refraction (`feDisplacementMap`) | **Adopt as a Chromium-only progressive enhancement, on small functional glass only**: the tab bars, toolbar groups and circles, back capsule, prev/next, selection bar | Safari and Firefox do not apply it, and they keep the full static recipe. The owner's desktop is Chromium on Linux, so the enhancement is seen. On small elements the per-frame cost while the page scrolls underneath is acceptable. Never on the sidebar, menus, sheets or anything carrying paragraphs: Apple keeps those legible, and their area makes the filter expensive. |
| Shader-mode map (rounded-rectangle SDF on a canvas) | **Adopt, for the Chromium enhancement** | A static stretched map warps capsules of different aspect ratios. Generating one map per element size gives a correct edge band. |
| Chromatic aberration (per-channel displacement) | **Reject** | Three displacement passes and two blends per frame, invisible at 34–58px controls, and Apple's UI glass shows no colour fringing at control scale |
| `polar` and `prominent` maps | **Reject** | Stronger stylised distortions; Apple's refraction is confined to the rim |
| Elasticity (stretching and dragging toward the pointer) | **Reject** | It moves a target while someone aims at it, which fails the 28px pointer-target rule in spirit, and no Apple desktop control does it. The press swell Apple does use is covered by the switch knob (§9.3) and the tab bar lens: `scale: 1.06` over `--dur-2 --ease-spring` while pressed. |

**The Chromium enhancement, exactly:**

```js
// ui/static/glass-lens.js (new, about 60 lines). Runs once, and again on resize (debounced 150ms).
(() => {
  const chromium = navigator.userAgentData?.brands?.some(b => b.brand === "Chromium");
  const reduce = matchMedia("(prefers-reduced-transparency: reduce), (prefers-reduced-motion: reduce)");
  if (!chromium || reduce.matches) return;
  document.documentElement.dataset.lens = "";
  const NS = "http://www.w3.org/2000/svg", svg = document.createElementNS(NS, "svg");
  svg.setAttribute("aria-hidden", "true"); svg.style.cssText = "position:absolute;width:0;height:0";
  document.body.append(svg);
  const made = new Map();
  function map(w, h, r, band) {                       // rounded-rect SDF -> outward-normal displacement in R/G
    const c = document.createElement("canvas"); c.width = w; c.height = h;
    const g = c.getContext("2d"), img = g.createImageData(w, h), d = img.data;
    for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
      const px = x + 0.5 - w / 2, py = y + 0.5 - h / 2;
      const qx = Math.abs(px) - (w / 2 - r), qy = Math.abs(py) - (h / 2 - r);
      const ox = Math.max(qx, 0), oy = Math.max(qy, 0), len = Math.hypot(ox, oy);
      const sdf = Math.min(Math.max(qx, qy), 0) + len - r;          // < 0 inside
      const t = Math.min(Math.max(1 + sdf / band, 0), 1), m = t * t;  // 0 in the middle, 1 at the rim
      let nx = len > 0 ? ox / len : (qx > qy ? 1 : 0), ny = len > 0 ? oy / len : (qy >= qx ? 1 : 0);
      nx *= Math.sign(px) || 1; ny *= Math.sign(py) || 1;
      const i = (y * w + x) * 4;
      d[i] = 128 + nx * m * 127; d[i + 1] = 128 + ny * m * 127; d[i + 2] = 128; d[i + 3] = 255;
    }
    g.putImageData(img, 0, 0); return c.toDataURL();
  }
  function apply(el) {
    const b = el.getBoundingClientRect(), w = Math.round(b.width), h = Math.round(b.height);
    if (!w || !h) return;
    const r = Math.min(parseFloat(getComputedStyle(el).borderTopLeftRadius) || h / 2, h / 2);
    const key = `${w}x${h}r${Math.round(r)}`, id = `lg-lens-${key}`;
    if (!made.has(key)) {
      const f = document.createElementNS(NS, "filter");
      f.id = id; f.setAttribute("x", "0"); f.setAttribute("y", "0"); f.setAttribute("width", "100%"); f.setAttribute("height", "100%");
      f.setAttribute("color-interpolation-filters", "sRGB");
      f.innerHTML = `<feImage href="${map(w, h, r, Math.min(h / 2, 14))}" width="${w}" height="${h}" preserveAspectRatio="none" result="m"/>`
                  + `<feDisplacementMap in="SourceGraphic" in2="m" scale="-18" xChannelSelector="R" yChannelSelector="G"/>`;
      svg.append(f); made.set(key, id);
    }
    el.style.setProperty("--lg-lens", `url(#${id})`);
  }
  const run = () => document.querySelectorAll("[data-lens-target]").forEach(apply);
  run(); let t; addEventListener("resize", () => { clearTimeout(t); t = setTimeout(run, 150); });
  document.body.addEventListener("htmx:afterSettle", run);
})();
```

```css
html[data-lens] [data-lens-target] { backdrop-filter: var(--lg-lens) var(--_filter); }
```

- `data-lens-target` goes on: `[data-tabbar]`, `[data-tabbar-search]`, the toolbar's `[data-slot="button-group"]`, standalone toolbar circles, `[data-back]`, `[data-neighbours]` and `[data-selection-bar] > *`.
- **MUST:** under `prefers-reduced-transparency` or `prefers-reduced-motion`, the script does nothing and the static recipe shows.
- **MUST:** the enhancement never carries information. A page reads the same in Safari and Firefox.

---

## 9a. Parallax and focus lift

**Apple's definition** *(HIG Images › Parallax effect; Focus and selection)*:

> "Parallax is a subtle visual effect the system uses to convey depth and dynamism when an element is in focus. As an element comes into focus, the system elevates it to the foreground, gently swaying it while applying illumination that makes the element's surface appear to shine."

Further rules from the same pages:

- "Keep layering simple and subtle. Parallax is designed to be almost unnoticeable."
- "Keep text in the foreground."
- "Leave a safe zone around the foreground layers", because focused content scales and is cropped.
- "Because focusing an item often increases its scale … make sure the larger item doesn't crowd the surrounding interface."
- "Avoid using only color to indicate focus. Subtle scaling and responsive animation are the primary ways to denote interactivity."

Apple publishes no numbers for any of this. The values below are ours, sized so the effect stays "almost unnoticeable" at desktop distance.

### 9a.1 Where it applies

| Surface | Parallax | Notes |
| --- | --- | --- |
| Library posters (Movies, TV, Anime, Comics, Audiobooks, Books) | **Yes** | `[data-library-grid] [data-slot="item"]` |
| Artist circles (Music library) | **Yes**, with tilt limited to 4° | Circular art; the sheen is clipped by the circle |
| Album squares and book covers in the artist and author grids | **Yes** | `[data-album-tile]`, `[data-book-tile]` |
| Add results posters | **Yes** | `[data-add-hit]` |
| Season posters (once the shelf ships) | **Yes** | n/a |
| Hero art, page backdrops | **Never** | Background content stays still *(HIG Layout: background content extends under bars; it does not move with the pointer)* |
| Large header artwork (an album's or book's own cover in its header) | **Never** | Not a navigable item |
| List thumbnails, channel logos, glyph tiles, any art under 96px | **Never** | Too small to read as depth |
| Glass controls, buttons, rows, cards, platters | **Never** | They have their own press and glare response (§9.4) |
| Guide programme cells | **Never** | n/a |

### 9a.2 Tokens (new)

| Token | Value | Meaning |
| --- | --- | --- |
| `--parallax-perspective` | `800px` | The first function of the hovered art's own transform (`perspective(...)`), never a `perspective` on the tile (2026-12-13: flat at rest) |
| `--parallax-tilt` | `6deg` (4deg on circles) | Maximum rotation per axis at the tile's edge |
| `--parallax-lift` | `1.05` | Scale on hover or focus. At 184px a poster grows 9px, 4.6px per side, inside the 24px gap. tvOS leaves 40pt between 160pt posters for the same reason *(HIG Layout, tvOS grids)*. |
| `--parallax-art-shift` | `2px` | Background layer (the art) travels against the tilt; the art scales to `1.06` while lifted, which is its 3% safe zone |
| `--parallax-front-shift` | `4px` | Foreground layer (status glyph, rating chip, selection mark) travels with the tilt |
| `--parallax-sheen` | `radial-gradient(120% 80% at var(--sx, 50%) var(--sy, 0%), rgba(255,255,255,0.24), rgba(255,255,255,0) 55%)` | Specular light following the pointer |
| `--parallax-shadow` | `0 18px 36px -12px rgba(0,0,0,0.65), 0 6px 12px rgba(0,0,0,0.25)` | Grows from `--shadow-1` |
| `--parallax-in` | `var(--dur-3) var(--ease-out)` | Lift, shadow, sheen in |
| `--parallax-track` | `90ms linear` | Following the pointer |
| `--parallax-out` | `var(--dur-4) var(--ease-spring)` | Settling back |

There is **no idle sway**. tvOS sways a focused item because the remote rests on it. On the web the pointer moves the tile, and a self-moving poster distracts.

### 9a.3 Behaviour by input

- **At rest, every input** (2026-12-13, the designer's ruling R4-content-B1; library cards, Add New hits, artist album tiles, author book tiles): the art is flat. Its transform is `none`, the tile has no `perspective` and the art no `will-change`, so a tile at rest is no 3D context and no compositor layer of its own (Music held 288 layers and a Movies wheel step cost about 250 ms of Layerize; flat, both tabs hold about 24 layers and a wheel step costs half). Only the tilting tile is 3D (`[data-parallax][data-tilting]`, which parallax.js sets on a pointer's move over it and clears on leave; 2026-12-14, R5-carried-review-00e-9: keyed on `:hover`, a wheel with the pointer still made every card passing under it a 3D layer); leaving eases it back to `none` over `--parallax-out`. The 2D lift on hover and focus stays.
- **Pointer** (`(hover: hover) and (pointer: fine)`):
  - hover lifts the tile (scale, shadow, sheen) and tilts it toward the pointer;
  - the art shifts against the tilt and the foreground with it;
  - leaving settles it back with a spring.
- **Keyboard focus:**
  - lift, shadow, a static sheen at the top centre, and the 3px tint ring on the art;
  - no tilt, because there is no pointer position: the lift is 2D, `transform: scale(var(--parallax-lift))`, with no perspective.
- **Touch:** no hover, tilt or lift. A press shrinks the art to `0.97` over `--dur-1`, the TV app's press response, and releases with `--ease-spring`.
- **Select mode:** no tilt and no lift; the selection ring only. parallax.js tilts no tile inside `[data-selecting]`, and the focus lift skips a card whose link is a checkbox (`[data-card-link]:not([role="checkbox"]):focus-visible`), so select mode needs no rule of its own over every card.
- **Reduced motion:** no tilt, shift or scale; hover and focus show only the shadow and the static sheen.

### 9a.4 Implementation

**Script.** `ui/static/parallax.js` **(new, about 35 lines)**: a delegated `pointermove` and `pointerleave` on `document` for `[data-parallax]`. It runs only when `matchMedia("(hover: hover) and (pointer: fine)")` matches and reduced motion does not.

On each animation frame it sets these on the tile:

- `--px` and `--py` in [−1, 1], from the pointer position within the art's rectangle;
- `--sx` and `--sy` as percentages, for the sheen;
- `data-tilting`.

On leave it removes them.

The script uses only transforms and custom properties: no layout reads beyond one `getBoundingClientRect` per frame of the hovered tile, and no WebGL.

**CSS:**

```css
/* In a library grid the art stands above the card's link and takes no
   pointer: the hover bar's buttons, inside it, take their press, and a press
   anywhere else on the poster falls through to the link (R4-grids-video-1). */
[data-library-grid] [data-card-art] { z-index: 2; pointer-events: none; }
/* Flat at rest: no perspective on the tile, no will-change on the art. */
[data-parallax] [data-card-art] {
  transform: none;
  transition: transform var(--parallax-out), box-shadow var(--parallax-in);
}
@media (hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference) {
  [data-parallax][data-tilting] [data-card-art] {
    transform: perspective(var(--parallax-perspective)) rotateX(calc(var(--py, 0) * var(--parallax-tilt) * -1)) rotateY(calc(var(--px, 0) * var(--parallax-tilt))) scale(var(--_lift, 1));
  }
}
@media (prefers-reduced-motion: no-preference) {
  [data-card-link]:not([role="checkbox"]):focus-visible ~ [data-card-art],
  [data-parallax] [data-card-art]:has(:focus-visible),
  [data-add-hit]:has(:focus-visible) > [data-add-poster] { transform: scale(var(--_lift, var(--parallax-lift))); }
}
[data-parallax][data-tilting] [data-card-art] { transition: transform var(--parallax-track), box-shadow var(--parallax-in); }
[data-parallax] [data-card-art] img {
  scale: var(--_art-scale, 1);
  translate: calc(var(--px, 0) * var(--parallax-art-shift) * -1) calc(var(--py, 0) * var(--parallax-art-shift) * -1);
  transition: scale var(--parallax-in), translate var(--parallax-out);
}
[data-parallax] [data-parallax-front] {
  translate: calc(var(--px, 0) * var(--parallax-front-shift)) calc(var(--py, 0) * var(--parallax-front-shift));
  transition: translate var(--parallax-out);
}
[data-parallax] [data-card-art]::before {
  content: ""; position: absolute; inset: 0; z-index: 1; border-radius: inherit; pointer-events: none;
  background: var(--parallax-sheen); opacity: 0; transition: opacity var(--parallax-in);
}
@media (hover: hover) and (pointer: fine) {
  [data-parallax]:hover { --_lift: var(--parallax-lift); --_art-scale: 1.06; z-index: 5; }
  [data-parallax]:hover [data-card-art] { box-shadow: var(--parallax-shadow); }
  [data-parallax]:hover [data-card-art]::before { opacity: 1; }
}
[data-parallax]:has(:focus-visible) { --_lift: var(--parallax-lift); z-index: 5; }
[data-parallax]:has(:focus-visible) [data-card-art] { box-shadow: 0 0 0 3px var(--tint), var(--parallax-shadow); }
[data-parallax]:has(:focus-visible) [data-card-art]::before { opacity: 1; }
@media (hover: none) {
  [data-parallax]:active [data-card-art] { transform: scale(0.97); transition: transform var(--dur-1) var(--ease-out); }
}
/* Select mode: parallax.js sets no data-tilting inside [data-selecting]. */
@media (prefers-reduced-motion: reduce) {
  [data-parallax] [data-card-art], [data-parallax] [data-card-art] img, [data-parallax] [data-parallax-front] {
    transform: none; translate: none; scale: none; transition: box-shadow var(--parallax-in);
  }
}
```

**Replace (today's shadcn and Tailwind defaults):**

- `input.css`, the `[data-library-grid] [data-slot="item"]` rules:
  - the `transition: translate …, scale …` and the `:hover { translate: 0 -2px; scale: 1.04; z-index: 5 }` go;
  - the `:hover [data-card-art] { box-shadow: var(--shadow-2) }` goes;
  - the parallax rules replace them;
  - the selected and focus-ring rules stay, folded into the parallax focus rule.
- `ui/views/artist.templ:238` and `ui/views/author.templ:97`:
  - remove `transition-transform group-hover/tile:scale-[1.03]` from the `<img>`;
  - put `data-parallax` on the tile link and `data-card-art` on the art wrapper.
- `ui/views/library.templ:249`:
  - remove `shadow-lg shadow-black/40 ring-1 ring-white/10` from `[data-card-art]`; the theme owns the art's shadow;
  - add `data-parallax` to the card;
  - add `data-parallax-front` to the status glyph and the rating chip.
- `ui/views/add.templ`: `data-parallax` on each hit tile, `data-card-art` on `[data-add-poster]`'s wrapper.
- **MUST NOT:** any view writes `hover:scale-*`, `group-hover:scale-*`, `hover:-translate-*` or `hover:shadow-*` on art (V20).

---

## 10. Colour roles

### 10.1 Rules *(HIG Color)*

- **MUST:** one meaning per colour *(HIG: "Avoid using the same color to mean different things")*. Gold is the tint: actions, selection, progress, focus and sidebar glyphs *(HIG macOS: the accent colour customises "buttons, selection highlighting, and sidebar icons")*. Gold is never status and never decoration.
- **MUST:** Liquid Glass carries colour sparingly *(HIG: "Apply color sparingly to the Liquid Glass material … To emphasize primary actions, apply color to the background rather than to symbols or text … Refrain from adding color to the background of multiple controls")*.
  - The tinted gold glass is the one prominent action per view.
  - Symbols and labels on glass are monochrome (`--vibrant-*`), except a status glyph in its tone.
- **MUST:** state is never colour alone *(HIG: "use text labels or glyph shapes")*.
- **MUST:** colours come from tokens.
  - Apple says "Avoid hard-coding system color values". The web cannot read them from the system, so we keep Apple's published values in exactly one place, the `:root` token block, and nowhere else (C13).

### 10.2 Backgrounds, labels, fills and separators

These map to Apple's grouped hierarchy *(HIG Color, iOS: use the grouped set for grouped tables; "Primary for the overall view; Secondary for grouping content … Tertiary for grouping content within secondary elements")*:

| Apple | Ours | Value (dark) |
| --- | --- | --- |
| systemGroupedBackground (primary) | `--canvas` | `#050507` plus the UltraBlur |
| secondarySystemGroupedBackground | `--platter` (translucent) / `--platter-solid` | `rgba(28,28,30,0.68)` / `#1c1c1e` |
| tertiarySystemGroupedBackground | `--fill-4` in a platter / `--platter-solid-2` | `rgba(118,118,128,0.18)` / `#2c2c2e` |
| label | `--label-1` | `#f5f5f7` |
| secondaryLabel | `--label-2` | `rgba(235,235,245,0.62)` |
| tertiaryLabel, placeholderText | `--label-3` | `rgba(235,235,245,0.36)` |
| quaternaryLabel | `--label-4` | `rgba(235,235,245,0.18)` |
| systemFill … quaternarySystemFill | `--fill-1` … `--fill-4` | `rgba(120,120,128,.36/.32)`, `rgba(118,118,128,.24/.18)` |
| separator | `--separator` | `rgba(255,255,255,0.10)`; 0.16 at 2x |
| opaqueSeparator | `--separator-opaque` **(new)** | `#38383a` |
| link | `--tint` | Links are interactive, so they take the tint |

### 10.3 System colours: the iOS 26 values *(HIG Color, system colours table)*

Today's tokens hold the iOS 18 values (`--red: #ff453a`, `--blue: #0a84ff`, `--indigo: #5e5ce6`, …). The HIG now publishes new defaults and separate Increase-Contrast values.

- **MUST:**
  - `--<hue>` is the **default dark** value, for fills, glyphs, tiles and chart series;
  - `--<hue>-text` is the **accessible dark** value, for status text up to 17px;
  - under `prefers-contrast: more`, `--<hue>` also takes the accessible value.

| Token | Default dark (`--<hue>`) | Accessible dark (`--<hue>-text`, and `--<hue>` under Increase Contrast) |
| --- | --- | --- |
| red | `#ff4245` | `#ff6165` |
| orange | `#ff9230` | `#ffa056` |
| yellow | `#ffd600` | `#fedf43` |
| green | `#30d158` | `#4ad968` |
| mint | `#00dac3` | `#54dfcb` |
| teal | `#00d2e0` | `#3bddec` |
| cyan | `#3cd3fe` | `#6dd9ff` |
| blue | `#0091ff` | `#5cb8ff` |
| indigo | `#6d7cff` | `#a7aaff` |
| purple | `#db34f2` | `#ea8dff` |
| pink | `#ff375f` | `#ff8ac4` |
| brown | `#b78a66` | `#dba679` |
| gray | `#8e8e93` | `#aeaeb2` |

- The status roles follow:
  - `--status-ok: var(--green-text)`;
  - `--status-busy: var(--blue-text)`;
  - `--status-warn: var(--orange-text)`;
  - `--status-fail: var(--red-text)`;
  - `--status-idle: var(--gray)`.
- The palette remap in `@theme` (the views' `*-300` / `*-500` steps) points at `--<hue>-text` / `--<hue>` until V6 empties it.

### 10.4 Role utilities

| Role | Utility |
| --- | --- |
| Labels | `text-label-1` … `text-label-4` |
| Vibrant labels (on glass and materials) | `text-vibrant-1` … `text-vibrant-4` **(new)** |
| Fills | `bg-fill-1` … `bg-fill-4` (**add 1 and 2**) |
| Separators | `border-separator`, `border-separator-opaque` **(new)** |
| Tint | `text-tint`, `bg-tint`, `bg-tint-fill` |
| Status | `text-status-{ok,busy,warn,fail,idle}`, `bg-status-*/16` **(new: `--color-status-*` in `@theme`)** |
| System colours for tiles and charts | `bg-sys-{red,…,gray}` **(new: `--color-sys-*`)** |

### 10.5 Contrast

- **MUST:** text is at least **4.5:1** up to 17pt and at least **3:1** from 18pt or bold *(HIG Accessibility)*, measured against the worst backing: a platter, or glass over a white poster.
- **MUST:** every custom colour has an increased-contrast variant *(HIG Color: "supply … an increased contrast option for each variant")*. These are the accessible values above and the strengthened label, fill and separator tokens.

## 11. Elevation

| Token | Use |
| --- | --- |
| `--shadow-1` | Posters, art, the switch knob, clear glass |
| `--shadow-2` | Glass controls, sidebar, tab bar |
| `--shadow-3` | Menus, popovers, toasts |
| `--shadow-4` | Sheets, dialogs |

- **MUST:** platters have no drop shadow.
- **MUST:** views do not write `shadow-sm|md|lg|xl|2xl|inner` or `shadow-black/*` (today `shadow-2xl` ×12 and `shadow-black` ×13). Expose `shadow-elev-1` … `shadow-elev-4` **(new: map `--shadow-elev-N` in `@theme`)**.

---

## 12. Motion

| Token | Value | Use |
| --- | --- | --- |
| `--dur-1` | 100ms | Content press (scale 0.96); the press light coming on |
| `--dur-2` | 180ms | Hover, colour, fill; interactive glass flexing out (§12.1) |
| `--dur-3` | 280ms | Menu open, segment change, title collapse, switch knob |
| `--dur-4` | 420ms | Sheet, sidebar overlay |
| `--ease-out` | `cubic-bezier(0.22, 1, 0.36, 1)` | Default |
| `--ease-in-out` | `cubic-bezier(0.65, 0, 0.35, 1)` | Scroll-to (Guide "Now") |
| `--ease-sheet` | `cubic-bezier(0.32, 0.72, 0, 1)` | Sheets |
| `--ease-spring` | the `linear(…)` spring | Switch knob, segment lens, toast, interactive glass's flex and release |

- **MUST:** CSS transitions and animations use only these tokens. A literal `ms` appears only in the reduced-motion guard's `1ms` (`TestStyleMotionUsesTheDurationTokens` fails on one).
- **MUST (R3-content-B3, 2026-12-13): the Tailwind defaults are the tokens.** `@theme` sets `--default-transition-duration: var(--dur-2)` and `--default-transition-timing-function: var(--ease-out)`, so every bare `transition` and `transition-colors` utility runs 180 ms on `--ease-out`. The vendored components' literals are written over by rules keyed on their slots, never by editing `ui/components`: `[data-slot=sidebar-gap]`, `sidebar-container` and `[data-sidebar=group-label]` take `--dur-3` on `--ease-sheet` (the docked collapse at 64rem and up is the sheet's curve, not 200 ms linear), and the 48-64rem drawer enters over `--dur-4` and leaves over `--dur-3` on `--ease-sheet`, the sheet's rule (2026-12-14, R5-lens-motion-2); `sidebar-menu-button` `--dur-2` `--ease-out`; `sheet-overlay` and `sheet-content` 420 ms in and 280 ms out on `--ease-sheet`; the menu family's, select's, popover's, dialog's and alert's own 100 ms tw-animate keyframes are gone (`animation: none`), each moving by the transitions below (2026-12-13, R4-overlay-B2); the selection toolbar's Select button changes colour and opacity only. Every `transition` item in our own CSS names a curve, and recharts' inline 400 ms tooltip is `--dur-4` `--ease-out`.
- **MUST (2026-12-13, R4-overlay-B2, R4-lens-motion-1, R4-lens-bottom-5: a tablet's sheet faded in over 100 ms): every overlay moves by transition, never by keyframes,** so a close during the open (Escape at 80 ms) reverses from where the layer stands and never snaps to its open place first. The open resting style is the end state; the runtime's `[data-starting-style]` and `[data-ending-style]` are the off state, and so is `[data-closed]` (a menu is drawn closed while it is positioned, before its open); `transform`, never the `translate` property. This covers `dialog-content`, `alert-dialog-content`, their overlays, the pending frame (`@starting-style`, it is no runtime popup) and the menu family. The dialog runtime keeps the popup until its transitions end (`getAnimations()`).
- **MUST:** a sheet's exit mirrors its entrance (2026-12-08). The phone's sheet (under 40rem) and the short-landscape card are off at `translateY(calc(100% + .5rem))`, rising over `--dur-4` and leaving over `--dur-3`, both on `--ease-sheet`, the scrim's opacity over the same durations. From 40rem on touch (`pointer: coarse`, the tablet's centred card) the sheet rises from below the window, off at `translateY(calc(50dvh + 50%))`, `--dur-4` in and `--dur-3` out on `--ease-sheet`. On the pointer tier from 40rem it is off at opacity 0 and `scale(.96)`, `--dur-3` in and `--dur-2` out on `--ease-out`. An alert opens from opacity 0 and `scale(1.06)` over `--dur-3` `--ease-out` and leaves by opacity alone over `--dur-2`. A sheet landing in its pending frame (`[data-instant]`) has no entering transition (its frame entered); its detent glide is kept and its close is a normal close. The Live TV Filter and Add Channels sheets are `views.Sheet`s (§4.5.4, "Other bottom surfaces"), so they slide by this rule, and fade under reduced motion, with no motion of their own.
- **MUST:** every menu-family popup (dropdown, menubar and context menus and their submenus, select, popover) is off at opacity 0 and `scale(.96)` about `var(--transform-origin)`, entering over `--dur-3` `--ease-out` and leaving over `--dur-1`; none keeps the vendored 100 ms zoom.
- **MUST:** under `prefers-reduced-motion: reduce`:
  - no scale, lift or slide;
  - every overlay (sheets, alerts, the pending frame, the menu family) moves by its opacity alone, in and out, over `--dur-2` (the one duration that outranks the `1ms` guard); a sheet that landed in its pending frame (`data-instant`) skips only the entering fade and leaves fading as every sheet does, never in one frame (`[data-starting-style]:not([data-instant])`, 2026-12-14, R6-closeout-review-5);
  - the title collapse is instant;
  - the scroll-driven fades are off.

### 12.1 Interactive glass

Apple: Liquid Glass "reacts to interaction by scaling, bouncing, and shimmering" *(WWDC25 323, Build a SwiftUI app with the new design)*; when you press it, "the material illuminates from within ... starting right under your fingertips, the glow spreads throughout the element" *(WWDC25 219, Meet Liquid Glass)*. A control in the content layer is not glass and keeps the content press.

- **Interactive glass** is every control in the navigation layer: the chrome's circles, capsules and groups (toolbar, top bar, tablet bar, page and head actions, including the Select toggle and menu triggers), the back capsule, prev and next, the tab bars, the selection and bulk bars, the hero's clear glass, a poster's action bar and the one prominent action. The selector list is in `input.css` ("Interactive Liquid Glass") and, the same, in `glass.js`'s `GLASS` (`TestGlassJSMatchesTheCSS`).
- **Rest.** No light (`--light-a: 0`).
- **Hover** (fine pointer only): light at half strength (`--light-a: 0.5`, reach `--light-r: 95%`) along the top edge under the pointer.
- **Press:**
  - the light at full strength (`--light-a: 1`), spreading from where the press landed (`--light-r: 150%`); it comes on at `--dur-1` and spreads at `--dur-3`;
  - the control flexes out by `--press-flex` (0.06; the tab bars' items 0.04) at `--dur-2` on `--ease-spring`, and springs back with the bounce at `--dur-3` on release;
  - no translate, no dimming, no brightness change: the prominent action keeps its fill.
- **A segment joined to others in one capsule** (a `.glass-pill`'s items, prev and next) lights but does not flex: `--press-flex: 0`, so it never grows past the capsule's edge.
- **The selected segment of a segmented control** (the lens) flexes 0.04 on the spring under a press, as iOS 26's segmented thumb does; an unselected one darkens to `--fill-2`.
- **Content controls:**
  - a gray or plain button presses in (scale 0.96 at `--dur-1`);
  - a plain button that opens a menu darkens to `--fill-2`;
  - a select trigger is a gray pop-up button: `--fill-2` under the pointer, `--fill-1` pressed;
  - a text control (a link in a line of text, a tinted disclosure) dims to half opacity while pressed.
- **Reduced motion** sets `--motion: 0`: the light still answers, nothing flexes.

---

## 13. Accessibility checklist

Each line is a MUST.

1. Targets meet §5.10 (44 on touch, 28 on pointer).
2. Focus: `outline: 2px solid var(--tint); outline-offset: 2px` on every focusable element (the base layer's `:where(button, input, select, textarea, [role=...]):focus-visible` default means no control falls back to the UA's auto ring); fields use the 3px `--tint-ring` halo; posters a 3px ring on the art. A segment of a joined capsule (`.glass-pill`) rings inside, `outline-offset: -2px`, at the segment's own corners (the leading segment's leading corners round, the trailing one's trailing), so the ring never crosses the capsule's edge. The trailing segment is found as the pill's last `button` (a menu's popup follows its trigger as an empty sibling, so it is never `:last-child`), and its 9999px corners are written in the utilities layer because the button group's own `rounded-r-md!` is `!important`. A full-bleed row rings inside too (2026-12-14, R5-lens-input-1): a settings list's card (`[data-settings-list] [data-slot="card"]:has([data-row-open]:focus-visible)`), an Import Lists card's link and a season's row take the 2px tint at `outline-offset: -2px` on the row itself, since their own edge is the list's or the screen's and a ring outside it is clipped; the link inside draws none of its own, and a pointer press rings nothing (`:focus-visible`).
3. Contrast meets §10. `--label-3` is never content.
4. Reduced motion, reduced transparency and increased contrast each have a capture in every review round (`shots/rN/a11y/`).
5. Type is in `rem`, so browser zoom and the minimum font-size setting scale it. This is the web's stand-in for Dynamic Type.
6. Every icon-only control has an `aria-label`, plus a tooltip on the pointer tier: a `title` equal to the `aria-label` (the designer, 2026-12-14, R6-lens-input-3; the search circles, Add New, a hub's "More for …", Activity's Details and More actions and the sidebar's toggles included; every selection mark too, `views.selectMark`: a table row's circle and Channels' "Select every channel", R6-closeout-review-7).
7. Every colour that carries state comes with a glyph or a word.
8. A hidden sidebar is never focusable (R3-content-B3, 2026-12-13): the 48-64rem drawer while collapsed and the docked sidebar a reader has hidden are `visibility: hidden` once their slide-out has run (`transition: visibility 0s linear var(--dur-3)`); expanded they are visible at once. Tab never lands off-screen (no stop at x < 0), "Show the sidebar" is within three presses, and Escape from the open drawer returns focus to it. The phone's sheet is the dialog's.
9. The skip link (the first Tab stop) stands inside the safe area (the designer, 2026-12-14, R5-carried-review-00e-3): `[data-skip-link]:focus` is fixed at `top: calc(var(--sat) + .5rem)`, `left: calc(var(--sal) + .5rem)`, z-index 75, above every bar of the chrome (the progress line's 70) and under a sheet's scrim (80): 70 from the top in the installed app, 70 from the side of a phone on its side. No focus stop is under a bar.

---

## 14. Enforcement: the guard tests

Add a Go test, `ui/style_guard_test.go`, that scans the sources with the regexes below and fails on a match that is not in the allow-list `ui/style_allowlist.txt`. Each allow-list line is `path:pattern:count  # reason`.

- A rule marked **ratchet** starts with today's count as its allow-list and only ever goes down.
- A rule marked **ban** has an empty allow-list from day one.

### 14.1 Views

The views are `ui/views/**/*.templ` and `ui/views/**/*.go`, excluding `*_templ.go` and `*_test.go`. Patterns apply to class strings and to Go string literals.

| # | Rule | Pattern (RE2) | Mode, today's count | Allowed exceptions |
| --- | --- | --- | --- | --- |
| V1 | No arbitrary type | `\btext-\[[^\]]+\]` | ban (10: `text-[13px]` ×5, `text-[10px]` ×3, `text-[15px]` ×2) | None. The tab bar label becomes `text-tabbar`. |
| V2 | No leading utilities | `\bleading-(none\|tight\|snug\|normal\|relaxed\|loose\|\d+\|\[[^\]]+\])` | ban (31) | `leading-none` only on an element whose sole child is an icon |
| V3 | No tracking utilities | `\btracking-[\w\[\].-]+` | ban (16 `tracking-tight`) | None |
| V4 | Weights in the ramp | `\bfont-(thin\|extralight\|light\|extrabold\|black)\b` | ban (0) | n/a |
| V5 | No Tailwind steps for content type | `\btext-(sm\|lg\|xl\|2xl\|3xl\|4xl\|5xl\|6xl)\b` in a view | ratchet (161) | `text-sm` only on a control that passes it to a vendored component; prefer the named styles |
| V6 | No raw palette | `\b(bg\|text\|border\|ring\|fill\|stroke\|outline\|from\|to\|via\|divide\|decoration\|shadow)-(red\|orange\|amber\|yellow\|lime\|green\|emerald\|teal\|cyan\|sky\|blue\|indigo\|violet\|purple\|fuchsia\|pink\|rose\|slate\|gray\|zinc\|neutral\|stone)-\d{2,3}` | ratchet (98) | None once migrated to `text-status-*` / `bg-status-*/16` |
| V7 | No white or black alphas | `\b(bg\|text\|border\|ring\|outline)-(white\|black)(/\d+)?\b` | ratchet (39) | `text-white` inside a `[data-hero]` or poster-overlay template (list each) |
| V8 | No arbitrary dimensions | `\b(h\|w\|size\|min-h\|min-w\|max-h\|max-w)-\[[^\]]+\]` | ratchet (47) | Only token expressions: `-\[(calc\()?var\(--[a-z0-9-]+\)` or the v4 shorthand `-\(--[a-z0-9-]+\)`. `max-w-[68ch]` becomes `max-w-(--measure-prose)`. The hero art's `h-[38rem] w-[72%]` is allowed with a reason. |
| V9 | No arbitrary spacing | `\b(p[xytrblse]?\|m[xytrblse]?\|gap(-[xy])?\|space-[xy]\|inset(-[xy])?\|top\|right\|bottom\|left\|translate-[xy])-\[[^\]]+\]` | ban (2) | Token expressions as in V8 |
| V10 | Spacing on the grid | `\b-?(p[xytrblse]?\|m[xytrblse]?\|gap(-[xy])?)-(\d+(?:\.\d+)?)\b` where the number is not in {0, 0.5, 1, 1.5, 2, 3, 4, 5, 6, 8, 10, 12, 16} | ratchet (count on first run) | None |
| V11 | Radius steps | `\brounded(-[trblse]{1,2})?(?:-\[[^\]]+\])?(?=\s\|"\|$)` (bare `rounded`) and `\brounded(-[a-z]+)?-\[[^\]]+\]` | ban (12: `rounded` ×10, `rounded-[8px]` ×2) | None |
| V12 | No partial corners | `\brounded-(t\|b\|l\|r\|s\|e\|tl\|tr\|bl\|br\|ss\|se\|es\|ee)-` | ratchet | A joined group's end caps (list each) |
| V13 | No control heights in views | in a `@button.Button(`, `@input.Input(`, `@selectbox.`, `@switch.`, `@toggle.` or `@tabs.Trigger(` call's `Class:` string: `\b(h\|min-h\|size\|w)-\d` | ban | `h-auto` (content cells) |
| V14 | No icon size inside controls | inside the children of a `@button.Button(`: `icon\.Props\{[^}]*Class:\s*"[^"]*\bsize-` | ban | None; the family sets it |
| V15 | Icon sizes in the set | `icon\.Props\{[^}]*\bsize-(?!(3\|3\.5\|4\|4\.5\|5\|5\.5\|6\|7\|11)\b)[\w.\[\]-]+` | ban (`size-[18px]` ×4 → `size-4.5`) | None |
| V16 | No ad-hoc shadows or blur | `\bshadow-(sm\|md\|lg\|xl\|2xl\|inner\|black(/\d+)?)\b`, `\bbackdrop-(blur\|saturate\|brightness)` | ratchet (27 / 1) | None once `shadow-elev-*` exists |
| V17 | No uppercase | `\buppercase\b` | ban | The guide's LIVE and NEW badges (two entries) |
| V18 | No inline style sizes | `style="[^"]*(font-size\|height\|width\|padding\|margin\|border-radius)\s*:` | ban | Computed geometry from data (guide cell offsets, progress widths): list each with its reason |
| V19 | Material hooks in the scale | `data-glass="(?!(control\|bar\|panel\|sheet\|clear\|tinted)")[^"]*"` and `data-material="(?!(ultrathin\|thin\|regular\|thick)")[^"]*"` | ban | None |
| V20 | No hover motion on art | `\b(group-)?hover(/[\w-]+)?:(-?translate\|scale\|rotate\|shadow)-` | ban (2: `group-hover/tile:scale-[1.03]` in `artist.templ` and `author.templ`) | None. Use `data-parallax` (§9a). |
| V21 | No legacy glass classes | `\bglass(-bar\|-pill)?\b` in a class attribute | ratchet | None once migrated to `data-glass` |

### 14.2 Theme CSS

The theme is `ui/static/input.css`, `primitives.css` and `modal.css`.

**Token blocks** are rule blocks whose selector is `:root`, `:root, .dark`, `@theme inline`, or the same selectors inside `@media`/`@supports` that only redefine custom properties.

| # | Rule | Check | Mode |
| --- | --- | --- | --- |
| C1 | Font sizes from tokens | Outside token blocks, `font-size:` must be followed by `var\(--(fs\|text\|ctl-fs)`, `inherit`, `1em` or `100%` | ban; today about 18 literals |
| C2 | Weights in the ramp | `font-weight:\s*(\d+)` where the number is not in {400, 500, 600, 700}, outside `@font-face` | ban; today 800 ×2, 100 ×2 (the `@font-face` range is exempt) |
| C3 | Leading from tokens | Outside token blocks, `line-height:` is `var\(--lh-`, `1` (glyph boxes) or `normal` | ban |
| C4 | Tracking from tokens | Outside token blocks, `letter-spacing:` is `var\(--(tracking\|ls-)`, `0` or `normal`; and the `--tracking:` declaration follows any `font-size: var(--fs-*)` in the same block | ban; today `0.02em` ×2 |
| C5 | Radius from tokens | `border-radius:` value is `9999px`, `50%`, `inherit`, `0` or `var\(--(radius\|r)-` | ban; today `8px` ×2, `12px` ×2, `7px`, `22px`, `18px` |
| C6 | Control sizes from tokens | In a rule whose selector names `[data-slot=…]`, `.group\/button`, `[data-chip]`, `[data-select-box]` or `[data-icon-tile]`: `(height\|min-height\|width\|min-width\|padding(-inline\|-block)?):\s*[0-9.]+(px\|rem)` | ratchet; target 0 outside token blocks |
| C7 | Colour literals only in tokens | `#[0-9a-fA-F]{3,8}\b\|rgba?\(` outside token blocks | ratchet (count on first run); the glass recipes move into tokens |
| C8 | Motion from tokens | `\b\d+m?s\b` in `transition`/`animation` outside token blocks, except `1ms` in the reduced-motion block | ban |
| C9 | One tier query | `@media[^{]*pointer:\s*coarse` must not contain `height`, `width`, `font-size`, `padding` or `min-` declarations | ban once §1 is done |
| C10 | No blur on content | A rule whose selector includes `[data-slot="card"]`, `.panel`, `[data-platter]`, `[data-grouped]` or `[data-slot="item"]` must not set `backdrop-filter` (other than `none`) | ban |
| C11 | Materials only from the scale | Outside token blocks, `backdrop-filter:` is `none`, `var\(--(_filter\|lg-[a-z-]*filter\|mat-[a-z]+-filter)\)` or, inside `html[data-lens]`, `var\(--lg-lens\) var\(--_filter\)` | ban |
| C12 | Glass and material fills from tokens | In a rule whose selector names `[data-glass`, `[data-material`, or a slot in §9.3's functional list, `background(-color)?:` references only `var(--_light`, `var(--_tint`, `var(--lg-` or `var(--mat-`, or is `none` | ban |
| C13 | System colours defined once | The hex values in §10.3 appear only inside the `:root` token block and its `prefers-contrast` override | ban |
| C14 | Parallax only through its tokens | `rotateX\|rotateY\|perspective` appear only in the §9a rule set | ban |
| C15 | No custom property on the root under a mark an interaction toggles | A rule whose selector is the root alone (`html…`, `:root…`, no combinator) and names a `[data-…]` attribute declares a custom property only when the attribute is a page fact written at a navigation (`data-with-bottom-bar`, `data-with-empty-nav-row`); a mark a press toggles sets the property on the elements that read it (the toasts' `--foot-clear`) | ban (`TestAnInteractionNeverRestylesTheDocument`) |
| C16 | No structural pseudo-class before a descendant combinator | In the theme and in the built `app.css`: `:first-child`, `:last-child`, `:only-child` and the `nth`/`of-type` kind never stand in a compound a descendant combinator follows; the rule is written on the element it styles, or one child combinator above a keyed subject, and carried further down in a private custom property (`--_pill-start`) | ban |
| C17 | A structural pseudo-class is never the first thing tested | In the theme and in the built `app.css`: a subject compound with a structural pseudo-class names a tag, a class, an id or an attribute of its own outside `:is()`/`:where()` (`th:last-child`, never `:is(th, td):last-child`), or stands under a parent named by a class or by an attribute other than `data-slot`. Tailwind's `space-y-N`, `divide-y` and `divide-border` fail it and are redrawn in `input.css` in the layer `between` | ban; three vendored rules pinned |

### 14.3 Runtime probe

`hack/ui-metrics/metrics.js` measures every element of every page at the three sizes against a running ui (Playwright and a Chromium; `node hack/ui-metrics/metrics.js <outdir>`, `BASE` the ui's URL) and groups what it finds by role, so an inconsistency shows as several signatures for one role. **Planned:** a gate (`make ui-metrics`) that fails on any value outside the allowed sets. Its config is `ui/static/style-ramp.json` **(new)**, generated from the tokens, so the guide, the CSS and the probe cannot disagree:

```json
{
  "tiers": {
    "touch":   { "fontSizes": [11,12,13,15,16,17,20,22,28,34], "lineHeights": {"11":[13],"12":[16],"13":[18,16],"15":[20],"16":[21],"17":[22,24],"20":[25],"22":[28],"28":[34],"34":[41]},
                 "controlHeights": [28,32,36,44,50,58], "switch": [63,28], "iconSizes": [12,14,16,18,20,22,24,28,44], "rowMin": 44, "hitMin": 44 },
    "pointer": { "fontSizes": [11,12,13,14,15,17,20,24,30], "lineHeights": {"11":[13],"12":[16,14],"13":[18],"14":[19,20],"15":[20,22],"17":[22],"20":[25],"24":[30],"30":[36]},
                 "controlHeights": [24,28,32,34,44], "switch": [45,20], "iconSizes": [12,14,16,18,20,22,24,28,44], "rowMin": 40, "hitMin": 28 }
  },
  "weights": [400,500,600,700],
  "radii": [0,5,6,7,8,10,12,14,16,18,20,28,34,"capsule","circle"],
  "trackingEm": {"tolerance": 0.002},
  "exempt": ["[data-programme]", "[data-display]", "input[type=hidden]", "svg text"]
}
```

**Checks per element:**

- the font size is in the tier's set;
- the line height is one listed for that size;
- the weight is in the set;
- `letter-spacing ÷ font-size` matches the style's `--ls-*` within the tolerance (0 under SF);
- every element with role button, switch, checkbox, link-in-row or menuitem has a box of at least `hitMin` once its `::before` is included;
- the height of each `.group\/button`, field and segment is in `controlHeights`;
- every `[data-slot="switch"]` measures exactly the tier's switch;
- every `svg` inside a control has a size in `iconSizes`;
- every list row is at least `rowMin`.

---

## 15. Violations from the round-6 metrics, ordered by visibility

Counts are elements across the 26 pages × 3 devices. Each line gives the rule it breaks (section) and the fix, as a token or a theme rule. **Legitimate variety, not violations:**

- guide programme cells (content buttons sized by time);
- Cancel at weight 400 (Apple's convention);
- segment counts at 22 tall (text, not capsules);
- the 10px tab bar label;
- mono paths at 13;
- hidden 1×1 inputs.

1. **Switches on touch are 32×20 in rows (3,009, in Collections, Hubs and Channels) and 51×31 in forms (32); the pointer tier has a third size, 40×24 (16).** Breaks §5.4. **Fix:** one switch per tier, touch 63×28 with a 37×24 knob and pointer 45×20 with 26×16, through `--switch-*`/`--knob-*`; delete the `[data-size="sm"]` rules; add the §5.10 hit extension.
2. **Letter-spacing leaks as px from `html`:** every 12 and 13px text on touch carries −0.208px, on pointer −0.144px, and some carry `normal`. Breaks §2.3. **Fix:** the `--tracking` carrier; `html { letter-spacing: normal }`.
3. **Hero and title type set by utilities in 9 templates** (`text-3xl leading-tight font-bold tracking-tight @2xl/hero:text-4xl @5xl/hero:text-5xl`): display titles compute line-heights of 42.5, 50 and 65 (×1.25) with −0.025em tracking. Breaks §2.2 and V2/V3. **Fix:** remove the utilities; the theme sets `[data-hero] h1` to Title 1 and `h1[data-display]` to Display (700, ×1.1). Also `downloads.templ`, `activity.templ` and the collections editor `h1` (`text-2xl font-semibold tracking-tight`) become the page-header partial's Large Title.
4. **Touch targets under 44:**
   - download Pause and More are 30×30, and "More" has **no radius** (a square), on Downloads;
   - the season's Monitor and Search circles are 36;
   - the Channels row "…" is 36 (1,498);
   - the settings-sheet disclosure headers are 24 tall;
   - "Show 16 editions" is 30;
   - the activity row trigger on pointer is 24.

   Breaks §5.2 and §5.10. **Fix:** small family (36 / 28) with the hit extension; disclosure headers become full-width 44 / 32 rows; set the "More" button's `border-radius` through the family rule (it lost `.group\/button`; give it the button component).
5. **Button labels within one family:** touch regular capsules have 17 (hero primary) and 15 ("Edit", "Add", "Cancel") labels at the same 44 height; "Add as channel" and "Show 16 editions" have **12px** labels. Breaks §5.2. **Fix:** the label size comes from `--ctl-fs*` by height class; small is 15 / 13.
6. **Prose leading:** overviews compute 17/27.6 (touch) and 15/24.4 (pointer) from `leading-relaxed` (×14). Breaks §2.2. **Fix:** `[data-overview], [data-*-overview] { line-height: var(--lh-body-loose) }`; remove `leading-relaxed`.
7. **Two platter radii:** grouped lists are 14 (57) and cards 20 (67). Breaks §8 and §7.1. **Fix:** `[data-grouped] { border-radius: var(--r-panel) }`; in a sheet, 16.
8. **Three sizes of row secondary text:** touch 15/22.5, 13/18 and 12/16; pointer 14/21, 13/18 and 12/16. `item-description` computes 22.5/21 leading (`leading-normal`). Breaks §2.5. **Fix:** secondary is Subheadline (15/20, 13/18) and tertiary is Footnote. `[data-slot="item-description"] { font-size: var(--fs-subheadline); line-height: var(--lh-subheadline); --tracking: var(--ls-subheadline) }`; activity `[data-row-sub]` becomes Subheadline; Channels' original-name line becomes `[data-row-meta]` (Footnote).
9. **Field heights on pointer:** 34 (Channels pop-ups and search), 36 (Settings fields and pop-ups, the sidebar search) and 30 (read-only fields). Touch value line-height is 20 for a 17px value. Breaks §5.3. **Fix:** `--field-h` (44 / 34), `--ctl-h-sm` for the sidebar search (28 on pointer), line-height `--lh-control`; read-only values become text.
10. **Section-header roles:**
    - Hubs' library header ("Anime") is 20/600 touch and 17/600 pointer;
    - "Clients" is 20/600 touch and 17/600 pointer;
    - page sections are 22/700 and 20/700.

    Breaks §2.5. **Fix:** every page section header is Title 2 700 via `[data-section-header]`; give the Hubs and Downloads headers that hook.
11. **Row title weight and size:**
    - activity row titles are 17/**500** and 15/500 while every other list is 400;
    - Channels row titles are 15 / 14 (Subheadline/Control) instead of Body;
    - Add result titles are 15/500 (touch) and 13/500 (pointer), while artist and author grid captions are `text-[13px]` on both tiers.

    Breaks §2.5 and V1. **Fix:** row titles are Body 400; poster captions are Footnote 500 / Footnote 400 on both, via `[data-card-title]` and `[data-card-meta]`.
12. **Row insets are asymmetric:** padding is 6 14 6 16 on every item row (162 / 81). Breaks §7.1. **Fix:** `padding: var(--row-py) var(--row-px)`.
13. **Row and head heights:**
    - album track rows are 38 on touch;
    - table head rows are 44 (season, touch) against 32 (Hubs);
    - phone Channels rows are 84 (three lines of a table on a phone).

    Breaks §7.2. **Fix:** `--td-min`, `--th-h`; the phone Channels view as a list (§7.2).
14. **Glyph sizes don't follow the control:**
    - hero circles draw 20px glyphs on the pointer tier (75 elements across album, artist, author, book and episode), where 34 circles want 16;
    - `size-[18px]` ×4 (chevrons, the collections warning);
    - mixed 12/14/16 inside small buttons.

    Breaks §6.2, V14 and V15. **Fix:** glyphs take `--ctl-icon*` from the family; `size-[18px]` becomes `size-4.5`.
15. **Icon tiles:** the dashboard is 24 at radius 10 (12); lists are 28 at radius 7. Breaks §6.3. **Fix:** dashboard and card headers use the 20 / 5 tile.
16. **Sidebar rows on pointer are 30.** Breaks §4.3. **Fix:** `--nav-row-h` 32.
17. **Segment line-heights:** section-strip links are 22.5, tab triggers 20. Breaks §5.6. **Fix:** `line-height: var(--lh-control-sm)` on both.
18. **Column heads over phone lists:** Collections shows "Library · Home · Friends" over rows that have no switches on phone; Channels shows "Active | Name". Breaks §7.2. **Fix:** hide the head row on compact width.
19. **Display weight token is 800** while the render is 700. Breaks §2.1. **Fix:** set `--text-display--font-weight: 700`.
20. **Raw palette and white or black alphas in views** (98 and 39). Breaks §10 and V6/V7. **Fix:** add `--color-status-*` and `--color-fill-1/2` to `@theme`; migrate `stageBadgeClass` and its kin in `helpers.go` and `series_rows.go`; ratchet.
21. **Ad-hoc shadows and blur in views:** `shadow-2xl` ×12, `shadow-black` ×13, `backdrop-blur-xl` ×1. Breaks §11 and V16. **Fix:** `shadow-elev-*`; glass via `[data-glass]`.
22. **Textarea minimum height is 64.** Breaks §5.3. **Fix:** 88.
23. **Measures written as `max-w-[68ch]` ×9 and `max-h-[90vh]` ×9.** Breaks V8. **Fix:** `--measure-prose`; the dialog guard already bounds sheet height, so remove the per-view `max-h`.
24. **`(pointer: coarse)` sizing blocks** (input.css around lines 2009 and 3069). Breaks §1 and C9. **Fix:** fold them into touch defaults with pointer-tier overrides.
25. **The system colours are iOS 18 values** (`--red #ff453a`, `--blue #0a84ff`, `--indigo #5e5ce6`, `--purple #bf5af2`, `--mint #63e6e2`, …). Breaks §10.3. **Fix:** the iOS 26 default-dark and accessible-dark table; `--<hue>-text` takes the accessible value.
26. **Glass is not size-adaptive:** the sidebar, a 34px toolbar circle and the tab bar share one tint (0.52) and one blur (18px); menus, sheets and clear glass each have their own ad-hoc recipe. Breaks §9.1 and §9.3. **Fix:** the `--lg-*` scale, with control, bar, panel and sheet steps; the old tokens map as in item 27.
27. **Old-to-new token mapping:**
    - `--glass-bg` and `--glass-filter` become `--lg-sheen`, `--lg-tint-{control,bar}` and `--lg-filter-{control,bar}`, by surface;
    - `--glass-edge` becomes `--lg-edge`, with `--lg-rim` on `::after`;
    - `--glass-menu-bg` and `--glass-menu-filter` become `--lg-tint-panel` and `--lg-filter-panel`;
    - `--glass-thick-bg`, `--glass-thick-filter` and `--glass-edge-thick` become `--lg-tint-sheet`, `--lg-filter-panel` and `--lg-edge`;
    - `--glass-clear-*` and `--glass-edge-clear` become `--lg-clear-*`;
    - `--lens-bg` and `--lens-edge` become `--lg-lens-bg` and `--lg-lens-edge`;
    - `--glass-highlight` is retired;
    - `.glass`, `.glass-bar` and `.glass-pill` become `[data-glass="control"]`, `[data-glass="bar"]` and `[data-glass="control"]` respectively, with capsule radius from §8.

    Keep the old names as aliases for one round, then V21 and C12 retire them.
28. **Content-layer surfaces that content scrolls under** use the platter or a solid: the guide's time header and channel column (`--platter-solid` at 0.9). Breaks §9.2. **Fix:** the hours strip (`[data-guide-hours-bar]`, with its corner `[data-guide-corner]` and `[data-guide-hours]` inside it) and the channel column (`[data-guide-channels]`) take the standard thick material, both with its filter (§9.3; 2026-12-08).
29. **Poster hover is a Tailwind lift:** `translate: 0 -2px; scale: 1.04` on `[data-library-grid] [data-slot="item"]:hover`; `group-hover/tile:scale-[1.03]` on artist and author tiles; `shadow-lg shadow-black/40 ring-1 ring-white/10` on `library.templ`'s `[data-card-art]`. Breaks §9a. **Fix:** the parallax rule set and `parallax.js`.
30. **The switch knob does not take glass while pressed.** Breaks §9.3 *(HIG Materials: toggles take Liquid Glass when activated)*. **Fix:** `[data-slot="switch"]:active [data-slot="switch-thumb"]` uses the clear glass recipe and widens to 52×36 on touch and 37×26 on pointer, with `--ease-spring`.
31. **Search lives in the sidebar on the wide shell.** Breaks §4.4. **Fix:** the top row's capsule and the `Library | Add New` scope; the sidebar keeps a Search row.
