---
name: agent-orchestrator-design-system
description: "Use for any renderer UI, visual polish, component, layout, theme, motion, or interaction change in Agent Orchestrator. Read before proposing or implementing visual work."
---

# Design system — Agent Orchestrator

Agent Orchestrator (AO) is serious desktop software for supervising parallel AI coding work. It makes the state of a project legible: what is running, what needs a human, what is safe to ship, and where intervention will have the most leverage.

This is a product UI, not a marketing site. It must feel calm under sustained use, reward scanning, and preserve the terminal as a first-class working surface.

## Reference boundary and migration stance

This guide is deliberately based only on these approved visual references: the app shell; sidebar and its project section; tooltips; iconography; typography; tokens and themes; borders, shadows and outlines; the New Task, Clone Repository, Settings and Add Project flows; dropdowns used in Settings and New Task; and the kanban board with its cards.

Do **not** infer a visual rule from another AO screen merely because it exists today. Much of the application is still being de-slopped. Existing rounded cards, isolated borders, shadows, all-caps metadata, extra helper copy, or one-off button styling outside the approved references are migration debt, not precedent.

The guide is a future-state standard and a review tool. When current code conflicts with it, preserve functional behavior but move the surface toward this standard in the smallest safe change. Do not copy a legacy inconsistency into new work.

### Reference implementation map

Use these files to inspect the approved references. They show current behavior and component boundaries; this guide decides which details are intentional future-state rules.

| Surface | Primary reference files |
| --- | --- |
| App shell, page layout, topbar | [center-panel shell](frontend/src/renderer/components/CenterPanelShell.tsx), [page topbar](frontend/src/renderer/components/PageTopbar.tsx), [shell styles](frontend/src/renderer/styles.css) |
| Home landing | [HomePage](frontend/src/renderer/components/HomePage.tsx), [NavRowHighlight](frontend/src/renderer/components/NavRowHighlight.tsx) |
| Sidebar, sidebar buttons, project rows | [Sidebar](frontend/src/renderer/components/Sidebar.tsx), [sidebar primitive](frontend/src/renderer/components/ui/sidebar.tsx), [Button](frontend/src/renderer/components/ui/button.tsx), [NavRowHighlight](frontend/src/renderer/components/NavRowHighlight.tsx) |
| Shell resize grips | [ResizeHandle](frontend/src/renderer/components/ResizeHandle.tsx), [useResizable](frontend/src/renderer/hooks/useResizable.ts) |
| Tokens, themes, typography | [tokens](frontend/src/styles/tokens.css), [renderer semantic styles](frontend/src/renderer/styles.css), [docs tokens](frontend/src/docs/src/styles/tokens.css) |
| Tooltips, icons, buttons | [Tooltip](frontend/src/renderer/components/ui/tooltip.tsx), [Button](frontend/src/renderer/components/ui/button.tsx), [icon usage](frontend/src/renderer/components/icons.tsx) |
| Shared dialog and field primitives | [Dialog](frontend/src/renderer/components/ui/dialog.tsx), [Input](frontend/src/renderer/components/ui/input.tsx), [Label](frontend/src/renderer/components/ui/label.tsx) |
| New Task and its selectors | [New chat page](frontend/src/renderer/components/NewChatPage.tsx), [New Task dialog, cloud projects only for now](frontend/src/renderer/components/NewTaskDialog.tsx), [turn settings bar](frontend/src/renderer/components/chat/TurnSettingsBar.tsx), [task launch hook](frontend/src/renderer/components/TaskComposer.tsx), [settings option menu](frontend/src/renderer/components/settings/SettingsOptionMenu.tsx) |
| Clone Repository and Add Project | [Clone Repository](frontend/src/renderer/components/CloneRepositoryDialog.tsx), [Add Project flow](frontend/src/renderer/components/CreateProjectFlow.tsx), [agent sheet](frontend/src/renderer/components/CreateProjectAgentSheet.tsx) |
| Settings and settings selectors | [Settings dialog](frontend/src/renderer/components/SettingsDialog.tsx), [global settings](frontend/src/renderer/components/GlobalSettingsForm.tsx), [project settings](frontend/src/renderer/components/ProjectSettingsForm.tsx), [Select](frontend/src/renderer/components/ui/select.tsx), [Dropdown menu](frontend/src/renderer/components/ui/dropdown-menu.tsx) |
| Kanban board and cards | [Board route](frontend/src/renderer/components/SessionsBoard.tsx), [renderer adapter](frontend/src/renderer/components/SessionsBoardAdapters.tsx), [shared board/card view](packages/product-ui/src/SessionsBoardView.tsx), [board state presentation](frontend/src/renderer/lib/session-presentation.ts) |

When a referenced file and this guide disagree, follow this guide for new work and log a targeted migration rather than spreading the discrepancy.

## 1. Product and reader

- **Reader:** an engineer coordinating several coding-agent sessions, often while switching among repositories, terminals, pull requests, and reviews.
- **Reader's job:** understand the current state in seconds; open the right session; make a precise intervention; return to the board without losing context.
- **Core object:** a session. Each session carries a task, agent, worktree, conversation or terminal, files, PR, checks, review facts, and derived status.
- **Memorable promise:** “I can run several agents without losing the thread.”
- **Product posture:** operational, technically literate, compact, direct. AO does not pretend that software delivery is effortless; it makes the work visible and tractable.

### Working preferences for design changes

- Prefer direct implementation over a long planning conversation when the intended change is clear. Inspect the existing component and nearby primitives first, then make the smallest coherent change.
- Keep updates and handoffs concise. Explain the user-visible result, meaningful tradeoffs, files or surfaces affected, and verification status; do not narrate routine tool use.
- Preserve unrelated work in a dirty worktree. Do not reset, overwrite, or broaden a change without explicit scope.
- Reuse existing primitives, tokens, and interaction patterns before proposing a new abstraction. If a visual mismatch is local, fix it locally.
- Verify visual changes with the narrowest relevant tests and, when possible, the real renderer surface. Report pre-existing verification blockers separately from regressions introduced by the change.
- Treat repeated feedback as a design rule. When a preference recurs—compact copy, sentence case, alignment, no redundant subtext—encode it here instead of solving it as a one-off.

### Non-negotiable hierarchy

When design requirements compete, preserve them in this order:

1. Truthful operational state and safe actions.
2. The user's active task and their next useful action.
3. Terminal, conversation, file, PR, and review context for the active session.
4. Fast scanning across projects and sessions.
5. A coherent visual system and refined motion.

Never use visual polish to obscure a state transition, destructive action, connection failure, or uncertainty.

## 2. Visual thesis

**Dark-first precision instrument.** AO is a low-glare, near-neutral control surface with calm typography, disciplined color, and dense but breathable information. The visual result should feel more like a thoughtful desktop tool than a generic SaaS dashboard.

- **Decoration:** minimal. Type, alignment, spacing, surface tone, and only necessary one-pixel boundaries establish hierarchy.
- **Material:** layered charcoal surfaces—not pure black—with small tonal shifts reserved for nesting, hover, and elevation.
- **Color:** rare, semantic, and stateful. A colored element must answer “what does this mean?”
- **Shape:** modest radius, not a field of pills. A rounded control should read as a control; a panel should read as one composed container; ordinary metadata should remain text.
- **Density:** compact by default. AO is used all day and needs high information capacity without cramped target sizes.
- **Personality:** quiet competence. No gradients, glass, glow, stock imagery, decorative textures, emoji, or novelty visual language in the working UI, except the transient glass surfaces defined below (LADO fork: the sidebar status slot's mux emoji in §5 are one more exception).

## 3. App architecture expressed visually

AO has one persistent shell; routes replace the center surface rather than replacing the app's orientation.

### Shell

- **Sidebar:** persistent project navigation and global utility. It answers “where am I?” and “what can I switch to?”
- **Center:** the primary task surface: home, board, session, terminals, settings, or setup.
- **Inspector:** contextual detail and secondary actions. It is collapsible, resizable, and must never make the center task unreadable.
- **Topbar/titlebar:** orientation and high-value actions only. It must not duplicate the entire page's controls.

The layout is desktop-first. On constrained widths, preserve task content first, compact or hide sidebar chrome second, and collapse secondary inspector content before reducing control targets below usable size.

### Route rules

- **Home:** intentionally minimal. It introduces the next meaningful action, not a fake dashboard.
  - One centered column (`max-w-[640px]`); no decorative upward translate.
  - "Star us" is a quiet text link with dashed underline on hover — never a filled button, accent pill, or bordered card.
  - Primary actions are a 2×2 grid; standalone agent is a grid cell (Clone to the cloud takes that cell when Developer Mode and Cloud are on), never a full-width extra row. Card labels follow verb + source: Clone a repo, Open a local folder, Open a workspace, Clone to the cloud, Start a standalone agent. Connect Mobile stays in settings — not on home.
  - Recent project rows use shared `NavRowHighlight` (same growing pill as sidebar), not a flat `hover:bg-interactive-hover` wash. On home the pill fills with `bg-card` so a hovered row matches the action cards.
- **Board:** the operational overview. Each lane has a semantic reason to exist and derived status determines placement.
- **Session:** the working room. The conversation or terminal is primary; tabs, files, PRs, and inspector are supporting context.
- **Terminals:** a dedicated surface for standalone shells; do not accidentally route users here from unrelated project-board shortcuts.
- **Settings:** a deliberate configuration surface with grouped sections, explicit save feedback, and no dashboard chrome masquerading as preferences.

### Shell resize grips

Sidebar and inspector share `ResizeHandle`. Do not regress:

- On hover only, a 2px line is drawn over the **center-pane border** (sidebar: `.center-panel-surface` left; inspector: panel `border-l`), fading out at the top and bottom, with a short opacity fade in/out. No pill, nothing painted on click/drag, not always-visible.
- The line is pure CSS inside the hit strip (no JS positioning); `useResizable` stays the only width integrator.
- While dragging, width **must stop at the same min/max as the panel**. Never follow raw `clientX` past limits. Inspector also clamps against computed CSS `max-width` (`--session-inspector-max-width`); prop/`rangeRef` max alone is insufficient.
- Call sites must pass the same `minWidth`/`maxWidth` as `useResizable`.

### Brand → home

The sidebar brand mark/name is the home control. Click navigates home. Do **not** add hover or focus fill behind the brand (`[data-sidebar-brand]` opts out of `.sidebar-focusless` wash in `styles.css`).

## 4. Navigation and project rows

The sidebar is a compact directory, not a second dashboard.

- Use a quiet sentence-case section label only when a section needs disambiguation. Prefer no label to ornamental chrome. Never use ALL CAPS labels.
- Projects form one shared list container: no card gap and no individual row border. Use a subtle divider only between sibling rows.
- Project rows are compact: 28–32px visual height in expanded rail, 12–13px label text, and 14px folder/provider icon. Keep the hit target at least 32px high.
- Project icon/avatar and label are the primary scan anchors. Do not place status pills, branches, diffs, or PR counts in the row by default.
- Expanded sessions are visibly children through indentation and reduced contrast, never through heavy nesting or permanent decorative rails.
- The active project/session uses restrained surface contrast plus a clear selection cue; blue is acceptable for focus/active edge, not as a broad row fill.
- Row actions appear on hover or focus without moving the label. Actions must not change the row's measured width or trigger navigation.
- The collapsed rail is icon-first and keeps tooltips, keyboard focus, and fixed titlebar controls usable.
- Interactive nav rows share `NavRowHighlight`: host backgrounds stay transparent on hover/active/focus; the growing pill owns the fill. Keyboard focus uses `:focus-visible` (not `:focus-within`) so mouse click focus does not stick the pill on.
- Sidebar chrome uses `top`/`bottom` (not `inset-y` + `h-svh`) so `top-(--sidebar-chrome-offset)` can clear the titlebar without fighting a second height constraint.

## 5. Operational state and color

Status is derived from durable runtime, PR, CI, and review facts. The renderer communicates it; it does not invent or store a separate display truth.

### Semantic mapping

| Meaning | Token / visual treatment | Use |
| --- | --- | --- |
| Working | `--color-status-working` / #60a5fa | active spinner, live activity, progress that is currently observed |
| Needs human input | `--color-status-needs-you` / #f06445 | blocked, question, actionable interruption |
| Validating | `--color-status-validating` / #e58bb5 | AO is turning the PR: checks, review pass, or fixing feedback |
| Review / caution | `--color-status-in-review` / #f59e0b | review pending, changes requested |
| Ready / success | `--color-status-ready` / #4ade80 | mergeable, approved, completed actionable success |
| Merged | `--color-status-merged` / #c084fc | historical terminal completion state |
| Failure | `--color-status-exited` / `--destructive` | failed CI, destructive or failed operation |
| Idle / unknown | muted or passive tokens | neutral, not a hidden failure |

### Status glyph rules

Use one fixed status slot where status belongs. Prefer an icon/glyph over a prose badge.

1. If the session is actively working, show the working spinner in `--color-status-working`.
2. Otherwise, if a PR is relevant, show the PR glyph tinted by its actionable state.
3. Otherwise, show a dot: amber/red for attention, muted for idle/complete.

Sidebar session rows apply these rules with distinct shapes, so colour is never the only signal:

- Working: blue spinner (`--color-status-working`). The title sweep is tinted toward the same blue at low strength (40% mixed into the foreground). The open row keeps the spinner without the sweep, and reduced motion stops both.
- Waiting on the user, CI failing, merge conflicts, changes requested: red alert icon. A person's review next: orange alert icon.
- Ready to merge: green pull-request icon. Merged: dimmed purple merge icon.
- A session that changed since the user last opened it: filled muted dot. Once opened: hollow muted ring. The dots stay grey so the sidebar's colour goes to working and to what needs the user.
- A collapsed project shows its strongest state, in this order: a red alert in place of its icon when any session waits on the user; otherwise its icon keeps the orchestrator button's corner dot, breathing muted while any agent works and solid accent for an unopened finished turn.

**LADO fork — sidebar session rows.** The emoji below take the slot before the upstream shapes above; those shapes show only while the agent's activity is unknown. The slot follows the agent's live activity first, and the glyph *replaces* the dot rather than sitting beside it (the same rule as the mux tmux manager). The decision lives in one function, `getSessionStatusGlyphView` (`frontend/src/renderer/lib/session-presentation.ts`):

| Activity | Glyph | Row age tone |
| --- | --- | --- |
| `active` | ⏳ | `--color-term-cyan` (mux's working cyan), regardless of PR state |
| `waiting_input`, `blocked` | ❗ | `--color-status-needs-you`, regardless of PR state |
| not `active`, with an open `needs_input` notification (a LADO worker idle after asking its owner) | ❗ | `--color-status-needs-you`, regardless of PR state |
| `idle` with background work running (a background shell, Monitor or subagent its agent left; `/api/v1/lado/background-tasks`) | 💻, regardless of PR state; its tooltip names the first task and its start | passive (default) |
| `idle` (turn finished) | ✅, regardless of PR state | passive (default) |
| `idle` with status `no_signal`, `exited`, `unknown`, none | the upstream row shapes above: the PR icon, or the unread dot / read ring | passive (default) |

These are mux's own state emoji (`tmux/aitools.go`, `AIState.Icon`), on purpose: the user reads both tools with the same eye, so this fork makes an exception to the no-emoji rule for this slot only. A pulsing 8px dot was the only working signal before, and at its faded phase it read as an idle gray dot; a PR tone also hid a session that was waiting on a person (2026-11-26). Lucide line icons replaced it first but still read as unlike mux (2026-11-27). The emoji slot is a fixed 20px (`w-5`), the width of the upstream icon slot, so the title never shifts between an icon and an emoji.

Do not show multiple competing status chips on a session card or sidebar row. Text labels are allowed when needed for accessibility, an empty state, an inspector summary, or a decision the user must make.

## 6. Tokens: source of truth

Do not introduce one-off hex values, arbitrary radius, or unreviewed spacing. Use `frontend/src/styles/tokens.css` and the semantic aliases in `frontend/src/renderer/styles.css`.

### Surface stack

- Canvas: `--color-bg-primary`
- Raised card / grouped content: `--color-bg-secondary`
- Hover or selected sub-surface: `--color-bg-tertiary` or `--color-interactive-active`
- Popover / modal elevation: `--color-bg-elevated`
- Sidebar: `--color-bg-sidebar`
- Terminal: `--color-bg-terminal-opaque` as a painted surface; preserve terminal-specific text colors
- Boundaries: `--color-border` for ordinary hairlines; `--color-border-strong` only when separation must survive dense content

### Text stack

- Primary content: `--color-text-primary`
- Secondary explanation: `--color-text-muted`
- Passive metadata / de-emphasized chrome: `--color-text-passive`
- Code and links: `--color-text-markdown-code` and `--color-text-markdown-link`
- Never reduce essential task information to passive contrast.

### Accent rules

- `--color-accent` is for the live edge: primary action, focus ring, meaningful selected state, or progress.
- Success, warning, and destructive colors never decorate neutral UI.
- Do not use color as the only state signal. Pair it with a distinct icon, label, position, or action affordance.

## 7. Typography

Use the font tokens. On macOS they resolve to the system faces (SF Pro / SF Mono); elsewhere to the bundled Geist families. Do not add a new web font or substitute a generic font for visual novelty.

- **UI and body:** `--font-family-base` (`-apple-system` on macOS, `Geist Variable` elsewhere).
- **Code, terminal, compact labels:** `--font-family-mono` (`SF Mono` on macOS, `Geist Mono Variable` elsewhere).
- **Terminal on Linux (LADO fork exception):** xterm alone uses `--font-terminal`, the owner's native terminal faces, at 14px, 1.2 line height, a 1.6 minimum contrast, unbrightened bold and a steady cursor. Everywhere else it resolves to `--font-family-mono`.
- **Weights:** 500 medium for controls and small hierarchy; 600 only for headings, selected values, and genuinely primary emphasis.
- **Numbers:** use tabular figures for metrics, timestamps, diffs, and columns where alignment matters.

### Type scale

| Role | Token | Intended use |
| --- | --- | --- |
| Nano | 8px | exceptional compact rail chrome only |
| Micro | 10px / `--font-size-xs` | compact metadata and tight pills |
| Caption | 11px / `--font-size-caption` | lane labels, secondary labels, compact metadata |
| Secondary | 12px / `--font-size-sm` | helper copy and compact list detail |
| Dense control | 13px / `--font-size-base` | buttons, board controls, project rows |
| Body | 14px / `--font-size-md` | readable prose and normal UI content |
| Dialog title | 15px / `--font-size-subtitle` | modal and section titles |
| Empty state | 17px / `--font-size-heading-sm` | short guidance headings |
| Page heading | 21–22px | route-level title only |

Use sentence case everywhere a user reads or acts: page titles, buttons, menu items, field labels, section labels, statuses, and compact metadata. Mono is for code-like values (branches, paths, repository URLs, commands, aligned numbers), not for making ordinary UI feel technical. Never use ALL CAPS labels.

## 8. Spacing, dimensions, and shape

### Spacing

The base unit is 4px. Use the token scale, with 4/6/8/10/12/14/16/18px as the normal dense rhythm. Use 24/32/40px for meaningful section separation, not for routine card padding.

- In a component, keep label → value → helper text close.
- Between peer controls, use 4–8px.
- Between related groups, use 12–16px.
- Between distinct regions, use 20–32px.
- Avoid gaps that only exist to make cards feel separate; let containment and dividers do the work.

### Fixed dimensions

- Compact icon control: 20–24px.
- Standard compact control: 28–32px.
- Board action: 30–36px.
- Minimum pointer target for an ordinary row: 32px; use 36px when the interaction is high-frequency or imprecise.
- Default sidebar: 240px; icon rail: 48px; mobile overlay: 288px.
- Page and session topbar row: 36px on every platform. Windows adds its own 36px window titlebar above the panel.

### Radius and borders

- Borders are exceptional structure, never default decoration. Start with spacing, alignment, type, and a restrained surface shift.
- A hairline is 1px and may separate durable regions: shell panes, a modal from its backdrop, a shared list's adjacent rows, a board lane boundary, or an input's hit area when contrast needs it.
- Do not give every card, row, input group, and nested region its own outline. Never add a border simply because a component is rectangular.
- `--radius-xs` and `--radius-sm` suit tiny controls; `--radius-md` suits buttons and inputs; `--radius-lg` is the maximum routine component radius.
- `--radius-panel` is reserved for route-level framed surfaces and larger dialogs.
- `--radius-full` is only for avatars, dots, and intentional pills.
- Shadows are elevation cues for transient layers only: dialogs, menus, and tooltips. Filled buttons use inset shading plus a barely-there 1% outer shadow (see Buttons), never a visible lift or glow. No permanent card shadows, glow, or decorative drop shadow.
- Focus is not decoration: use the semantic focus ring/outline with sufficient contrast. Never remove it or replace it with a barely visible background shift.
- Avoid cards inside cards. If hierarchy is weak, fix spacing, typography, or surface contrast before adding another border.

## 9. Components and interaction contracts

### Buttons

- One clear primary action per focused region. It uses accent fill or strong foreground contrast.
- Primary and accent labels use medium (500). Filled buttons choose black or white text with the selected 22% lighter bias against their resting fill and keep that text color on hover and press; primary/accent theme tokens provide the same selection for older browsers. This is a visual preference, not a guarantee of minimum WCAG contrast.
- Secondary actions use a quiet surface; tertiary actions are text/icon controls. An outline is a contrast fallback, not the default secondary-button style.
- Icon-only buttons require an accessible label and tooltip when their meaning is not universally obvious.
- Destructive actions require destructive color and confirmation when the operation is difficult to reverse.
- Destructive color is shared across palettes: Gruvbox red, `#fb4934` in dark mode and `#9d0006` in light mode.
- Disabled states explain why when the missing prerequisite is not obvious.
- Every action is a `Button` (`components/ui/button.tsx`); never a raw `<button>` outside `components/ui/`. Rows, cards, tabs and disclosure toggles use `Pressable` (`components/ui/pressable.tsx`); a dialog ✕ uses `CloseButton`.
- Pick the variant for what the action means, not for a look: `primary` (the one main action), `accent` (brand-blue decision the turn waits on: approve, open link), `secondary` (quiet surface), `ghost`, `quiet` (muted toolbar/row actions), `destructive` (danger fill), `destructive-ghost` (remove/delete/kill), `link` (inline text), `outline` (contrast fallback only). Sizes: `xs` 24, `sm` 28, `default` 32, plus `icon-xs`/`icon-sm`/`icon`; `shape="pill"` only for chips. A `className` adjusts layout, never the variant's color, height or hover.
- Ghost-family buttons (`ghost`, `quiet`, `destructive-ghost`) hover with the sidebar's growing pill. On-states come from `aria-pressed`, `data-state="open"` or `data-active="true"`, not from swapping variants. Tabs keep `role="tab"` + `aria-selected` and add `data-active` for the look.
- Topbars, settings, and modal footers use the same `Button` variants as the rest of the app. Topbar icons use `quiet` with `size="icon-sm"`; there is no separate topbar button family.
- Filled buttons adapt daisyUI's inset highlight (12%) and bottom shade (8%) over an edge 13% darker than the fill, with a barely-there 1% outer shadow and no glow. Pressing deepens the background without moving the button. Toggle/open states keep that pressed surface. Buttons, rows, and other controls never scale or shift on press.

### Tooltips and iconography

- Use Lucide icons through the existing shared icon/button primitives. Icons are functional marks, never decoration or a substitute for a missing information hierarchy.
- Default UI icons are 14–16px; use 12px only for dense metadata and 18–20px only for a high-level source choice or empty-state action. Do not enlarge an icon merely to fill empty space.
- Keep stroke weight, optical size, and alignment consistent with nearby controls. Do not mix filled, multicolor, emoji, or custom illustration styles into the working UI (LADO fork: except the sidebar status slot, §5).
- A tooltip names an icon-only action, disambiguates a truncated value, or reveals a compact metric. It must be a short phrase, not a paragraph, help article, or duplicate of visible text.
- Tooltips appear after the existing deliberate hover delay, never block pointer interaction, and remain available to keyboard focus. They should use elevated surface contrast and at most a subtle transient elevation—no dramatic shadow, animation, or callout treatment.

### Inputs, dropdowns, menus, and dialogs

- Labels precede inputs. Placeholder text is an example, never the sole label.
- Validation appears close to the field and uses both wording and semantic color.
- Select/dropdown triggers use the secondary button inset surface; chat composer selectors use the ghost hover pill. Switches use inset track/thumb shading, background-only press feedback, and a sliding thumb with reduced-motion support.
- A select/dropdown trigger is one compact control: selected value first, chevron second; it should not add a second visible label when the surrounding field label already establishes meaning.
- Dropdown content is a single elevated surface with a quiet edge, consistent item height, clear selected/focus state, and dividers only between meaningful groups. Never make each option a separately bordered mini-card.
- Settings and New Task selectors use the same shared menu/select primitive and option rhythm. Model, agent, mode, and settings choices must not invent bespoke pills or popovers.
- Menus group related actions, separate destructive actions once, preserve focus order, and close after a completed single-choice action. Do not use a tooltip to explain a menu item that can be named clearly.
- Dialogs interrupt for a real decision; do not use them for ordinary navigation or success confirmation.
- Dialogs retain the route context beneath them and restore focus to the trigger on close.

### Modal composition

Every modal is one composed, elevated surface: a restrained overlay, one clear title, a close control, the decision/form body, and a concise action area when needed. Modal content has no ornamental header band, no nested card stack, no gradient, and no explanatory prose unless it changes the user's decision.

Cmd+K, the board's archive, and the cloud New task dialog may use the shared `overlay-glass` surface to keep the underlying task visible. This exception is limited to those transient surfaces: use the shared background and blur tokens, preserve text contrast, and fall back to a solid surface in translucent windows or when reduced transparency is requested.

- **Clone Repository:** compact back, title, and close controls establish its place in the Add Project sequence. Repository URL is code-like and uses mono; owner/provider identity may be an unobtrusive visual cue. Destination is one full-width chooser row with its action embedded at the trailing edge. Validate after intent to continue and place field errors directly below the field; do not turn errors into a large alarm card.
- **Add Project:** present one decision at a time. With Cloud on, the first step is two tiles, On this computer and Cloud, with one line each saying where agents run; the local sources come only after On this computer. The sources (Clone a repo, Open a local folder, Open a workspace, Start a standalone agent) are a 2×2 grid of the same tiles, matching the Home grid. A tile is borderless: a faint `interactive-hover` fill at rest, `interactive-active` on hover with no transition, a bare muted icon aligned with the title, and one short line saying why you would pick it, not restating the label. Steps cross-fade in place while the panel springs to the new height; nothing slides sideways. Cloud sign-in and project creation remain part of this same flow rather than a competing dashboard.
- **Settings:** use one modal split into a quiet navigation rail and a content pane. The rail is a list of compact icon-and-text rows with a restrained selected surface; it is not a collection of pills. The content pane gives the active section one sentence-case title, fields in logical groups, and no redundant introduction. Each group is one card with no outline: a filled background groups it and hairline dividers separate its items (rows fit their content with 10px vertical padding); the page title and section headings share the rows' 16px text inset. For project settings, keep the persistent save action anchored in the rail/footer position so it is predictable and does not float beside every field.
- **Errors and status:** show error text close to the failed action or field. Reserve a full-width alert region for a blocking, form-level failure; it is a state treatment, not a permanently outlined component.

#### Settings language and agent-management rules

- Settings names describe the user's job, not internal vocabulary. Use **Agents** for installing and configuring agent tools, and **Accounts** for signing in and managing Codex accounts. Do not use “Harness” or “Subscriptions” as navigation labels for these surfaces.
- Remove introductory copy when the title, control, or nearby status already explains the task. Keep only text that changes a decision, explains a failure, or provides a required next step.
- Use concise, sentence-case labels and ordinary search placeholders such as “Search agents”. Avoid trailing ellipses in simple search fields and avoid repeating the same context in a label, placeholder, and subtext.
- Agent installation rows use one shared install control: a ghost **Install · <method>** button with a borderless chevron menu for other methods. The installed state is terminal: show muted **Installed** text (not a button), hide installation details, and do not show a separate check icon or retry/details affordance.
- When a completed install method is trustworthy, the secondary line may say “Installed via Homebrew”, “Installed via npm”, or “Installed via Official”. Never display internal cache fingerprints, hashes, or other implementation identifiers as user-facing versions.
- Installation details are an expandable disclosure below the row's primary controls. Animate the details region between collapsed and expanded states, keep the disclosure control below the details, and align the content with the agent icon/list edge.
- Icon-only actions must have an accessible name and a tooltip when their meaning is not obvious. If a text action already fits naturally, prefer the text action over an icon-only control.

### Kanban board and cards

- The board is the project’s operational overview, not a KPI dashboard. The canonical delivery lanes are Working, Needs you, In review, and Ready to merge; archive is a separate history state.
- The archive is not part of the board surface. A quiet Archived sessions button with its count sits under the lanes (30px, with an even 4px gap to the row's divider and the panel's bottom and left edges, so its label sits on the sidebar account row's line) and opens the archive in the Cmd+K surface: a full-height modal (it keeps its size however few cards match) with a focused search field over a grid of the archived sessions as compact board cards (same menu and actions; no Terminated status, PR progress line or footer strip: the title, then the branch with the time at its end, then the PRs on their own line), at least three to a row, every card in a row as tall as the tallest, newest first. One selection lights one card (the hover fill and a `border-strong` edge, switched instantly with no fade): the arrow keys move it through the grid as laid out (Left/Right one card within the row, stopping at its ends, Up/Down one row in the same column, Home/End, PageUp/PageDown), and the pointer takes it only when it actually moves. The search field keeps focus and points at the selected card (a combobox over a grid, since each card holds its own buttons and links). Enter or a click opens the session; ⌘↵ restores the selected card; ⌘⌫ asks to delete it through the same confirm as its trash button (from the search only when there is no text before the caret, so it never takes over text editing). Tab walks the selected card's own controls, then the close ✕, then back to the search. The search bar ends in the dialog's close ✕, and Cmd+K's Archived sessions (current project) and Archived sessions in a sidebar project's ⋮ and right-click menu (one shared list, with the count trailing, hidden while the archive is empty) open the same modal. Every entry point to it is named Archived sessions, a place, never a bare Archive, which reads as archiving the project; Archive stays the verb for archiving one session. It opens over whatever page is showing, never navigating there (only opening or restoring a session from it moves the user), and closing it leaves the page as it was.
- Lanes are one continuous grid separated by shared vertical dividers, with a compact header: semantic dot, sentence-case name, and count. Do not turn every lane into a rounded panel.
- A board card represents one session—the legitimate exception to “no individual borders.” It is an actionable object with a bounded, draggable/clickable area. Keep its edge quiet; attention is expressed by the single semantic status treatment, not extra colored strips, badges, or shadows.
- Card information order: agent avatar + task title; branch only when it adds identity; PR/review evidence only when present; one derived status line; then compact time/usage metadata. Avoid duplicate status words, repeated provider names, and metric clutter.
- Title gets the visual weight. Avatar is small and recognisable, branch is mono and muted, PRs are compact evidence links, and timestamps/numbers use tabular figures where they scan in columns.
- One fixed action slot may appear on hover/focus without shifting the title. Destructive action remains visually quiet until intentional hover/focus but always keyboard reachable.
- Needs-human attention may use the dedicated semantic color and restrained motion. Do not pulse multiple cards, animate lane counts, or make success/caution states compete for attention.

### Shared-list rule

When several peer objects are primarily chosen or scanned—projects, settings sections, source choices, dropdown options—use a shared surface with adjacent rows and subtle dividers where necessary. Use individual cards only when each object carries a distinct, actionable operational payload, as board sessions do. Settings cards follow this with no outline: the filled background groups them and hairline dividers separate the items (rows fit their content with 10px vertical padding).

### Terminal and conversation

- The terminal is a working surface, not a decorative dark panel. Preserve its own palette, contrast, scroll behavior, and selection semantics.
- Never layer translucent UI or decorative gradients over live terminal content.
- Chat and TUI are alternate interfaces for the same session. Their surrounding orientation and actions must remain coherent across mode changes.

## 10. Motion, transitions, and feedback

Motion is functional and modest.

- Fast feedback: `--duration-fast` (120ms) for hover, color, icon, and small opacity changes.
- Normal movement: `--duration-normal` (150ms) for small layout and panel state changes.
- Sidebar and route shell may use the established ~280ms settle transition where layout must remain spatially legible.
- Use ease-out for entry, ease-in for exit, and ease-in-out for positional movement.
- The working spinner/pulse may animate to show liveness. Do not animate text, metrics, or layout merely to make the interface feel busy.
- Animations that loop or run while the user types animate only `transform` or `opacity`. Chromium runs those on the compositor; any other property (`background-position`, `mask-position`, `width`, `top`, `box-shadow`, color) restyles and repaints the element on the main thread every frame and delays input. `will-change` does not change that.
- For a light sweep across text, copy `.sidebar-working-shimmer` in `styles.css`: a masked copy of the text moved with `transform`. Do not add new uses of `.chat-working-shimmer`, which animates `background-position`.
- Check a new looping animation in a DevTools performance trace: while the page is otherwise idle it should show no Recalculate Style or Paint on every frame.
- Respect reduced-motion preferences: remove nonessential transforms and reduce transitions to immediate state changes.

## 11. Platform and responsive behavior

- **macOS:** maintain traffic-light clearance and the fixed titlebar navigation cluster. Page and session headers are the drag region; controls inside them opt out.
- **Windows/Linux:** each page renders its own header inside the center panel; preserve the Windows titlebar and Linux native frame and collapsed-sidebar inset.
- **Narrow center panels:** compact secondary actions, then inspector content, before hiding the task itself.
- **Sidebar:** may collapse to its icon rail or an overlay; every icon must remain labeled through tooltip and accessible name.
- **Inspector:** collapses to zero without reflowing the active terminal/chat into an unusable transient width.
- **Keyboard:** every action that is visible on hover must be reachable by focus; shortcuts must respect the current route and never trigger a surprising cross-surface navigation.

## 12. Accessibility and resilience

- Meet contrast requirements in both dark and light themes; test real token pairs rather than assumed hex values.
- Visible focus rings use the semantic focus/ring token and are never removed for mouse-centric aesthetics.
- Communicate loading, error, offline, empty, and permission states explicitly.
- Preserve text alternatives for icons, provider avatars, status glyphs, and action-only buttons.
- Do not infer that a session is dead from an absent or failed runtime probe; the UI must communicate uncertainty accurately.
- Preserve spatial continuity while data streams: avoid flicker, sudden reorder, and broad skeleton replacement for a small local update.

### Interaction lifecycle to design and test

For every approved surface, design the full lifecycle rather than only the happy-path screenshot:

| Moment | Required question |
| --- | --- |
| Arrive | Is the purpose and next action clear without tutorial copy? |
| Leave untouched | Is there a calm, complete default state with no fake urgency? |
| Begin | Does focus move predictably and does the control state make the pending decision obvious? |
| Active / submitting | Is progress local, truthful, and free of layout shift or duplicate submit affordances? |
| Finish | Does success move the user forward naturally; does failure explain the actionable next step in place? |
| Interrupt | Do Escape, close, navigation, lost focus, daemon/network failure, disabled actions, and changed project/session state preserve user work and restore a predictable focus target? |

Test meaningful variants: dark/light theme, expanded/collapsed sidebar, long project or task text, keyboard-only use, narrow central pane, loading/error/empty state, and a state change arriving while the surface is open.

## 13. Explicit anti-patterns

Reject these patterns in renderer work unless a specific exception is approved:

- Generic SaaS hero/feature-grid language inside the application shell.
- Decorative gradients, glows, glass (except the Cmd+K, archive, and cloud New task surfaces defined above), blobs, textures, or ornamental shadows.
- ALL CAPS labels, uppercase tracking used as decoration, or mono used to make ordinary prose look technical.
- A rainbow of status colors, decorative accent borders, or color-only meaning.
- Oversized avatars or icons that compete with task names and state.
- Large empty padding that lowers operational density without aiding comprehension.
- Uniform rounded cards separated by gaps when a shared container with dividers better expresses a list.
- A border around every row, field, option, card, and nested panel; stacks of outlined containers; or a drop shadow on permanent content.
- Repeated labels, helper paragraphs, captions, or subtext that merely restate an obvious control or choice.
- A new button, select, tooltip, menu, dialog, or icon treatment when the matching shared primitive already exists.
- Repeated metric tiles when one table, timeline, or state glyph is clearer.
- Tiny low-contrast explanatory copy that conceals an important system state.
- Fake terminal screenshots, fake progress, or generic “AI” illustration.
- Moving controls on hover, layout shifts on data refresh, or shortcut behavior that changes routes unexpectedly.

## 14. Implementation rules

- Start with existing renderer components, shadcn primitives, semantic tokens, and nearby patterns.
- Do not create a parallel token system, raw inline color palette, or one-off global style for a single screen.
- Keep visual behavior in the renderer; daemon facts and lifecycle logic remain in the backend.
- For a new named token, prove that existing semantic roles cannot express the need. Add it to `frontend/src/styles/tokens.css`, then expose it through `styles.css` only when Tailwind/component usage requires it.
- For visual changes, test dark and light themes, compact sidebar, narrow center panel, keyboard focus, disabled/loading/error states, and at least one screen with real long project/session names.

## 15. Design QA checklist

Before calling a visual change done, verify:

1. Does the reader see the active task and next useful action before secondary metadata?
2. Is every color semantic and every status truthful?
3. Did we reuse existing tokens and primitives?
4. Is every word sentence case, necessary, and at the right point in the decision—not a label or subtext duplicate?
5. Did we remove default borders/shadows and then add back only the structural ones this surface genuinely needs?
6. Are peer choices a shared list with dividers rather than spaced, individually bordered cards?
7. Are dense lists grouped and scan-friendly without becoming cramped? Are project rows compact enough for an all-day sidebar?
8. Does focus work without hover? Does reduced motion remain coherent? Are icon-only actions named by accessible label and, where needed, tooltip?
9. Does the change hold on dark/light themes, all desktop platforms, compact sidebar, narrow center width, long text, and loading/error/empty states?
10. Did we avoid introducing a generic dashboard/card-grid pattern where AO already has a stronger operational model?

### Review outcome

Approve only when the answer to every applicable check is yes. Otherwise classify the finding so the next step is concrete:

- **Blocker:** creates misleading operational state, inaccessible action/focus, unsafe destructive affordance, or a new one-off primitive.
- **Must fix:** violates an explicit visual rule: heavy/individual borders, gradient, permanent decorative shadow, ALL CAPS label, noisy helper copy, or duplicated component treatment.
- **Follow-up migration:** a legacy surface outside this reference boundary that should be aligned later; record it without using it to lower the standard for this change.

## Decisions log

| Date | Decision | Rationale |
| --- | --- | --- |
| 2026-09-03 | Dark-first, token-led, compact operational UI | Matches AO's long-running desktop workflow and renderer source of truth. |
| 2026-09-03 | Geist/Geist Mono remain the typographic system | They are bundled, legible at dense sizes, and already define renderer hierarchy. |
| 2026-10-09 | macOS uses SF Pro / SF Mono; Geist stays the bundled default elsewhere | System faces match native macOS chrome and get optical sizing for free. |
| 2026-09-03 | Color is reserved for semantics and active focus | Parallel-agent supervision depends on fast, trustworthy scanning. |
| 2026-09-03 | Shared list containers with dividers are preferred over spaced sibling cards | Better density and clearer grouping for projects and sessions. |
| 2026-09-03 | Existing platform shell behavior is part of the design system | macOS traffic lights, Windows titlebar, and collapsible inspector are product behavior, not incidental CSS. |
| 2026-09-03 | The approved reference set is intentionally narrow | AO is mid-migration; unfinished screens must not become accidental design authority. |
| 2026-09-03 | Sentence case and concise decision-relevant copy are mandatory | The interface should carry operational clarity through hierarchy and state, not verbose explanation or technical-looking labels. |
| 2026-09-03 | Borders and shadows are structural/elevational exceptions | The future UI favors one composed surface, shared lists, quiet dividers, and stable hierarchy over a field of outlined cards. |
| 2026-09-04 | Settings language follows the user's task, not internal architecture | “Agents” describes installation/setup and “Accounts” describes sign-in/account management more clearly than “Harness” or “Subscriptions”. |
| 2026-09-04 | Installed agent rows use a terminal, compact state | A disabled Installed button is clearer than a detached check icon; stale details must not make a completed installation look actionable. |
| 2026-09-04 | Only trustworthy user-facing data belongs below an agent name | The model catalog's `binaryVersion` is an internal cache fingerprint, so it must not be presented as a CLI version. |
| 2026-09-16 | Home: quiet Star-us link; 2×2 action grid with standalone in-grid; recent rows use NavRowHighlight | Rejected accent CTAs, Connect Mobile on home, and flat hover washes — keep home minimal and aligned with sidebar row chrome. |
| 2026-09-16 | Brand mark clicks to home with no hover/focus fill | Separate home affordance and sidebar focus wash on the brand were rejected. |
| 2026-09-16 | Resize grips: fixed 80vh hover pill on center-pane border; clamp to panel min/max ∩ CSS max-width | Rejected always-on/`::after`/inset grips and unclamped pointer-following (inspector flew past both limits). |
| 2026-10-08 | Resize grips: replaced the 80vh pill with a hover-only 2px line on the edge that fades out at both ends | The pill (including active/click state and cursor-following variants) looked bad; JS border tracking removed. |
| 2026-10-09 | Home: with Developer Mode and Cloud on, Clone to the cloud replaces the standalone cell; card labels use verb + source; cards rest on `bg-card` and hover to `bg-accent`; recent rows sit under the grid with no heading of their own, one 40px line each (no path), hover pill on `bg-card` | A fifth full-width row broke the 2×2 grid; the old translucent hover made cards darker instead of lifting them; the separate recent-projects title and two-line rows made home taller than it needs to be. |
| 2026-10-14 | Installed agent rows show muted "Installed" text; install is one ghost "Install · <method>" with a borderless chevron menu | A disabled filled button read as a control, and the bordered split pill broke the settings rule that only inputs, selects and switches carry an edge or fill. Supersedes the 2026-09-04 disabled-button row. |
| 2026-10-14 | Settings cards: no outline, filled background groups them, hairline dividers between items, rows fit their content with 10px vertical padding | The person asked for borders only between items, not around containers. Rows sit 16px in from the card edge and the page title and section headings follow that inset. |
| 2026-10-15 | New Task is a page, not a modal (cloud projects keep the dialog for now): the session's own chat with no session yet. An empty header-height strip (window drag on macOS) holds the session header's place, the empty chat centers in the window, the agent sits at the top of the model menu, and the project is the only control in a tray hung under the composer. Sending keeps everything in place with no composer shimmer; the composer stays usable for queued follow-ups while the session sets up, and the session header slides into the strip. Welcome sample prompts are a centered row of bordered pill chips with short labels | The modal hid the chat the task becomes, and every handoff moved the composer; the chips are an intentional pill exception, read as suggestions rather than list rows. |
| 2026-10-19 | LADO fork: a LADO project's board leads with a Plan lane (idle dot, "Plan", count). Its task card keeps the session card's edge, radius and padding, and shows the issue title, the issue number as a mono link, one status line (Draft or Issue closed) with the created time, and one hover/focus action slot for Cancel; no agent avatar until a session runs. In a workspace with several repositories the issue number reads `back#12`, the composer's context row names the issue repository with the shared select, and the import list groups issues under repository rows. Connecting a repository follows the Clone Repository dialog; once the check passes, where the clone goes (its own project, a new workspace, an existing workspace) is one shared choice list with dividers. | A task is an issue waiting for a plan, with no session yet (docs/LJY-PRD/TDD.md §3.3), so it cannot be a session card; reusing the session card's shape keeps the board one system. |
| 2026-10-20 | LADO fork: the board leads with two LADO lanes, Plan and Queued, both with the idle dot; Plan holds the tasks the human acts on next and Queued the approved ones LADO acts on next. A task card's one status line gets a dot: needs-you for a plan waiting for review, a plan with problems or a failed plan request; ready for Approved; muted otherwise (Draft, Plan requested, Issue closed). Clicking a card or its title opens the task view, one settings-style dialog: the issue and its comments as a shared list on the left, where each comment left out of plans says why and the others offer Use as plan; the plan on the right with a revision select, its problems, facts and steps; the decisions in the footer (Request a plan, Request changes, Approve plan as the primary action). Approving shows the desktop app's native confirmation; there is no success dialog, the card moves to Queued. | Approving one exact plan revision is a real decision, so it gets a dialog; seeing the issue, the comment a plan follows and the plan side by side is what the decision needs. Color stays on the cards that need the human. |
| 2026-10-22 | LADO fork: Settings → Rules is one page: the shared search field with a quiet "New rule" at its trailing edge, then a "Protected rules" card, one card per category, and a collapsed "Archived" group. A protected row (Plan approval required, Permission ceiling) shows its description and either muted "Always on" or the shared settings select for the ceiling's mode, which changes only after the desktop app's native confirmation; it has no switch and no menu. Every other row has its name, one muted line (a built-in rule's description, how strongly LADO applies the rule, where it is forced on or off; under Archived also the category no heading names there), the Global switch, and a row menu: Edit, History, Archive, a divider, then Delete in destructive color behind a confirmation (built-in rules never offer Delete). A change that reaches approved tasks first lists them (title and mono issue number) with Change and Cancel; any other change applies without a dialog. The rule editor and history use the settings dialog frame, and the daemon's validation message sits under its field. | Turning a rule off, archiving it and deleting it mean different things (off keeps it ready to turn on, archive retires it but keeps its versions, delete removes a rule no approval used), so each is its own action and only the irreversible one asks first. Protected rules cannot be off, so they state that instead of showing a disabled switch; the ceiling is the one rule that widens what agents may do, so the person confirms it at the desktop. Naming the approved tasks a change sends back to review keeps that state from surprising anyone. |
| 2026-10-22 | LADO fork: project Rules page, task view Plan \| Rules tabs and the two new card states. Project settings → Rules (local LADO projects only) is one "Rules for this project" card with a quiet "New rule for this project" at its heading: each rule is a row with the shared select Inherit / On / Off and one muted line for what applies and where it comes from (from Global, from the project, set here); protected rows say muted "Always on". A read-only "From AO project config" card lists the AO instructions, a read error in place of the size. The task view's right pane has two tabs, Plan and Rules (the shared tabs); the revision select of the 2026-10-20 row sits in the Plan tab's header. The Rules tab starts at the rows' 16px inset with the agent and its mode, then whether the approval still holds (ready dot only when the rules match and nothing blocks; needs-you dot when they changed or block the run, the changed rules listed below it), then the problems, each with its severity in words and a dot (needs-you for blocking); after them the task's overrides, the AO instructions and the collapsed rule text for the worker. On the board an approved task whose rules changed shows "Rules need review" and one whose rules block the run "Blocked", both in the Plan lane with the needs-you dot, or muted "Plan requested" while a new plan is on its way. A Blocked task is not approved again: its Approve plan stays disabled under a notice that it can be approved once the problems are fixed. A protected rule's row menu holds History only (amends "no menu" in the row above). | Approving a Blocked task again would sign the same rules and leave it blocked; fixing the agent or the rules changes the rules hash, the task becomes Rules need review, and that approval is the real decision. Rules that stop the run must not read as approved and ready, so only a match without a blocking problem gets the ready dot. Plan and Rules are two views of one decision, so they share the pane rather than stacking. The ceiling's history is how its changes are checked, so a protected rule keeps that one read-only action. |
| 2026-10-23 | LADO fork: Runs settings and project LADO section. Settings → Runs sits right after Rules: a one-line muted note under the page title (the values apply only to approved tasks in projects with LADO mode on), then one card: "Concurrent runs" (the shared settings select, 1–8), "Maximum run time" (the shared select: Off, 1, 2, 4, 8, 12, 24 hours) and "Wait while memory is tight" (a switch with one muted line). A change saves at once with all three values: the chosen value shows while the controls are disabled, and a refusal puts the daemon's message under the row that changed while the saved value comes back. Project settings → LADO (local projects only, before Rules, in or out of LADO mode) is one card with no heading: the "LADO mode" switch with one muted line (when on, the project's workers start only from approved plans) and "Concurrent runs in this project" (the shared select, 1–8), which also changes while the mode is off. Turning the mode on is a plain change, and the daemon's refusal while tracker intake is on shows under the row; turning it off goes through the desktop app's native confirmation, and the switch shows on while it asks and stays on after a cancel. | Both caps stop at 8 because LADO runs on one person's computer: every run is a full agent session with its own worktree, so the defaults (2 overall, 1 per project) keep the desktop responsive and a few more are the most one person can review; more would be a fleet. Turning the mode off lets workers start without an approved plan, so the person confirms it at the desktop like an approval; turning it on only adds the gate. The switch shows only the mode the daemon holds, so a cancelled confirmation never flips it. The run settings are reversible preferences, so they save without a dialog. |
| 2026-10-23 | LADO fork: queue states, run line and run panel. The Plan lane holds Draft, Planned, Rules need review (or Needs approval again when the issue changed or the approval was never queued), Blocked and Failed, all but Draft with the needs-you dot; the Queued lane holds Queued (ready dot) and Starting (working dot). A task card keeps its one status line and may add one muted line under its label: what a queued task waits for (a free run slot, memory, the issue, LADO mode, or "Trying again in 2 min." for a retry), "Attempt n of 3" once LADO tried, or why the task needs the human again, is blocked or failed. Once a worker starts the task leaves the lanes (Running, Completed, and Closed without merge after a run); an issue closed before any run stays as Issue closed. In the task view a queued plan shows its state and reason where Approve plan was; after a run starts, the first row of the footer names the run's state with its dot, why it failed, Open session (the session route) and the PR as a mono link, and Failed enables Approve plan again unless the worker's session still lives. A run's board card gets one muted line above its status line, "LADO · plan r3 · rules 1a2b3c4" with the hash in mono, only in a project in LADO mode. The session inspector's Summary tab opens with a "LADO run" section (the shared inspector section) for LADO runs only: agent and model, mode, permission ceiling, plan revision and when it was approved, the rules that were on (built-in names translated) with the snapshot hash, how far the base moved (hidden at 0 or unknown), when LADO stops the run or that it stopped it, and the worker's rule text collapsed. | The lanes hold what the human or LADO acts on next; once a worker runs, its session card is the task's place on the board, and keeping the task card too would show one piece of work twice. Color stays on what needs the human: a slot wait or a retry is LADO's to handle, so it is a muted line, not a color. The card line and the panel show each run's snapshot where the run is (docs/LJY-PRD/HARNESS.md §12) without a second status chip, and the same hash on both ties them together. The panel takes the Summary tab's context slot, since the inspector rail is the resizable frame around the whole tabbed inspector. |
| 2026-10-26 | LADO fork: review fixes to the queue and run screens. A retry line names the clock time of the next try ("Trying again at 02:32 PM") and the run panel's deadline the time LADO stops the run ("Stops at 06:05 PM"), each with the date when it is not today, through the app's `formatResetTime`; once the worker opened a PR, the panel says the time limit no longer applies. The Queued lane lists tasks oldest approval first, the order LADO starts them. A failed task's view adds the queue entry's error as one muted line under the run's status line, truncated, with the whole text on hover. Only the run's state and reason are the status region; Open session and the PR link are controls beside it. Supersedes the "Trying again in 2 min." example of the 2026-10-23 row. | A relative time freezes on a card or panel nobody refreshes, so "in 2 min." turns false while a clock time stays true. The lane's order is the dispatcher's, so the top card is the one that starts next. The entry's error is the one place that says what the last attempt ran into. |
| 2026-10-26 | LADO fork: Settings → Local setup sits between Rules and Runs. Under the page title one muted line says what the page is for (adopted items apply only to the sessions this app starts), then the clock time of the last scan, a quiet "Scan again" and, while something can be adopted, a quiet "Adopt…". On an OS where LADO has not measured delivery a caution-colored line says adoption is off there, and Adopt… stays disabled with that line as its description; a checked OS gets no line. A "Conflicts" card, only when there are any, lists blocking conflicts, then warnings, then notes, each with its dot, its severity in words, the conflict in words and the item it is about; "Turn off" turns that item off at Global, "Accept" accepts a warning for the item's current content, and an accepted warning says so. One card per tool (Claude Code, Codex) groups the entries by kind under quiet captions (Instructions, Settings, Skills, Agents, Commands, Output styles, Hook scripts, MCP servers, Other) with dividers between the entries: the name, one state line (Managed · On or Off, Adoptable, Not adoptable with the reason, Never adopted or Not managed with the reason, Repository file) and the path in mono under its tool folder's or project's name. A managed item has its Global switch, which the desktop app's native confirmation guards when it turns on an item that can run commands, and a row menu with Delete in destructive color behind a confirmation. What LADO never adopts or leaves to the tool waits in a collapsed "Not managed" group under each card. Adopt… opens one settings-style dialog: what moving means for Claude Code and Codex used outside the app and that a backup and Restore exist, the entries with a checkbox and the shared select Move / Keep in place and where each goes, the commands LADO rewrites (before and after in mono), the conflicts the adoption brings (only a command LADO cannot rewrite stops it; any other blocking conflict shows in the caution tone), what is running with "Check again", and "Adopt n items", which ends in the desktop app's native confirmation; the dialog then reports what moved and the checks, or the stage and path where a stopped adoption left things, with no success dialog of its own. An "Adoptions" card lists adoptions newest first (when, how many items, Completed, Stopped partway or Restored with its time) with a quiet Restore, which also goes through the desktop confirmation; its report lists each original's path and what happened to it, including the copy put beside something new. | Adoption removes the developer's own files, so everything it changes shows before the desktop confirmation, and an OS without measured delivery refuses adoption outright instead of half-working. One card per tool grouped by kind follows how the tools lay out their folders, keeps the long tail of tool state out of the way, and leaves the conflicts, which decide whether LADO tasks can run, at the top. Turning an item off, accepting a warning and deleting an item mean different things, so each is its own action and only the irreversible delete asks first; Restore is the way back from every adoption, a partial one too. |
| 2026-10-26 | LADO fork: local setup editor, drift and the project and task setup. In Settings → Local setup a managed item's row menu holds Edit, History, Review change (only while its managed copy was changed by hand), a divider, then Delete, and a conflict that names an item adds a quiet "Edit". The editor uses the settings dialog frame at its wide size: a Markdown item in the shared Markdown editor, a settings key or an MCP server as JSON and a hook script as plain text in a code editor with the same look. "Review changes" runs the daemon's dry run and shows the difference as the Files panel draws a diff, the conflicts the change adds and ends, and whether saving asks for the desktop app's confirmation; Save then names the approved tasks the change reaches before it is made, as a rule change does. A newer version stops the save with a notice and Reload, which keeps the edits on top of it. A folder item opens read-only: its files with their sizes and the managed folder's path, to change there and keep under drift. History lists the versions newest first (number, time, who made it) with the selected version's text or files. A "Changes found" card, only while there is drift, lists managed copies changed by hand, whose Review shows the difference against the latest version with "Keep as version n" as the primary action and "Revert to version n" in destructive color, and new entries at a tool's own location, whose Adopt… opens the adoption with that entry alone. "New item" opens one dialog for tool, kind, name and content with the same review. Project settings → Rules adds "Local setup for this project" (both tools' managed items with the shared select Inherit / On / Off and one muted line for the tool, the kind, what applies and where it comes from) and a read-only "From the repository" card (each setup file the repository tracks in mono with its tool, kind and size), whose Edit opens that project's New Task composer with "Update <path>" as its first line. The task's Rules tab adds "Local setup for this task" (the worker tool's items with the same select), the setup items added, removed and changed since the approval under the rules comparison, and the accepted warnings as muted lines; the run panel lists the snapshot's setup items by name, collapsed. A review reason reads "rules or local setup changed". | Text items are small and edited often, so the app edits them with the difference in front of the save; a folder holds programs and assets the app cannot show, so it changes where it lives and comes back through drift, which never changes a session until it is kept. Keeping a copy changed by hand and reverting it are opposite answers to the same difference, so they share one review, and only revert throws work away. A repository file reaches workers through the base branch, so changing one is a task's work, not a setting. |
| 2026-10-27 | LADO fork: local setup review fixes. The adoptions card names what holds a restore back, the live AO sessions and the running Claude Code and Codex programs, in one caution-colored line under the adoption with a quiet "Check again" beside Restore, which stays disabled until they close; an adoption under way reads "In progress" with no Restore, and the restore report adds "Deleted in LADO, not put back" and a note that later versions stay in LADO. The desktop app's confirmation of a setup change names what it does (turn on or off at a scope, follow Global or the project with what that turns the item to, delete, new item, new version, keep drift), quotes the content it signs as one line of at most 300 characters, and counts the blocking conflicts the change adds; every change to an item that can run commands or widen access asks, turning it off and deleting it too. Restore's confirmation names when the adoption ran instead of its id. The conflicts card gives an accepted warning a quiet "Revoke acceptance", names the item in the accessible name of each repeated Turn off, Accept and Revoke, and keeps an editor it opened when the last conflict goes away. "New item" is disabled with the OS line as its description where adoption is, and the editor answers an edit of a copy changed by hand with "Keep or revert that change first" and a quiet "Review change". | Restoring while a tool runs is refused, so saying so before the click saves a refused confirmation; the human confirms what is signed, so the confirmation shows the content and its consequences rather than a hash alone. Revoking undoes an acceptance and needs no confirmation, like accepting. |
| 2026-10-27 | LADO fork: verification section, run status and session line. Once a LADO run's worker opened a PR, the session inspector's Summary tab adds a "Verification" section (the shared inspector section) under "LADO run". Its first line names where the integration stands in the task's words, with its dot (Validating and what it waits for or what failed, Integration pending with the needs-you dot, Integrating, Completed, Closed without merge), and "Head" with the head's first 7 characters in mono at the trailing edge; while LADO has no record of the head it reads "Checking the head…" with the validating dot. Then one row per verification item in the daemon's order (Required checks, Check commands, Commit messages, Changed paths, Base branch, Remote protection, Review, Evidence): a dot (ready for a pass, working for a wait, the failure color for a fail, needs-you for what the developer must confirm, idle for information), the item's name and one muted, truncated line saying what passed, waits, failed or needs confirming, the whole text on hover ("3 of 3 required checks passed", "2 paths outside the plan: …", "Not protected: rulesets missing lado/integration required"); an item that does not apply to the run keeps its place in the passive text color. The Check commands row lists each command with its state and duration, its output folded (mono, height-limited, scrolling) and, under the list of commands, a quiet "Run again"; the Evidence row holds a folded list of the plan's acceptance criteria, each with its number and words, its state (Linked, Claimed only, Inferred, Stale) and what backs it (a CI check, a check command or a commit in mono, or the worker's claim). The section ends with the one decision the head allows: "Approve integration…" (the primary button; the desktop app's native confirmation asks, and a cancel changes nothing) while the integration is pending, and "Merge" once the head is approved; each is disabled while it runs, and a refusal shows the daemon's reason under it. The task view's footer run line takes the same states, reasons and decision, plus one caution-colored line when LADO could not post the approved head's status yet. A run's board card line adds " · " and the state word for Validating, Integration pending (with the needs-you dot) and Integrating, or "Merged without an integration approval"; it stays one muted line. | The developer approves one exact head, so everything LADO checked on it shows in one place and the decision sits under that evidence; the section reads the run's one answer, so its state, rows and decision are about the same head. A failed item is the worker's to fix (LADO asks it to) and is told apart from what only the human can confirm, so only the latter takes the needs-you color. The card line names only what the card's own status cannot (it already shows a running worker or a merged PR), and only the integration approval, the human's turn, gets a color there. |
| 2026-10-27 | LADO fork: project checks, protection and protected paths. Project settings → LADO adds two cards under the mode card. "Checks" has one muted line under its heading (LADO runs the commands in each run's worktree at the pull request's head, outside any agent sandbox, so the desktop app asks to confirm a change), then the commands as editable rows under quiet column labels, a name and the command in mono, each with a remove icon and the daemon's problem with that row right under it; a quiet "Add command" (disabled at 10, with a muted line saying so) and "Save commands" as the card's primary action, enabled only when something changed; a blank row is not sent. Saving ends in the desktop app's native confirmation, and a cancel keeps the edits. "Time limit" (the shared select: 5, 10, 15, 30, 60, 90 or 120 minutes) saves at once without a confirmation. "Branch protection" has the clock time of the oldest read and a quiet "Check again" at its heading, then one row per repository, `<repo> · <branch>` in mono: a ready dot and "Protected", or a caution dot and "Not protected" with one muted line naming what the rules lack, "Could not check" with the read error, or for GitLab "Not protected" with "GitLab: LADO only detects". While a GitHub branch is not protected or could not be read, one muted line under the card names the ruleset to add in GitHub. Settings → Rules' protected card lists the four gates of a pull request (Integration approval required, No direct writes to the base branch, Tests must pass, Protected paths) with their descriptions; the first three say muted "Always on", and Protected paths shows its count ("9 paths") and a quiet "Edit" instead. Edit opens a settings-style dialog: one path or pattern per line in a mono textarea with the count, one muted line on the syntax, every line LADO would refuse listed under it by line number, and "Save paths", which ends in the desktop app's native confirmation; a cancel keeps the edits. | The check commands run outside the agent sandbox, so changing them is a decision the person confirms at the desktop, while the time limit only bounds them and saves like any preference. Editing the list in place with one save keeps its order and the whole list in view, and the confirmation names what changes. Protection is a fact LADO reads from the host, so the card states it per branch with the semantic dot and says what to set where it falls short; GitLab stays detection only. A change of the protected paths sends approved tasks back to review, so it gets its own dialog, and naming a refused line before anything is sent saves a refused confirmation. |
| 2026-10-28 | LADO fork: review fixes to the step 8 screens (#15). Validating takes its own status color, `--color-status-validating` (§5), on the task card, the task view, the session line and the run panel, where a waiting verification row's dot takes it too; each verification row also names its outcome for screen readers ("Check commands, failed"), so the dot is not the only sign. The run panel shows the state and reason the daemon sends with the run instead of working them out again. What a branch's rules lack reads in the app's words wherever it shows (run panel, protection card, the desktop app's confirmation), and a rule that takes lado/integration from one app only adds one muted line saying to set the check's source to "Any source". A command's "Output" toggle appears once the command ended. An approved head whose status could not be posted adds a quiet "Post status again" under the status error, in the run panel and in the task view. After a merge went through, "Merge" stays off and reads "Merged; waiting for the PR to update" until the PR shows it merged. Saving the protected paths first lists the approved tasks the change sends back to review, in the same dialog as other rule changes, then the desktop app asks. The desktop app's check command confirmation shows each command whole, as it runs; it refuses a command with a control or direction character before asking. From the lab check: a task whose pull request LADO verifies or integrates (Validating, Integration pending, Integrating) leaves the lanes like a running one, since its session card carries it; a check command save refused because the list changed shows the current list under the message; a merged or closed PR shows no status error; the any-source guide sits on its own line under the missing parts. |
| 2026-10-29 | LADO fork: plan workers (#27). A task card's status line reads "Waiting for a plan worker" with the idle dot while the request waits for a plan worker slot or memory, why on the muted second line, and "Plan worker writing" with the working dot while the designer drafts, the critic reviews, the designer answers the review or fixes the pinned plan's problems, the step on the second line ("Reviewing the draft"); a quiet "Open plan worker" at that line's trailing edge, "Open critic" while the critic reviews, opens the session that works now. A failed request on a task without a plan reads "Plan request failed" with the needs-you dot and why on the second line. In the task view the Plan tab names the same state with its dot and reason, then "Open plan worker" and "Open critic" as controls beside the status region; a failed request reads "The plan request failed: <reason>" in the error color with the daemon's words on hover, and Request a plan or Request changes starts a new one. A request made before plan workers keeps "Waiting for the orchestrator's plan…". A plan's facts add "Changes" (the change kinds it declares), and after its test commands a "Plan review" section: one muted metrics line ("Design 21 min · 1.2M tokens / Review 15 min · 600K tokens · P1 1 · major 1 · minor 1 → addressed 1 · not addressed 1 · $2.00"), then "Review skipped: a small plan without risky changes" muted, "The review failed, also on its second try" in the caution color with the reason on hover, or the findings, P1 first, each one row with its id in mono, its severity, its title and the plan's answer (Addressed, Not addressed, No answer), Not addressed in the caution color for a P1 or major finding. Settings → Rules adds a "Planning" card with Plan designer and Plan critic: each says muted "Always used" where the switch would be, has no strength line, and its menu holds Edit and History; their editor leaves out Category and Conflicts with. A rule's history adds a quiet "Restore this version…" under an older version of a rule that is neither protected nor archived; it opens the editor with that version's text and one muted line saying so. Settings → Runs adds a "Plan workers" card: "Concurrent plan requests" (the shared select, 1–8) with one muted line, "Skip the review of small plans" (a switch with one muted line), "Affected paths of a small plan" (the shared select, Up to 1–20) and "Changes by path" with one muted line and a quiet Edit, both disabled while the skip is off; Edit opens a settings-style dialog with one mono textarea per change kind, the lines LADO would refuse named under each, and Save. | Writing a plan is agent work LADO starts on its own, so it takes the working color, and the needs-you color only once it failed; waiting for a slot or memory is LADO's to handle, a muted line. Linking the session that works now lets the developer watch it without a second status chip. The review is evidence for the approval, so it sits in the plan being approved, and only what the developer must weigh (a failed review, a serious finding the plan did not take) takes the caution color. The role instructions always apply, so they say so instead of a switch, like protected rules; restoring a version through the editor keeps one save path, with its dry run. The skip criteria are reversible preferences, so they save at once like the run settings, and the patterns get a dialog because they are lists. |
| 2026-10-29 | LADO fork: parallel parts (#32). The plan view adds a "Parts" block under the steps: a muted note, then each phase as a small muted heading ("Phase 1 · at once" when it holds more than one part) over one shared list (dividers, one quiet edge) with a row per part (mono id, title, its step numbers, "After a, b" when it depends on others, its paths in mono muted), and an "Integration" heading with what the integration worker does. A large plan without parts gets one caution-colored line instead, never a blocking state. The task view, while a task runs parts, shows the same phases with each part's dot (idle waiting, working while it runs, merges or resolves a conflict, merged purple, needs-you only when it failed), state, attempt after the first, quiet "Session" and "Merge worker" links, why it waits on a muted second line and the commits it started from and was merged at in mono; the integration branch and its head sit at the heading's trailing edge. The card's second line reads "Parts 2/4" while the task runs, and the card stays in the Queued lane until the integration worker's session card takes over, since a parts run has no session card of its own. Settings → Runs renames the caps "Concurrent tasks" and adds "Concurrent workers" (1–12), "Wait while the disk is low" and "Free disk space"; Project settings → LADO adds an "Overlapping work" card with the overlap switch and the ignore list edited in the shared settings dialog. | Parts are one more fact of a running task, not a new board lane; the phases explain order without competing with the run's single status line, and only a failed part needs the human. |
| 2026-11-01 | Add Project: Local/Cloud is a first step of two tiles, and the sources are a 2×2 grid of the same borderless tiles | Cloud sat in the same list as local sources, mixing "where agents run" with "where the code comes from"; tiles in both steps keep the flow consistent with Home. |
| 2026-11-02 | LADO fork: Settings › General › Claude in Chrome (#40). The section sits right after the LADO Background group as one shared settings card titled "Claude in Chrome", with one muted line under the heading (a change applies to sessions that start afterwards; a running chat picks it up after /clear), then two rows with the shared shadcn `Switch`: "Chat sessions" and "LADO workers", each with one muted hint naming what it lets agents do in the signed-in Chrome. Each switch shows only the value the daemon holds, so a cancelled confirmation never flips it; both are disabled while a change is saved, and a failure shows under the changed row as a `role="alert"` line in the error color. Turning either on goes through the desktop app's native confirmation; turning off does not. The section renders nothing while the setting loads or cannot be read. | It is one daemon-wide pair of booleans, so the existing settings card and switch rows fit without a new pattern; the confirmation stays native because enabling lets agents act in the developer's real browser. |
| 2026-11-04 | One `Button` for every action, `Pressable` for rows/cards/tabs; ghost buttons use the growing hover pill; no press scale anywhere | The person disliked the tap-scale and found ~280 raw buttons and ~200 variant-restyling overrides; the sidebar's hover pill is the ghost interaction they want everywhere. |
| 2026-11-05 | Every settled chat turn opens with "Worked for <time>": the fold, with a chevron, when the turn has steps; plain text when it went straight to its answer. The time never repeats on the action row. As a turn settles nothing in view jumps: "Worked for" fades into the row reserved under the prompt, the reply slides up into the room its steps left, and the live row fades where it was | The person wanted the time on every reply, and the time moved between the top of some turns and the action row of others; the settle handover dipped the whole chat and glided it back. |
| 2026-11-06 | LADO fork: a third LADO lane, Plan review, between Plan and Queued (#30). It keeps the lane shape of the other two: the idle dot, the name, the count and one muted empty line ("Tasks wait here from the plan request until you approve the plan."). Plan now holds the drafts only: a Draft with no plan requested, a Draft whose plan request failed, and an issue closed before any run, still newest first with closed issues last. Plan review holds a Draft whose plan is on its way (Plan requested, Waiting for a plan worker, Plan worker writing), Planned (ready for review, a plan with problems, being fixed), Rules need review or Needs approval again, Blocked and Failed; the cards that read Plan ready for review come first, then the oldest plan request (else the oldest task). Queued is unchanged. A card's status line, second line and dot do not change. This replaces the lane each task sat in under the 2026-10-20, 2026-10-22 and 2026-10-23 rows. | Plan mixed new drafts with plans waiting for the human, so a plan to approve was easy to miss among drafts. Putting everything from the plan request to the approval in one lane shows what waits for review, and the approvals first, since those are what the human acts on now. A plan being rewritten keeps its lane, so cards move only when a plan is requested, approved, or a run comes back. |
| 2026-11-08 | Sidebar updates are one 36px filled row above the footer (no outline or shadow): what is happening ("Update available", "Downloading update", "Ready to install", "Update failed") ending in the update icon, an arrow in a brand-blue circle. The whole row is the button that does the next thing (download, restart, retry), and hovering it steps the fill up a shade instantly (no fade, no growing pill inside an already filled strip); a download in progress is not pressable. Once a download starts the same circle fills with its progress, and when ready it is a solid brand-blue disc with the restart arrow cut out (never a circular icon inside a ring); a failed update is the same disc in the destructive red. No dismiss control and no separate button. "Update available" is plain text with the version (one "v", nightlies cut to their base) beside it in small dimmed text, and no hover card; and release notes live in Settings → Updates and the restart dialog. A failure's reason is in the row's tooltip. Downloads never show a percentage. Failing update checks never reach the sidebar; only a failed download or install does | The team found the orange "Update check failed" card loud for something nobody can act on, the grey "Restart to update" slab read as disabled, the percentage was noise, and the footer stacked up to five rows. An icon whose circle becomes the progress keeps one shape from Update to Restart. |
| 2026-11-10 | LADO fork: production log watch (#87). Project settings → LADO adds a "Production log watch" settings card: the shared `Switch` to turn it on, the repository select, then one note on the input fill with a caution-colored shield icon that the connection is root access to the server so LADO only reads, then the Sources heading with a quiet "Import from .gitlab-ci.yml" and "Add source" at its trailing edge; each source is a settings row (display name, `tcp://host:port`, TLS and Pause switches, its state in muted text) with its targets under it, and a source without TLS gets its own caution-colored line that the API is unauthenticated and the logs are plain text. The import opens the shared dialog with one checklist per file; "Add" only fills unsaved sources and the card's Save stays the only write. A task the log watch created keeps the task card's shape with its edge in `--color-status-exited` and one mark in that color ("운영 오류 · n회" with a small alert icon) while it is open (not completed, cancelled or closed unmerged, issue not closed); the task view leads with the incident in a block with the same edge: service, exception, first and last time, "m of n instances" with each instance, and an outline "Ignore this error". | The developer asked for the red edge (issue #87); the exited status color is the existing failure token, so no new color enters, and only an open card carries it so a finished one does not keep shouting. The read-only warning sits above the sources because the risk is the connection itself, not one field. |
| 2026-11-10 | The board's archive is a searchable modal of session cards in the Cmd+K surface, opened from a quiet Archive button under the lanes | The inline archive could not be searched and crowded the board. Compact palette-style rows were tried and rejected: the person wants the archived cards themselves, only inside the modal. |
| 2026-11-13 | The archive's entry points (board button, sidebar project menu, Cmd+K) are labelled Archived sessions, not Archive | A bare Archive beside a project's other actions read as the verb, archiving the whole project. A noun names the place; Archive stays the verb for one session. |
| 2026-11-18 | The sidebar update row carries no brand blue. Available and downloading keep the arrow in a ring, drawn in the foreground colour, with the ring as download progress. When a build is ready the row reads "Update ready" and ends in a small "Restart" label on the `primary` button surface; a failed update ends in "Retry" on the `secondary` surface, with the icon in the destructive red. The whole row is the button. The status can wrap to keep the full text visible alongside the action. Supersedes the brand-blue ring and discs of 2026-11-08 | The solid brand-blue Ready disc read as off-brand next to the neutral shell, and an icon alone did not say that pressing restarts the app. |
| 2026-11-18 | Looping animations animate only `transform` or `opacity`; working sidebar titles sweep a masked copy of the title with `transform` | The old `background-position` sweep repainted every working row each frame and delayed typing while replies streamed (ADEMark A8 median 50.1 to 35.4 ms). |
| 2026-11-19 | Sidebar activity carries colour: the working spinner is blue, the working title sweep is tinted blue at low strength, the unread dot stays filled grey, and a collapsed project keeps its icon with the orchestrator button's corner dot for working and unopened finished turns (the red attention alert still replaces it) | Working and finished turns were both grey, so a long list had to be read row by row; the board already used the working blue. A green unread dot was tried and dropped: it competed with ready-to-merge green and made every changed row loud. Swapping a project's avatar for a spinner or dot hid which project it was; the corner dot already means "new reply" on the orchestrator button. |
| 2026-11-22 | Filled buttons keep `--radius-md` corners (in step with the window radius) and use an edge 13% darker than the fill, a 12% top highlight, an 8% bottom shade and a 1% outer shadow; selected tab pills share the bevel. The Orchestrate accent is one mid-tone blue, `#338ad3`, with white text in dark and light. Small text in the accent (links, inline code, skill tokens, file-status letters) uses `--color-brand-logo-text` (`#66a4de` dark, `#2f6da4` light). Supersedes the pastel `#79b0dc` dark and navy `#304c83` light accents | Tuned in the button lab across all themes. One accent in both modes reads as one brand; the fill is too dark for small text, so text gets its own shade that clears 4.5:1. |
| 2026-11-24 | LADO fork: Settings › Mobile › Phone approval (ADR 0014). It follows the paired devices as two shared settings cards. The first, "Phone approval", has one muted note under the heading (approve plans and integrations with a phone passkey over the tailnet; SQL, rules and settings stay in the app), a row with the shared `Switch` whose muted line says Off, On at the address, not serving, or Linux only, and, while on, an "Enroll a phone" row with a secondary button. An open enrollment adds a row with the address as a QR (`QrCanvas`, no logo, the address only) and as selectable mono text, the closing time, an `Input` for the phone's code and a primary Enroll button; errors use the shared error line (`role="alert"`). The second card lists the enrolled passkeys like the paired devices: a `KeyRound` glyph, the device hint as label, the fingerprint, login and times as muted lines, a clone warning in the error color, and a ghost icon button to revoke. | Approving on the phone belongs where phones are paired; the card reuses the settings row, switch, QR and list patterns instead of a new surface, and the native dialogs in main carry every fact that is signed. |
| 2026-11-24 | A workspace file the chat can open, and a file @-mentioned in a sent message, shows its Files-tree icon (Pierre Trees' complete set, in the tree's colours) on a faint wash of the accent (`--color-chat-file-bg`) with a pale shade of the accent as text (`--color-chat-file-text`), both mixed from the theme's accent so a named theme recolours them, and 2px of margin on each side. Code names and paths not in the workspace keep the plain inline-code chip, and hover stays as before | Every path, function name and missing file looked like the same blue chip, so nothing showed what opens. Reusing the tree's icons makes a file look the same in chat and in Files |
| 2026-11-26 | LADO fork: the sidebar session row's status slot follows live agent activity — a spinner while working, `CircleAlert` while waiting on a person, `CircleCheck` in the board-section tone once the turn ends — and the glyph replaces the dot (§5, `getSessionStatusGlyphView`). | The pulsing dot read as idle gray at its faded phase, and a PR tone hid a session waiting on a person. The rule matches the mux tmux manager the user also runs. |
| 2026-11-27 | LADO fork: the sidebar status slot uses mux's own emoji — ⏳ working, ❗ waiting on a person, ✅ turn finished (✅ no longer carries the PR tone) — and the row age takes mux's state colour (working cyan, waiting red). The one sanctioned emoji in the working UI. | The Lucide version still did not read like mux, which the user scans all day; matching it exactly beats a house style here. |
| 2026-12-01 | LADO fork: issue numbers on sidebar session rows (#52). A session row bound to an issue shows the issue number `#N` at the very start of its title, as plain text in the same span and the same text color, not a badge: `#51 <issue title>` for a worker, for GitHub, GitLab and self-managed GitLab issue refs alike (a part worker reads `#52 [ui] …`). Plan and critic rows move the number in front of the role word (`#51 계획 …`, `#18 검수 …`); critic sessions carry no issue ref, so their number comes from the title. A title that already starts with that number keeps it once, and rows without an issue (the orchestrator button, scratchpad rows, hand-made sessions) do not change. The row's Open and Rename accessible names use the same title, while the stored name and the rename field keep the title without the number (`sessionRowTitle`). | The user finds work by issue number, so the number leads the row. Deriving it on screen from the issue ref instead of rewriting the stored name numbers sessions that are already running and keeps a rename from saving the number. Plain text in the title span keeps the row's single line, and truncation cuts the end of the title, so the number stays visible. |
| 2026-12-02 | LADO fork: a waiting relay on the worker's board card (#66). When the orchestrator's instruction to a running worker waits for the developer's Send, that worker's card adds one mark on its LADO line, after the line's text and before the SQL and cost marks: the needs-you dot and «지시 확인 대기» in the needs-you color, with the count in tabular figures when more than one waits. The mark is a quiet button whose accessible name and hover say how many wait and that a click sends or rejects; a click opens the task view on its «지시 전달» tab with the confirmation of the relay whose deadline comes first, on the relay's project board, and does not open the session. The mark goes when the relay is sent, rejected, fails or reaches its deadline; another worker's relay shows on that worker's card only. | A running task has no lane card and the relay's notification shows once, so the card of the worker the instruction goes to is where the developer finds it again. Sending or rejecting is the developer's turn, so it takes the needs-you color like Integration pending on the same line, in words because a glyph alone would not say what waits. The earliest deadline is the one about to be lost. |
