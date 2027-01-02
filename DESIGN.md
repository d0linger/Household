---
name: Household — Warm Midnight
description: Warm household records, plum/copper navigation and navy/mint administration.
colors:
  warm-light-ground: "#faf5ee"
  warm-light-surface: "#fff9f3"
  warm-light-ink: "#271922"
  warm-light-muted: "#725a61"
  warm-light-accent: "#913f29"
  warm-light-on-accent: "#ffffff"
  warm-light-soft: "#f3dfd2"
  warm-light-line: "#ddc6b9"
  warm-light-control-border: "#967365"
  warm-light-danger: "#a42337"
  warm-light-warning: "#85500c"
  warm-light-backdrop: "#07132280"
  warm-dark-ground: "#19151d"
  warm-dark-surface: "#29212c"
  warm-dark-ink: "#fff2eb"
  warm-dark-muted: "#d8c3cf"
  warm-dark-accent: "#efb194"
  warm-dark-on-accent: "#2b1420"
  warm-dark-soft: "#46303c"
  warm-dark-line: "#705663"
  warm-dark-control-border: "#b99ba7"
  warm-dark-danger: "#ffacb8"
  warm-dark-warning: "#f5c17a"
  warm-dark-backdrop: "#03080dc2"
  pink-light-ground: "#fff6fb"
  pink-light-surface: "#f8e7f1"
  pink-light-ink: "#391a30"
  pink-light-muted: "#705069"
  pink-light-accent: "#a01967"
  pink-light-on-accent: "#ffffff"
  pink-light-soft: "#f5cee5"
  pink-light-line: "#d8b9cc"
  pink-light-control-border: "#98738b"
  pink-light-danger: "#aa2038"
  pink-light-warning: "#80500e"
  pink-light-backdrop: "#27102280"
  pink-dark-ground: "#190f1b"
  pink-dark-surface: "#2b192d"
  pink-dark-ink: "#fff0fa"
  pink-dark-muted: "#d5b5cf"
  pink-dark-accent: "#ffa1d5"
  pink-dark-on-accent: "#3a102b"
  pink-dark-soft: "#4a2542"
  pink-dark-line: "#684960"
  pink-dark-control-border: "#b58aa9"
  pink-dark-danger: "#ffafba"
  pink-dark-warning: "#f4c180"
  pink-dark-backdrop: "#100713c2"
  nav-ground: "#241322"
  nav-ink: "#fff2eb"
  nav-selected: "#c77358"
  nav-selected-ink: "#271922"
  admin-ground: "#07131f"
  admin-surface: "#0d2233"
  admin-ink: "#f1f6fc"
  admin-accent: "#67e8c7"
typography:
  headline:
    fontFamily: Georgia,ui-serif,serif
    fontSize: 40px
    fontWeight: 600
    lineHeight: 1.1
    letterSpacing: -.03em
  title:
    fontSize: 21px
    lineHeight: 1.3
    letterSpacing: -.45px
  dialog-title:
    fontSize: 22px
  body:
    fontFamily: ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif
    fontSize: 16px
    lineHeight: 1.5
  label:
    fontSize: 14px
    fontWeight: 600
  record-title:
    fontSize: 15px
    fontWeight: 600
  fine:
    fontSize: 14px
    lineHeight: 1.5
  mobile-nav-label:
    fontSize: 12px
    fontWeight: 500
    lineHeight: 1.2
  admin-headline:
    fontFamily: ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif
    fontSize: clamp(30px,3vw,40px)
    lineHeight: 1.2
    letterSpacing: -.02em
rounded:
  tab: 8px
  control: 10px
  notice: 12px
  panel: 14px
  auth: 16px
spacing:
  compact: 8px
  control-gap: 12px
  inset: 16px
  focus-clearance: 1rem
  mobile-panel: 20px
  panel: 24px
  column-gap: 28px
components:
  button-primary:
    backgroundColor: "{colors.warm-light-accent}"
    textColor: "{colors.warm-light-on-accent}"
    rounded: "{rounded.control}"
    padding: 10px 16px
  button-secondary:
    backgroundColor: "{colors.warm-light-surface}"
    textColor: "{colors.warm-light-ink}"
    rounded: "{rounded.control}"
    padding: 10px 16px
  button-secondary-hover:
    backgroundColor: "{colors.warm-light-soft}"
    textColor: "{colors.warm-light-ink}"
  input:
    backgroundColor: "{colors.warm-light-ground}"
    textColor: "{colors.warm-light-ink}"
    rounded: "{rounded.control}"
    padding: 11px 12px
  nav-current:
    backgroundColor: "{colors.nav-selected}"
    textColor: "{colors.nav-selected-ink}"
    rounded: "{rounded.control}"
    padding: 12px 14px
  badge-active:
    backgroundColor: "{colors.warm-light-soft}"
    textColor: "{colors.warm-light-accent}"
    rounded: 30px
    padding: 4px 9px
  panel:
    backgroundColor: "{colors.warm-light-surface}"
    textColor: "{colors.warm-light-ink}"
    rounded: "{rounded.panel}"
    padding: 24px
  record-row:
    textColor: "{colors.warm-light-ink}"
    padding: 18px 24px
  section-nav:
    textColor: "{colors.warm-light-accent}"
  disclosure:
    textColor: "{colors.warm-light-ink}"
---
# Design System: Household — Warm Midnight

## Approved replacement, 20 November 2026

The approved Warm Midnight package (17 references, 19 November) replaces Ocean. The rollout and test evidence are tracked in `docs/warm-midnight-rollout.md`. The tokens above describe the current implementation; runtime CSS remains authoritative.

Consumer surfaces use warm ivory in standard light and warm charcoal/plum in standard dark, with burgundy or light editorial serif page titles. Interface text remains system sans. Pink retains its light/dark palettes. Navigation uses independent plum/copper tokens, with dark plum text on the copper selection in Warm Midnight and on the rose selection in Pink. The persisted theme values remain `system`, `light`, `dark`, `pink-system`, `pink-light`, `pink-dark`; the visible standard family is Warm Midnight. System mode continues to follow the OS.

Administrative content deliberately uses dark Midnight Atlas, independent of consumer brightness. Its dialogs inherit that scoped palette; the right account drawer uses plum/copper. No reference dataset, photo or chart is production content. Existing navigation, review, permissions, accessibility, localization and privacy contracts remain binding.

## Overview

**Creative North Star: "Warm Midnight"**

Warm Midnight pairs warm ivory or charcoal household workspaces with editorial serif page titles and plum/copper navigation. Pink carries the same hierarchy into rose and deep plum. Navy/mint panels distinguish real technical data and administrative controls. Records, labels and exact quantities remain the focus.

This system records the replacement approved on 20 November 2026. The implementation authority is the shared CSS, templates and appearance controller. Earlier Ocean documents remain historical; their functional navigation, review and privacy contracts remain applicable. Product capabilities remain defined by `PRODUCT.md`.

**Key Characteristics:**

- Separated records with thin dividers and restrained corners.
- Softly tinted editing surfaces and visible form labels.
- Local serif page titles and editorial card headings, system sans interface text, outline icons and tabular quantities.
- Four explicit palettes plus automatic system following for either family.

## Colors

Warm Midnight uses ivory/plum neutrals and copper actions; Pink uses rose neutrals and magenta accents. The frontmatter holds the implemented palette values. Consumer component references show Warm Light. Navigation uses its own paired plum/copper roles (Pink selection in Pink modes), while data panels and administration use navy/mint roles. Sidecar previews use these same semantic properties; historical warm-family tonal ramps were removed rather than retained with an incorrect hue.

### Primary

`accent` identifies primary actions, links, current navigation, focus, checked controls, and progress. `on-accent` supplies the paired foreground; it is intentionally dark in dark themes. `soft` supports selection, hovered records, active navigation, and informational notices.

### Neutral

`ground` is the main canvas and input background. `surface` contains editing, authentication, and settings controls. `ink` serves headings and primary content; `muted` serves secondary content and placeholders. `line` separates records; `control-border` provides the stronger boundary for interactive controls. `backdrop` belongs only to modal overlays.

### State

`danger` marks destructive controls and errors; `warning` marks connection and warning states. These are semantic states, not additional brand accents. `--border` aliases `--line`; `--theme-color` aliases `--ground`.

**The Shared Palette Rule.** Household modules and public screens inherit the selected palette. Navigation, technical data panels and Admin C are explicit scoped exceptions with paired foreground/background tokens, including readable warning and error states. Administration uses native dark controls even when the household theme is light. The right tray remains plum/copper.

The six appearance choices are `system`, `light`, `dark`, `pink-system`, `pink-light`, and `pink-dark`. System follows the operating system within the selected Warm Midnight or Pink family, including live OS changes. Explicit light choices stay light even on a dark operating system. `theme.js` runs synchronously before the shared stylesheet, restores the device preference, and synchronizes browser theme metadata. CSS owns native `color-scheme`. The one appearance form (Design and Helligkeit) applies and stores the choice only after the preferences API succeeds when signed in; on public pages it applies on the device without a server call. Failed device storage is reported. Storage events synchronize other tabs. Appearance remains a device selection with a saved account preference, and the form says that it applies to this device; the selected System mode is never replaced by its currently effective palette. The form re-reads the current choice whenever the account tray or the public dialog opens. During a save, the form announces its pending state, marks itself busy, locks its fields and blocks duplicate submission. Persistent inline success or error feedback supplies the save result without a duplicate toast announcement. Failed saves leave the entered choice available to retry. The settings device form keeps only offline consent.

## Typography

Use the local serif stack for consumer page titles and selected editorial card headings. Use the system sans stack for controls, records and administrative titles. No font download is required. Consumer page titles are a fixed 40px (`--text-page`) on desktop and tablet and 32px (`--text-page-phone`) at 760px and below, with a 1.1 line height; the Today greeting and recipe titles use the same sizes, so a signed-in page title never grows with the window. Public pages (the offline page and shells, a required password change, and the not-found page without a session) keep the base title, which grows from 28px to 34px with the window width. Two exceptions: at 760px and below, the offline recipes shell's title sits in a page heading at 30px, and the login heading under the logo grows from 22px to 26px. Administrative headings range from 30px to 40px. Tables, definition lists and record rows use tabular numbers for quantities and amounts.

The headline role serves page titles; section titles use the title role and dialogs use the dialog-title role. Records use a compact semibold title with secondary metadata. Labels remain visible above fields. Inputs retain body size for readable mobile entry; fine text is for supporting detail, never the sole instruction for an important action. Shared labels and supporting text use 14px, including mobile record metadata. Consumer page headings start at 32px; administrative titles start at 30px. Shared mobile record titles retain their compact sizing. These are existing responsive adjustments, not a separate type system. Component-specific compact captions may retain their own sizes; the shared secondary-text role is also exposed as `--text-secondary: .875rem`.

**The Visible Label Rule.** Placeholder text supplements a field label; it never replaces that label or the field's validation message.

## Layout

Desktop uses a fixed module sidebar (234px), a top tool bar (72px), and bounded main content (1460px maximum width) with 40px horizontal padding. At widths up to 1150px the sidebar becomes 210px and main padding becomes 28px. At widths up to 760px a single-row header groups the brand, search, notifications, appearance, language and the rightmost account button. The bottom module rail respects the device safe area. Content and toasts clear the rail, and the header leaves 80px of scroll clearance for keyboard and anchor navigation. Long text wraps in headings, notices and controls, and direct panel and dialog paragraphs have a 75ch maximum measure.

Keep every enabled module in the user's saved order in both the desktop sidebar and mobile rail. The mobile rail scrolls horizontally rather than hiding destinations behind More; when there are more than five destinations, a partial next tile signals that the rail scrolls. A focused destination stays fully in view when the viewport changes, for example on rotation. All destinations remain reachable by touch, pointer and keyboard. Reveal the current destination by scrolling only its rail, and keep its current-state tint and `aria-current="page"`. Settings remain separate behind the upper-right menu button. Long headings and primary actions wrap instead of colliding. Wide tables scroll within their container. Paired form fields and two-column content collapse to one column on narrow screens. Put the workspace title before its navigation. On screens up to 600px, three or more secondary destinations share a native disclosure with the current destination in its summary. Primary destinations, actions and the management entry stay directly reachable.

Record collections remain rows on the main canvas. Standard rows have a minimum height of 72px, metadata below their title, and a thin separator. Editing and grouped controls may use tinted panels; nested panels become transparent sections with a top divider. Module settings use rows with title, description, status, and action, including on mobile.

User administration shows the member list, with **Neuer Benutzer / New user** as its explicit creation action. Creation uses a labelled native modal, initially closed, with a focused username field, visible Cancel/close controls and Escape dismissal; because it holds credentials, a backdrop press does not close it. The dialog scrolls within narrow viewports, returns focus to its opener and clears unsaved credentials on dismissal. Recent-authentication confirmation opens above it while preserving the draft; cancelling that confirmation returns to the creation dialog. Pending submission prevents accidental dismissal. After the list reloads, a focused status notice confirms the new account by name ("Benutzer „anna“ wurde angelegt."), once. No role or authorization decision belongs in the presentation layer.

Shopping is a deliberate module-specific composition: at widths of at least 1050px, a sticky 280–320px entry panel sits beside the record list with a 24px gap; up to 760px the entry is a dock directly above the module rail; between them the natural stacked flow remains. Do not generalize that exact composition to every module. Fuel quick capture keeps its vehicle selector and apply action visible while placing secondary search, date, quantity, reload, and export controls inside the native “Zeitraum und Export” disclosure. This hierarchy applies to capture; other Fuel panes retain their working filter layout.

The spacing tokens describe reused values, not a mandatory arithmetic scale. Action groups wrap with a 12px gap. Preference buttons have explicit surrounding separation, and successive domain action forms have vertical separation. Keep these independent controls visually distinct. Settings has shared route navigation plus in-page links to device preferences and shopping notifications; its links have 44px minimum targets and stable focusable destinations. At widths up to 360px, panel padding reduces to 16px and module-setting action forms move onto a separate row.

At widths up to 760px, shared action controls wrap from a 12rem flex basis and stay within their container; a narrow column can place each action on its own row. Shared search inputs may shrink while their search button keeps its natural width and unbroken label. Module-specific control layouts retain their own scoped rules. The Documents review workspace switches its preview and editor to one column at 1100px; its metadata fields remain paired until the narrow-screen rules collapse them.

## Elevation & Depth

Use subtle paper gradients and restrained shadows on household feature cards. Ordinary list rows use fine dividers. Native dialogs use the stronger overlay shadow and a dimmed backdrop.

Use tinted surfaces for editing, thin dividers for records and the copper-to-plum navigation material in the shared shell.

Motion is conditional on `prefers-reduced-motion: no-preference`: shared button/link/input color transitions take 150ms; the final dialog entrance takes 160ms with `cubic-bezier(.16,1,.3,1)`, translating upward from 8px while restoring its shadow. Reduced-motion users receive neither effect. The earlier `appear` keyframe in the stylesheet is superseded by the final shared dialog animation.

## Shapes

Controls have gently rounded corners; notices, editing panels, and authentication surfaces use the progressively larger radii in the frontmatter. Mobile panels use 13px corners. Rows and module settings remain square and separated by a one-pixel line. Current tabs retain a two-pixel accent underline with rounded top corners. Status badges are compact pills; circular completion controls retain their existing functional silhouette.

Navigation icons come from the bundled outline SVG system, typically 22px with a 1.8px stroke. Do not introduce remote icon fonts or a new illustration system. Household has four marks: Nested (a house inside a house), Cat at home (a cat in the doorway), Leaf roof (two leaves as the roof) and Big and small (a small house in front of a large one). `brand-mark.js` picks one at random per browser, and the tab icon follows. Reloads and navigation keep the mark. A hard reload picks a different one, and other open tabs follow. It only counts if a page has noted a ready service worker since the last page load that bypassed or lacked one; otherwise the mark stays. Leaf roof is the default without scripts and the only mark in installed icons, push notifications and the README banners. Show the mark alone on sign-in and in desktop and mobile navigation. Each brand link has the accessible name Household. Each mark has one shape in the link color and one in the theme accent. The standalone icons use the Pink Dark palette; the PNG icons keep the mark inside the maskable safe zone. Never build a mark or abbreviation from a double H: that pair is a known far-right code.

## Components

### Buttons

Primary buttons use `accent` with `on-accent`; secondary buttons use `surface`, `ink`, and the stronger control border. Secondary hover uses `soft` and an accent border. Primary hover keeps its palette and underlines the label. Destructive controls use `danger`; subtle controls may have a transparent background. Shared buttons have a 44px minimum height, semibold labels, and a 1.35 line height. Standalone text links outside running copy (back links, "Nachkauf prüfen", "Reihenfolge anpassen", "Öffnen", links in an action row and links that open a management page in a new tab) use `.text-action` or `.back-link` for a 44px target. Row links, disclosure summaries and phone list-toolbar buttons keep the same 44px minimum. Workspace actions are bordered secondary buttons; the capture task of Fuel ("Tankung erfassen") and Meters ("Ablesen") is the module's primary button. Mobile module-setting and list-toolbar action labels use 14px. Disabled buttons use half opacity and a default cursor. Keyboard-focusable controls use the shared three-pixel accent outline with a three-pixel offset; tab strips and mobile navigation draw it inward to prevent clipping. Pressed enabled buttons use a subtle brightness change; disabled hover does not imitate an enabled action. Busy buttons use a progress cursor. In Windows forced-colors mode, control borders use `ButtonText`, current navigation and focus use `Highlight`, and panel boundaries use `CanvasText`; preserve browser color adaptation.

### Inputs / Fields

Native input, select, and textarea controls use `ground`, `ink`, and a one-pixel `control-border`, with a 46px minimum height. Focus changes the border to the accent; the global visible-focus outline remains. Placeholders use `muted`, and text carets use the accent. Checkbox and progress accents follow the palette. Field errors appear in danger-colored text; failed requests and conflict states retain readable explanations and recovery actions.

Finance reference selectors keep one visible label for the selected value. Their search field, search/paging buttons and result notice sit outside that label within the same control group, so searching does not enlarge the selector's accessible name. Documents keeps full-text search and the deadline visible, with type, review state, issuer and category under “Weitere Filter”; the summary counts active secondary filters. Collapsing the disclosure preserves their submitted values. Saved-view controls have their own disclosure, and batch actions appear only when documents are selected.

Chores hides entire recurrence and fixed-person groups when they do not apply, including their labels and search controls. Hidden draft choices remain available when the mode is restored; submitted commands still normalize inactive choices. A daily completion anchor remains a draft choice while weekly rules use a calendar anchor. Actual unsaved series edits, including added or removed rows, trigger the browser's leave-page confirmation. Loading, reference search, reverting to the loaded values and preview rendering do not create false unsaved changes. Edits invalidate the checked preview, including edits made while a preview is loading; a confirmed save bypasses the leave-page prompt only when the current draft still matches the submitted one.

### Navigation

Desktop module links are compact icon-and-label rows with a 48px minimum height. Hover and current state use paired navigation-selection colors. Entity tabs and the mobile module rail scroll horizontally when necessary. The active destination is revealed inside its strip after initialization, current-state updates, and resizing; only the strip moves, preserving the page position. Mobile bottom destinations stack their icon above their 12px label with a 52px minimum height; selection uses copper or Pink with its paired dark foreground. All enabled module links remain in the rail. The separate settings tray uses native dialog focus handling and a single column of individual settings links at every width.

The Recipe editor uses wrapping native section links to Grunddaten, Zutaten, Zubereitung, Tags and, for writers, Speichern. Each link has a 44px minimum target and points to a stable focusable heading. These links move within the existing form without creating a separate editing mode.

### Records and module settings

Rows use a strong title, secondary metadata, tabular values, and trailing contextual actions. Global search rows name their module and, where the module declares the collection, the collection as that metadata ("Einkauf · Artikel", "Einkauf · Listen"), so similar titles from a list, an item or a product stay distinguishable; a record whose collection the module does not declare names only the module; the trailing chevron is the only icon. Hover and focus within a record add `soft`; completed records use muted, struck-through titles. Module settings use the same row language, with compact active/paused badges and an explicit activate/pause button. Status is communicated in text as well as color.

Recipe tag names remain fully visible, including unbroken names up to the accepted 80-character limit. Tag rows wrap when necessary; the remove button retains its natural width and one-line label instead of squeezing between letters. Removing a tag by keyboard returns focus to the tag selector. These scoped rules retain the shared four-palette controls and touch targets.

Finance entry totals use a native “Gesamte berechtigte Auswahl auswerten” disclosure; warnings remain visible outside it. Compact Finance rows label each fact and separate their values from the action group. Shared report tables remain keyboard-focusable horizontal regions. Their scrolling hint appears only when measured content overflows and updates on resize. Loading and failure states remain visible; failed or timed-out reports provide “Erneut laden” without replacing exact values with invented totals.

### Panels, notices, and dialogs

Panels contain forms or coherent control groups; they do not wrap each record in a separate card. Informational notices use a soft fill and accent border. Error notices use surface fill and danger text/border. Native dialogs have a bounded width (up to 700px with 16px viewport gutters), constrained height, a visible close control, and clearly grouped actions. They preserve the application's established focus and dismissal behavior. Only dialogs marked `data-light-dismiss` close when a press starts and ends on the backdrop: the navigation tray and the appearance picker. Their one input is the appearance choice, so the backdrop leaves them open while that choice is unsaved (`data-unsaved` on its form) or being saved (`aria-busy`); Escape and the close control still close them, and the form reads the applied theme again when they open. Every other dialog closes through its own controls or Escape, so a stray tap never discards input or makes a decision.

Generic create dialogs name the action ("Neuer Eintrag: Listen") rather than the plural entity alone.

A binding or destructive decision that asks for confirmation does so in a dialog or a review panel, never with native `confirm()`. The shared confirmation dialog (`HouseholdConfirm`, the page's `#confirm-dialog`) is the default, and new confirmations use it. Fuel save, finishing a purchase and booking consumption confirm in their inline review panel (see Review slip); only direct consumption in the pantry's "Zuerst verbrauchen" list books and undoes without asking (see Direct consumption). These pages keep their own confirmation dialog: cooking (`#cooking-confirm`, for finishing, discarding a session and removing or restarting a timer), planning (`#planning-confirm`), the undo of a consumption on its own page and of a loss (`#consume-undo-dialog`, `#waste-undo`), recipe import (`#ri-confirm`), removing a recipe substitution rule (`#rx-remove-dialog`), deleting offline recipe copies (`#ro-delete-dialog`, `#ro-delete-one-dialog`), replacing an unsaved recipe draft (`#recipe-switch-dialog`) and backup restore, which asks for a typed phrase (`#backup-restore`). The shared dialog's title names the decision ("„Wocheneinkauf“ löschen?", "Ungespeicherte Eingaben verwerfen?"), the optional body states the consequence, and the confirming button carries the verb ("Löschen", "Verwerfen und wechseln", "Dauerhaft sperren"). Destructive verbs use `danger`; reversible ones ("Archivieren", "Neu verbinden") use `primary`. The cancel button has the initial focus, Escape answers no, a backdrop press answers nothing, focus returns to the opener (once a guard has re-enabled it), and state that may have changed while the dialog was open is checked again before acting. Record names in titles read as the list shows them; dates are formatted and long texts shortened. Navigation guards stop the link first and navigate only after a yes. Dialog scrolling is contained with interior scroll padding, and the close control cannot shrink. Native disclosure summaries share a 44px minimum target and retain their native open/closed affordance; keyboard focus adds gently rounded corners. Toasts announce results through a polite live region; errors must remain actionable outside transient feedback when the workflow requires it.

### Empty and first-run states

Empty states take the surface they sit on: on navy data surfaces (finance summary and chart, fuel summary) their fill is the data ground, so the message keeps data-ink contrast in light themes. Decorative art never carries text or links: the Today shopping card reserves the bottom-anchored market bag's height, so the list link keeps its own row before the first list exists. Hidden or not-yet-applicable links render no `href` until their target exists (cooking history actions only on a history record, the expense entry link only for a saved entry). Today names the household time zone only when it differs from the device zone.

### Pending writes

Writes on shopping rows, ticks on the page that finishes a purchase, writes on the rows of the pantry's "Zuerst verbrauchen" list, in the chores and expense workspaces and the reviewed fuel and finance saves show their state where they started, through the one shared helper `HouseholdPending` (app.js). It says "Wird gespeichert …" at once and marks the starting control `aria-busy` (dashed border, progress cursor); on a shopping row that is always the item's check button. Shopping rows keep that control enabled and focused (`aria-disabled`; repeated presses send nothing new); workspaces that lock their fields during a write keep doing so. On a shopping row, a write without an answer (network loss, 20-second timeout, gateway error 502/504) reads "Nicht bestätigt. Vielleicht schon gespeichert." with "Erneut senden"; another server error reads "Nicht gespeichert." with "Erneut versuchen". Both resend the identical body with the same idempotency key, so the server replays a write it already committed and saves an uncommitted one once; a refusal (400, 403, 409, 422) keeps its own conflict or field handling and is not offered as a resend. On shopping lists each item saves on its own: the row shows a small `row-status` line (accent while saving, danger after a failure) and, once the outcome is unclear or failed, a 44px retry button named with the item; other items stay usable, and a list reload that shows the intended state at a newer version settles an unresolved row and repaints it at once, even when nothing else on the list changed. Offline, checking off is refused before anything is sent. The workspaces keep their own unresolved-operation handling. Chores (20-second timeout) shows the same outcome labels on its status line and retry button, "Nicht gespeichert." after a refusal included. The expense editor shows them on its status line, treats every server error as possibly saved and sets no timeout of its own. Fuel (30 seconds for the save) and finance (20 seconds) only show the waiting state through the helper. Chores also offers to resend a write the server rolled back with the same key; a new submit replaces it, while an unclear write still blocks new ones until it is checked. When the expense editor's write is confirmed but the reload fails, its status says the save is confirmed.

### Direct consumption

On "Zuerst verbrauchen" a member who can write books consumption in the row, without a review slip: the exact amount is on the button, the booking can be taken back in the same row, and the consumption page with its slip stays one link away. "Verbrauchen" keeps its place at the end of the row and opens the choices below the facts: "Alles, 500 g", "Hälfte, 250 g" and an own amount. One press books at once, so half a pack takes two touches; a line in the open row says so before the first press. "Hälfte" is left out where half the stock is no exact amount or no whole piece, and a lot that counts only whole pieces but holds less than one offers no direct consumption. An own amount that may hold a thousands separator ("1.500" in German, "1,500" in English) is not booked but asked about in its field, because no slip shows how it was read. The button for the own amount names it as soon as the field holds one that can be booked ("125,5 g verbrauchen"), and says "Menge verbrauchen" until then. On phones the field and that button each take a line, so a longer name moves nothing while a person types.

A lot past any of its dates (use-by, after opening, best before) offers no direct consumption. Its row links to the consumption page with the review slip, to recording a loss and to the lot. The server decides about that when it books: it refuses a direct consumption of a lot that is past a date by the household's day, whatever clock the device shows and however long the list was open. No clock of the device proves the latter: it may be wrong, stand still while the device sleeps, or be set meanwhile. The row checks the dates as well, when it opens and whenever it takes over new facts, by the server's time in the last answer and what has passed since. That decides only what it shows: a list left open overnight normally leads a lot past its date to the review without a booking being tried, and where the device misjudges the time, the server refuses the booking. A booking whose outcome is still open is settled first, whatever the date, and the last booking can still be taken back.

After a booking the row stays in its place until the list is loaded again, also at zero stock. It names the booked amount and the stock afterwards and offers a 44px "Rückgängig" beside it, without a question. It belongs to the last booking of the row: once another one is sent, the earlier booking is taken back on the consumption page, as long as it is among the lot's latest 20 operations there. A press that sends nothing, because the device is offline or the row already knows that the date has passed, leaves that booking named and its undo in place. Undo adds one compensating movement and works once per booking. For 400 ms after a row opens, closes or shows something new (the line that it is saving and the message about a refused amount included), another tap on it is ignored, as on shopping rows, and so is a booking in any other row, because the list may have moved under the finger. For the same reason no row books right after something came or went outside the rows, such as an error, a barcode result or a notice of the page frame. The second tap of a double tap therefore neither books nor undoes. Typing that takes a message away, or whose amount wraps the button, holds back the other rows only, so it does not delay the corrected amount.

The focus stays on the control that was pressed, or after Enter in the field, while the row saves and for as long as it can be used afterwards. Otherwise it moves to the control that leads on in the same row: "Rückgängig" after a booking, "Verbrauchen" after an undo, "Erneut senden" or "Aktuellen Bestand laden" while an outcome is open, and the link to the consumption page where the row offers nothing else.

The row follows the pending-write pattern above: its own `row-status` line, a 20-second timeout for each request, and a retry with the identical body and key, while other rows stay usable. Unlike a shopping row it treats every server error as possibly saved, because the server can report one for a booking it has stored, and a second booking would count again. When a repeat brings the stored booking, the row reads the lot as well, because the receipt only knows the stock right after the first send: it then says "Bestand jetzt" instead of "Bestand danach", or that the current stock could not be loaded. Where somebody else has taken the booking back meanwhile, it says that instead and offers no undo. Offline, a press is refused before anything is sent. Every outcome also goes to one polite live region, followed by the lot it belongs to, and is said again when a repeated press has the same outcome. There, and in the names of the row's booking controls after the text they show, the lot is told apart as in its row: by product, label (shortened) or the day it came in, location and the date that orders the list. The date is needed because a finished purchase labels all lots of a product alike. A refusal is treated by what it proves:

- The lot changed meanwhile (409 with the current lot): nothing was booked. That holds for a repeat too, because the server looks for the receipt of a request before it reads the lot, and it holds for good, because the lot never returns to the state the request names. The row takes over the new stock, dates and amounts, keeps a typed amount and waits for a new press. It never books the earlier choice on the new stock. After an undo the row says no more than that, because the booking may have been taken back elsewhere already; the next press answers it.
- The lot is past a date by now (409 with the current lot and the household's day): nothing was booked. The row says so, shows the lot's dates and leaves a new consumption to the consumption page. After a repeat it says that nothing was booked so far. Its late first send is refused for the same reason, unless somebody sets the household's time zone or the server's clock back before it arrives; the consumption page then shows the booking.
- Any other refusal of a repeat settles nothing about the first send, because the server may refuse a request before it looks for its receipt: after a change of the role, without a session, or while the pantry is switched off. The choices stay locked until "Aktuellen Bestand laden" brings the lot together with the receipt of that very request. With a receipt the booking is saved: the row names it and the stock of now and offers its undo, or says that it was taken back. Without one nothing is booked so far, but the first send may still be on its way. Only a lot that has changed since proves that it will not be booked later either: its versions, its number of movements and the module generation only grow, so the request never fits it again. Then the row says that nothing was booked, and the choices open again. Otherwise it says that the booking may still arrive, keeps the identical request and offers "Erneut senden". Whichever of the two arrives first is booked, and the other one only finds its receipt. On a lot that does not exist any more nothing is booked either: the row then keeps only what the lot was called, says that it is gone and offers "Erneut laden", which does the same as the list's own button. Somebody who may no longer write, or whose session has ended, cannot send it again; the row then stays open until the lot changes or the page is left, which asks first. One answer has to say all of that, and whose receipts were searched, because anything may change between two. If it cannot be read, does not say so much, as after a rollback, or was given to somebody else who is signed in by now, the warning stays.
- Another refusal says "Nicht gespeichert." with the server's reason. A conflict that names no current lot also needs "Aktuellen Bestand laden" first, which reads the lot and the module generation again and tells whether somebody else has taken the row's last booking back meanwhile; loading the list after such a conflict reads the generation as well.

Filtering, paging and "Erneut laden" would drop a row whose booking is saving, unclear or may still arrive, a refused repeat included until it is settled. They lead to that row instead, which adds "Die Liste lässt sich erst neu laden, wenn diese Buchung feststeht."; leaving the page asks first. A lot that does not exist any more settles its row as well, but the server has to say so in such an answer to the same member. A 404 is not enough, because a pantry that is switched off gives it to every lot. While the list loads, the booking controls of its rows pause; the request ends after 20 seconds, and if it fails the rows go on as before.

### Today composition

Today follows direction B in two columns from 1050px: the main column holds "In Arbeit" (one card whose cooking and shopping parts keep their own loading, error and empty states and are headed h3 under the group's h2) and then the tasks; notifications, meals and finances form the side column. Below 1050px the side column follows the main column in the same order, without reordering by CSS. Completed tasks of the day sit at the end of the task card in a closed "Heute erledigt (n)" disclosure ("6+" when the list is cut); the disclosure element stays in the page, so an opened disclosure stays open while Today reloads. An overdue task names its due date in the meta, set in the warning colour at 650 weight; the order follows the due time.

### Load confirmations

A message that only says something was loaded ("Aktueller Stand geladen.", "Seite 1 geladen.", and the expense editor's "Buchung geladen. Entwurf und Aufteilung werden gemeinsam gespeichert.") stays in the page's live region for screen readers but is visually hidden (`sr-only`); the same status writer shows the region again for every other message, so loading notes, failures, empty results, save results and hints that add information (for example "weitere Quellbewegungen über die nächste Seite laden") remain visible.

### Time zones in copy

A status line or date names a time zone only when it differs from the device's own zone (`HouseholdZone.note(zone)` / `HouseholdZone.suffix(zone, before, after)` in `app.js`); when they match, the zone is implied ("Bis zum Tagesende.", "Fällige Aufgaben"). The shopper line ("… kauft ein bis 14:30 MEZ") is the exception and always names the zone of its end time. A labelled zone field or fact (the series editor's "Zeitzone", its change preview, the backup schedule note) keeps the IANA name, because there the zone is the value. A meal-plan day leaves out a zero preparation or cooking total unless it has a cooked meal whose time is known: an empty day shows no "0 Min." line.

### Direct completion on Today

A chore with no open required steps, met prerequisites and no claim by someone else shows "Erledigt" beside its link on Today, for writers only. Pressing it strikes the row through and offers "Rückgängig" for 10 seconds; focus moves to it, and a second click of a double click does not undo. Nothing is saved during the window, so the progress does not move: the completion is sent once when the window ends, the page is hidden or left, or before a posting form such as "Abmelden" submits. The idempotency key and body are fixed at the press, so a refresh never swaps in a newer version; a conflict is refused visibly. A failed or unclear send says "Nicht gespeichert." or "Nicht bestätigt. Vielleicht schon gespeichert." in the row with "Erneut versuchen" or "Erneut senden", which repeats the same key and body. A held completion whose chore falls beyond the six rows Today shows keeps its row below them. An unsent one keeps that row also when its chore is missing from a complete list, because the chore may still be open (for example when the claim that put it on Today ran out). It leaves only when its chore is among today's completed chores or a resend settles it, and keeps its row while that resend is on its way. Other chores say "Abarbeiten" (open required steps) or "Ansehen". When a saved chore leaves the open rows, focus stays on the control or link it was on; if that was the saved row, it moves to a link in the list. Announcements that name a task leave with the sections when Today clears; visible failure notices name no task.

### Shopping list

The list header holds the progress, one primary "Ich kaufe jetzt ein" (it shows the household for 30 minutes who is shopping) and a 44px "Listenaktionen" menu with "Alle Listen", "Offline speichern" and "Einkauf abschließen". Escape and a press outside close the menu; "Offline speichern" only opens the explicit consent step below the list and saves nothing by itself. "Einkaufsmodus" stays a separate view on this device (entry and search step back, larger check targets) with one hint that names the difference; merging the two modes is an open owner decision. A checked row stays in its place for 10 seconds on a soft fill, struck through, with its own 44px "Rückgängig" named after the item ("Brot: Abhaken rückgängig machen"); the check is saved at once and undo sends the audited reverse check. A confirmed check, undo or retry repaints the row; for 400 ms after it another tap on the same item is ignored, so the second tap of a double tap never reverses it. Then the row moves into "erledigt auf dieser Seite", and focus on an expired undo moves to an item. A tap while another list write (quick add, merge, shopping status) is in flight is answered with "Zuerst laufende Änderungen abwarten.", never dropped. A typed amount ("2 × 500 g Nudeln") shows a preview with "Erkannt hinzufügen" and "Als Text" in place of "Hinzufügen"; Enter never decides and moves focus to "Erkannt hinzufügen", and the form keeps what was typed until the server confirms. An add without an answer (20-second timeout, lost connection, 502/504) says the item may already have been added, in the page's language and never with the browser's own error text. Sent again unchanged, the add keeps its idempotency key and is never added twice; a changed input first asks "Weiteren Artikel hinzufügen?"; a quiet reload shows whether it arrived. From 1050px the entry is a sticky right-hand panel; up to 760px it is a dock above the module rail whose measured height pads the page and its scroll clearance, so a focused row and the end of the list stay clear of it, and shopping mode folds it to its summary. A refused check or reopen (409) compares "Dein Stand" with "Aktueller Stand" in a table: the chosen state always, otherwise only changed fields, with the current value marked, followed by "Aktuellen Stand behalten" or the reviewed confirmation. Collection pages always offer "CSV exportieren" as a 44px text action below the list. It exports the collection's default view across all pages, regardless of the search or the page, so it stays on a search without matches and on an empty later page. On the shopping pages, that view leaves out archived and template lists and the items on archived lists.

### Finishing a purchase

"Einkauf abschließen" shows every item of the list on one page, in up to three panels: "Bitte ergänzen" for what still lacks something, "Ausgefüllt" for what is complete, and "Nicht gekauft" for what is not checked off or not available. Each keeps the order of the list page. An answer moves no item to another panel; only "Aktuellen Vergleich laden · Entwurf behalten" sorts them anew.

A row names the item, its amount and a price once there is one; below that the decision with the pantry product and the place. Where an earlier purchase or the meal plan filled it in, the row says so: "Wie zuletzt", "Aus dem Essensplan" or, in bold because a name is the weakest ground, "Am gleichen Namen erkannt". The label goes as soon as the member chooses another product or place; only "Am gleichen Namen erkannt" stays with another place, because the product still rests on the name alone. Prices and dates are never filled in. What is missing stands there in words as well as in the warning colour: "Bitte wählen" in the cell at the end of the row that later holds "Ändern", so an answer moves nothing, and everything else ("Vorratsprodukt fehlt", "Menge fehlt") below the fields of the row.

"In den Vorrat", "Nur gekauft" and "Nicht gekauft" are 44px buttons in one group named after the item, the chosen one filled with the accent. They show in rows that had no answer and in the open row; without the pantry module "In den Vorrat" is left out. "Nur gekauft" needs nothing more where the list names an amount. "In den Vorrat" opens the form in the row when the product or the place is missing, and that form closes again with an answer that does not need it. "Alle nur gekauft" stands in the heading of "Bitte ergänzen" and shows from two items without an answer on, if need be with a heading that has no item below it. An item ticked just now counts for that once the list has been read again. The button and the heading keep their space until the items are sorted anew. The button answers these items wherever they stand, also one that "Doch gekauft" has just brought back, leaves every answer alone that was already given, says how many items it answered and hands the focus to the heading of the panel.

An amount the list does not name can be entered in the closed row, with the last one as a button ("6 Stück wie zuletzt"), and so can the dates the last purchase had; they stay empty until the member fills them in. Everything else stands in one form that opens in the row behind "Ändern". An entry counts as soon as it is typed; a field without one follows the list and the suggestions, also while the form is open. "Fertig", or Enter in one of its fields, only closes the form or leads to what is missing. What is wrong with an entry stands below its field, in the row as well as in the form; a closed row without that field says it in short ("Menge prüfen"). What is missing or wrong also describes the field for a screen reader. An amount that may hold a thousands separator is asked about there, as with direct consumption. A date typed only by half has no value the page could keep, so it stays in its field: "Fertig", "Ändern" in any row and the way on lead there until it is complete or empty, also when a newer purchase had no such date. An answer given elsewhere counts meanwhile and moves nothing, and nothing is said while somebody still types the date.

"Nicht gekauft" and "Doch gekauft" are ticks of the list itself and follow the pending-write pattern in their row. Afterwards the page reads the list again without sorting it, and only then asks for a product or a place that is still missing. The own tick is not named as a change, even when its answer got lost and the next read shows it. What somebody else changed stands in "Seit deiner letzten Prüfung geändert", in the order of the list and with every suggestion that came, went or leads to another decision, product or place, and the way to the review slip leads there once.

Nothing moves under the finger. A row that changes at a press keeps its place on the screen, and so does a field while somebody types in it. For 400 ms after a press or a later change moved a row or changed its height, or after the page led to an entry, no button of the list answers, so the second tap of a double tap does nothing. A held Enter key presses once. What changes later, such as the answer of a tick, a notice at the top or items that others added or removed, leaves the row with the focus where it is, otherwise the first one in sight; the focus of an item that somebody else removed, or that has nothing left to press, moves to the list. The form closes when its item turns out not to be bought.

The button at the end names the way on. "Zur nächsten offenen Angabe (noch 3)" leads to the one control that is needed next, be it a tick without an answer, a choice or a field, in whichever panel it stands. The heading of "Bitte ergänzen" names the same number. Only "Weiter zum Prüfzettel" is the primary button. Before the slip opens, the page waits for ticks under way and then reads the list again, and with it the products and places chosen by hand. One that is archived or deleted by then is named at its own field, which takes the focus. Suggestions that cannot be read again then stay as they are and lead to the same check; only a reload the member asks for says so, because the slip shows what will be saved. Whoever goes on entering something meanwhile keeps the focus, and the next press checks again. Nothing on the way waits forever: without an answer the page says so at the top, keeps every entry and can be asked again. The slip names what was bought first, each part in the order of the list. Sending it ends a reload of the comparison that is still under way, which would otherwise take the slip and its repeat away. After a refusal the next slip keeps the receipt entries.

The entries live in the open page only, so leaving it asks first while something is entered, a tick is not settled or the purchase is being sent.

### Fuel capture

With exactly one vehicle (and no limited vehicle list) the capture page selects it and loads its counter; choosing another vehicle clears the counter and reloads at once, without "Aktuellen Stand anzeigen". The counter field is called "Kilometerzähler", its options name the reason and start date, and the vehicle's current counter (or its only open one) is preselected for an untouched new entry. Because choosing a vehicle empties the counter of a new entry, that entry takes the new vehicle's counter even when other fields are already filled in, and keeps what was typed; a counter someone chose stays theirs. Currency is a choice of named currencies that defaults to the household currency or EUR and keeps a stored code. With two of quantity, unit price and amount, a note under the amount shows the calculation and its rounding ("Betrag berechnet: 38,46 l × 1,659 EUR/l = 63,80514 EUR, gerundet auf 63,81 EUR."); the third field stays empty for the server and shows "berechnet: …" as its placeholder. The fill-up forms validate before the preview: a focused error summary at the top of the form links each problem to its field, which is marked `aria-invalid` with its message below; a server refusal of the preview appears in the same summary instead of the page top. A missing acknowledgement in the review is answered inside the review at the first unticked hint. A saved fill-up says "Tankung gespeichert", links "Zur Tankhistorie", reloads the selection and keeps saying it was saved if the reload fails. In a recognised receipt, the source column (preview image when one exists, one link to the original) sits beside the fields from 1050px; each field shows its suggestion "Vom Beleg: …" with "Übernehmen" (several candidates are explicit choices with their receipt line), and "Alle Vorschläge übernehmen" fills only fields with one candidate, never submits and moves focus to the first open choice. A taken value is written in the page's number format (38,46 in German, 38.46 in English).

### Review slip

A binding change (fuel save, finishing a purchase, finishing cooking, booking consumption) is preceded by a review slip, with direct consumption in the pantry list as the one exception (see Direct consumption): the existing review panel or confirmation carries `review-slip`, its exact rows sit in `slip-rows` (a 2px dashed top rule, 1px dashed rules between rows, tabular figures, label and value side by side from 761px, stacked below), and the binding action closes the row of actions (stacked first on phones). When the answer to the binding request is unclear (no answer, an unreadable answer, 502 or 504; `HouseholdPending.outcome`), the slip shows "Ergebnis unklar" in a notice framed all round in the warning colour (2px; no side stripe) with "Gleiche Übermittlung wiederholen" (`HouseholdPending.slipUnclear`, or the flow's existing retry control with the same label): it sends the stored request again (same URL, idempotency key and byte-identical body, never one rebuilt from the form), editing stays locked until the outcome is known, and the notice disappears once it is settled. An answer settles the outcome even when the reload after it fails. A refused repeat settles nothing about the first submission, which may be saved, so editing stays locked until the saved state is read again. A purchase, a cooking finish and a consumption booking drop the notice and stay locked until "Aktuellen Vergleich laden", "Gespeicherten Stand laden und prüfen" or "Aktuelle Chargenstände prüfen" has shown the current state, a saved result included; fuel save keeps its unclear panel until "Belegstatus ohne neue Buchung abfragen" or "Ungeklärten Vorgang verbindlich sperren" settles the key. On the cooking page "Gespeicherten Stand laden und prüfen" stays available beside the slip; a reload that still finds the session active keeps the slip and the lock, and an answered finish whose reload fails says "Zubereitung bestätigt." with that review instead of a slip. A server error that saved nothing (other 5xx) is handled per flow: a consumption booking says "Nicht gespeichert." and offers "Erneut versuchen", a purchase keeps its draft and repeats the same request when it is confirmed unchanged, finishing cooking asks for the saved state to be loaded first, and fuel save treats it like an unclear answer.

### Cooking

The current step is the large object of the cooking page: it sits on the navy data surface with every surface token remapped (`--surface`, `--paper-material`, `--display-ink`, `--ink`, `--muted`, `--line`, `--accent` and the rest), its instruction is set at up to 30px, and from 1050px the ingredient checklist sits beside it while the remaining panels follow below. A new timer appears at once as "Wird gestartet …" beside the confirmed timers and is replaced by the confirmed timer; the list itself holds only confirmed timers. Finishing books nothing in the pantry. Consumption is a separate reviewed booking per ingredient (consume or skip, a batch choice in which a batch past its date says "Abgelaufen", or "Verbrauchsdatum überschritten" for a use-by date, and a reason when the decision deviates from the recipe).

### Series editor and expense split

A simple chore needs title, rule and start only: time zone (default the household's), "Termine erzeugen ab", the acknowledgement of older occurrences and the DST note sit behind one "Zeitzone und ältere Termine" disclosure. It opens by itself for a stored zone other than the household's, for an invalid field inside it and when the preview asks for the acknowledgement; its fields are always sent. Preview and save share one action group with a 12px gap, and only one of them is primary: the preview until it is accepted, then the save. Preview dates use one format (the slot's local date and time, the zone named only when it differs from the device's). An input change after a preview hides the save and says "Eingaben geändert. Vorschau erneut prüfen." above the buttons.

The first category line of a new expense split takes the whole amount and follows the total ("Folgt dem Gesamtbetrag, bis du den Teilbetrag änderst oder eine weitere Zeile ergänzt."), so a single-category expense needs the amount once; the line amount is still sent explicitly. Editing the line or adding a second line ends the following.

## Do's and Don'ts

### Do:

- **Do** use semantic CSS properties so every module follows all four palettes.
- **Do** keep labels, headings, native controls, focus, and selection legible in every theme.
- **Do** keep independent actions visibly separated and consequential actions explicit.
- **Do** preserve keyboard focus, native dialog behavior, and the reduced-motion preference.
- **Do** retain real empty, loading, error, conflict, and offline states.

### Don't:

- **Don't** restore the former green palette or hard-code light text on a light surface.
- **Don't** turn record collections or module settings into grids of floating cards.
- **Don't** add external fonts, frontend CDN dependencies, tracking scripts, or decorative gradients.
- **Don't** add decorative eyebrows or substitute text glyphs for the bundled outline icon system. Page headers carry no kicker above the title, and the shell header shows no module kicker. Where directional links, record-row openers, refresh, add and close controls show an icon, it is `chevron-right`, `arrow-left`, `refresh`, `plus` or `x` from `icons.svg`; script-built rows use `HouseholdIcon(name)` with the page's hashed sprite. Arrows inside copy that describe a value change ("5 → 3") stay text.
- **Don't** infer a passed operational or accessibility check from the existence of these design documents.

## Settings and account navigation

General, Modules, Notifications, Security, Users and Audit are independent links in the right-side settings tray, with `aria-current` and role-aware administrative destinations. There is no horizontal settings tab strip. A single button at the far upper right opens the native dialog; the desktop sidebar and mobile rail contain no duplicate menu opener. The tray is at most 344px wide, retains a 24px backdrop on narrow screens, and fills the dynamic viewport height. Account identity and close control remain above a bounded scrolling region containing only settings destinations; installation and the sole logout action remain below it. Module destinations stay in the desktop sidebar or mobile rail. Escape, close and backdrop dismissal restore opener focus. Only the tray content scrolls to reveal the current settings destination, and reduced motion disables its short side entrance.

Signed in, appearance has one control: the Darstellung group at the top of the account tray. The settings page explains where it is and opens the tray instead of repeating the choice, and the header keeps only search, messages and language. The tray still opens on its close control. Public pages (login, offline shells and a required password change, which has no account tray) keep a neutral outline sun that opens the same form in a dialog with a single close control in its heading. Language uses DE/EN shorthand everywhere, as a form in the app and on login and as links on offline shells, with the same accessible names. Both controls have transparent resting backgrounds, translated accessible names and 44px targets. Login names who helps with a forgotten password, because accounts are managed by the household's administrator and there is no self-service reset. When a signed-out visitor checks the scan session on the scans shell, the page says they are not signed in and links to sign-in; the shopping shell instead says that the current permission is missing or that the online sign-in needs checking first. On mobile, the account button opens settings from the right end of the single-row header. Focused content clears the header. Warm Midnight and Pink each offer Light, Dark and System; the selected System mode remains distinct from its currently effective palette.

General provides a personal ordered module list. Desktop pointer dragging, named up/down buttons and arrow keys on the drag handle provide equivalent ordering actions. Rows include paused modules with an explicit state label, so pausing never discards their position. Changes remain a draft until Save; a failed save retains that draft and restores the retry control's focus. A successful save updates both visible rails and focuses its confirmation; Reset immediately clears the stored override and retains focus on its action. Reordering affects only the signed-in account’s module rails and Today shortcuts. Today remains the home destination. A later page request or another signed-in device reads the persisted order. All active modules remain reachable; personal ordering neither activates nor deactivates shared modules.

Audit uses compact disclosure rows with current household-scoped usernames, action/entity summaries and expandable before/after values. Technical IDs are secondary. Missing, null, protected and legacy values stay distinguishable; existing financial visibility rules apply.

German and English are authored application copy. User titles, notes, values, imports and technical identifiers are never translated. Static application labels, accessible names, validation and state messages use explicit embedded catalog calls. Presentation dates/numbers follow the chosen language without changing civil dates, currency or exact monetary command values. Public offline shells have separate validated language cache keys and contain no account data or CSRF tokens.

## Workspace information hierarchy

Use two or three primary module destinations, a short contextual row for the active destination, and a separate Manage page for setup/reference data. Avoid presenting actions as permanent tabs. Preserve selected-record context and unsaved-change confirmation during navigation. Today is the home; the module order remains personal. Warm Midnight/Pink and system-aware light/dark modes use the existing shared tokens; all authored navigation copy supports DE/EN.

### Approved Warm Midnight screen references

The 17 approved household and administrative PNGs are mapped to application routes in [the visual review](docs/visual-fidelity.md). Standard light and system on a light device use the ivory/navy composition.

Use the transparent copper branch in the household header, the Household mark in the sidebar and the vector sprig in the sidebar and account drawer. In the sidebar the sprig occupies only the free space between the last module link and the account box and shrinks away on short windows, so it never sits behind a label. Use the market bag as decoration for shopping. Recipe imagery comes from the recipe's authorized attachment. The empty photo treatment uses the book icon. Paper gradients, fine outlines, restrained shadows and serif card headings distinguish household records from the navy administrative surfaces. Financial amounts and task completion use explicitly labeled scales.
