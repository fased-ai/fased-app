# Shared Fased design language

Fased uses WEN's **Muted Pro** design language (`web/src/vendor/wen-design/style.css`, `web/src/primitives.css`, `web/src/shell.css`) synced directly from WEN's terminal theme (`retail-theme.css`), with full Dark and Light mode parity and WCAG 2.1 AA contrast checked in CI (`core-a11y.spec.ts`).

| Element       | Dark Mode (`:root.wt`)                                                                                                                   | Light Mode (`:root.wt[data-theme="light"]`)                                                                      |
| ------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| Surface       | Obsidian canvas `#0A0C10`, panel `#0F1218`, raised `#161A22`, hover/selected `#1D222C`, hairline `rgba(255, 255, 255, 0.06)`             | Canvas `#F3F4F7`, panel `#FFFFFF`, raised `#F1F3F6`, hover/selected `#E6E9EE`, hairline `rgba(16, 24, 40, 0.08)` |
| Text          | Primary `#E6E9F0`, secondary `#BEC5D2`, muted `#868FA2`, dim `#5D6678`, CTA ink `#0A0C10` (`#FFFFFF` on `#mine`)                         | Primary `#121722`, secondary `#343D4B`, muted `#505A6B`, dim `#5F697A`, CTA ink `#FFFFFF`                        |
| Brand Mark    | Fased visor mark Mint→Cyan `#12E7C5 → #12CFFF` (`fased-logo.svg`, desktop/web icons)                                                     | Fased visor mark Teal→Sky `#0D9488 → #0284C7` (`fased-logo-light.svg`)                                           |
| Primary CTA   | Non-`#mine` White `#F1F5F9` / Ink `#0A0C10` (`hover: #E2E8F0`, `--shell-primary`); `#mine` WEN Rose `#E5476A` / AA `#D4365A` (`#FFFFFF`) | Non-`#mine` Ink `#0F172A` / White `#FFFFFF` (`hover: #1E293B`, `--shell-primary`); `#mine` WEN Rose `#C92A4B`    |
| Accent        | WEN Rose `#E5476A` (`--wt-coral`) for `#mine` & active underlines; neutral secondary `--wt-violet: var(--wt-text-2)`                     | Rose accent `#C92A4B` (`--wt-coral`), hover `#B4203F`                                                            |
| Status        | Range/status dots & bars (`#E0566F`, `#D98466`, `#6F7889`, `#2FB88C`, `#33A9B8`, `#D4A24C`) without highlighter card rings               | High-contrast semantic tones (`#C83E58`, `#B8603C`, `#5B6475`, `#178663`, `#1B7989`, `#A6731E`)                  |
| Layout        | Single `56px` borderless top bar (`Fased`, `Mine`, `Trade`, `Tasks`, `News`, `Chat`), zero left rail, zero desktop `More` menu           | Full-width `100dvh` 3-pane borderless workspaces (`border: 0`), mobile menu only `<= 768px`                      |
| Numbers       | `tabular-nums`, compact precision with full raw precision in hover `title`, explicit units/venues                                        | Same numeric formatting and subtle focus-visible rings                                                           |
| Accessibility | Visible keyboard focus rings, icon buttons with explicit `aria-label` + `title`, zero sole-color status cues                             | Audited Dark & Light in `web/tests/core-a11y.spec.ts`                                                            |

## Navigation and UI discipline

The single `56px` top navigation bar organizes **Dashboard (`#overview` via brand logo)**, **Mine (`#mine`)**, **Trade (`#trade`)**, **Tasks (`#tasks`)**, **News (`#news`)**, and **Chat (`#chat`)**, with icon-only right tools for **Wallets (`#wallets`)**, notifications, theme toggle, **Settings** gear opening `<SettingsModal>`, connection status icon, and sign out. All settings live strictly inside `<SettingsModal>`. Legacy highlighter washes, box-in-box borders, form walls, and redundant navigation rails are replaced by neutral luminance steps, compact `28×28px` icon buttons, and on-demand modal dialogs (`AGENTS.md`).

## WEN Mining Alignment

The `#mine` terminal mirrors WEN's 3-pane `100dvh` mining workspace (`Mine`, `Assets`, `Stake`, `Portfolio`, `Strategies`) backed by isolated Go Custody V2 `RoleMining` signing (Devnet active; Mainnet strictly gated until official Mainnet program IDs and verified BPF ELF hashes are published and explicitly enabled by the owner).
