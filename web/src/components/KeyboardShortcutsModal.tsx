import { useState } from "react";
import { Dialog } from "./shared";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";

type PageShortcutTab = "mine" | "trade" | "news" | "tasks" | "chat";

const WORKSPACE_TABS: readonly { id: PageShortcutTab; label: string }[] = [
  { id: "mine", label: "Mine" },
  { id: "trade", label: "Trade" },
  { id: "news", label: "News" },
  { id: "tasks", label: "Tasks" },
  { id: "chat", label: "Chat" },
];

const GLOBAL_SHORTCUTS: readonly { label: string; keys: readonly string[] }[] =
  [
    { label: "Quick jump", keys: ["⌘/Ctrl", "K"] },
    { label: "Open shortcuts", keys: ["?"] },
    { label: "Open Settings", keys: [","] },
    { label: "Toggle notifications", keys: ["Shift", "N"] },
    { label: "Refresh view", keys: ["R"] },
    { label: "Go to Dashboard", keys: ["G", "D"] },
    { label: "Go to Mine", keys: ["G", "M"] },
    { label: "Go to Trade", keys: ["G", "T"] },
    { label: "Go to Tasks", keys: ["G", "K"] },
    { label: "Go to News", keys: ["G", "N"] },
    { label: "Go to Chat", keys: ["G", "C"] },
    { label: "Go to Wallets", keys: ["G", "W"] },
    { label: "Close dialog or popover", keys: ["Esc"] },
  ];

const WORKSPACE_SHORTCUTS: Record<
  PageShortcutTab,
  readonly { label: string; keys: readonly string[] }[]
> = {
  mine: [
    { label: "Mine / Assets / Portfolio / Stake / Strategies", keys: ["1–5"] },
    { label: "Switch curve preset (1–5)", keys: ["Shift", "1–5"] },
    { label: "Focus Mine composer", keys: ["M"] },
    { label: "Submit Mine entry", keys: ["Shift", "M"] },
    { label: "Load Smart Money skew", keys: ["Shift", "S"] },
    { label: "Reveal / open Claims", keys: ["R"] },
    { label: "Open Claims", keys: ["C"] },
    { label: "Flip layout", keys: ["F"] },
    { label: "Expand / collapse chart", keys: ["S"] },
    { label: "Focus search filter", keys: ["/"] },
  ],
  trade: [
    { label: "Focus market search", keys: ["/"] },
    { label: "Flip layout", keys: ["F"] },
    { label: "Refresh market", keys: ["R"] },
    { label: "Select Buy side", keys: ["B"] },
    { label: "Select Sell side", keys: ["S"] },
    { label: "Toggle Price / MCap (Solana)", keys: ["M"] },
    { label: "Switch chart interval", keys: ["1–6"] },
    { label: "Close dialog or popover", keys: ["Esc"] },
  ],
  news: [
    { label: "Focus news search", keys: ["/"] },
    { label: "Flip layout", keys: ["F"] },
    { label: "Refresh feed", keys: ["R"] },
  ],
  tasks: [
    { label: "Focus filter", keys: ["/"] },
    { label: "Refresh tasks", keys: ["R"] },
  ],
  chat: [{ label: "Focus composer", keys: ["/"] }],
};

function defaultTabForSection(section: string): PageShortcutTab {
  if (
    section === "mine" ||
    section === "trade" ||
    section === "news" ||
    section === "tasks" ||
    section === "chat"
  ) {
    return section;
  }
  if (section === "agents") return "chat";
  return "mine";
}

function KeyCombo({ keys }: { keys: readonly string[] }) {
  return (
    <span className="shortcuts-kbd-group">
      {keys.map((k, idx) => (
        <span key={`${k}-${idx}`} className="shortcuts-kbd-part">
          {idx > 0 && <span className="shortcuts-kbd-sep">+</span>}
          <kbd>{k}</kbd>
        </span>
      ))}
    </span>
  );
}

export function KeyboardShortcutsContent({
  embedded = false,
}: {
  embedded?: boolean;
} = {}) {
  const { preferences, update, t } = useUI();
  const { section } = useWorkspace();
  const [activeTab, setActiveTab] = useState<PageShortcutTab>(() =>
    defaultTabForSection(section),
  );

  const globalEnabled = preferences.shortcuts.global;
  const pageEnabled = preferences.shortcuts[activeTab];

  return (
    <div
      className={`shortcuts-modal-body${embedded ? " is-embedded" : ""}`}
      data-testid="keyboard-shortcuts-content"
    >
      <section className="shortcuts-modal-section">
        <div className="shortcuts-modal-head">
          <strong>{t("Global")}</strong>
          <button
            type="button"
            className="appearance-switch-btn"
            role="switch"
            aria-checked={globalEnabled}
            onClick={() =>
              update({
                shortcuts: {
                  ...preferences.shortcuts,
                  global: !globalEnabled,
                },
              })
            }
          >
            <span>{globalEnabled ? t("Enabled") : t("Disabled")}</span>
            <span
              className={`appearance-switch-track${globalEnabled ? " is-on" : ""}`}
              aria-hidden="true"
            />
          </button>
        </div>
        <dl
          className={`shortcuts-modal-list${globalEnabled ? "" : " is-muted"}`}
        >
          {GLOBAL_SHORTCUTS.map((item) => (
            <div key={item.label} className="shortcuts-modal-row">
              <dt>{t(item.label)}</dt>
              <dd>
                <KeyCombo keys={item.keys} />
              </dd>
            </div>
          ))}
        </dl>
      </section>

      <section className="shortcuts-modal-section">
        <div className="shortcuts-modal-head">
          <div
            className="segmented-control appearance-segmented shortcuts-modal-tabs"
            role="tablist"
            aria-label={t("Workspace")}
          >
            {WORKSPACE_TABS.map((tabItem) => (
              <button
                key={tabItem.id}
                type="button"
                role="tab"
                aria-selected={activeTab === tabItem.id}
                onClick={() => setActiveTab(tabItem.id)}
              >
                {t(tabItem.label)}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="appearance-switch-btn"
            role="switch"
            aria-checked={pageEnabled}
            onClick={() =>
              update({
                shortcuts: {
                  ...preferences.shortcuts,
                  [activeTab]: !pageEnabled,
                },
              })
            }
          >
            <span>{pageEnabled ? t("Enabled") : t("Disabled")}</span>
            <span
              className={`appearance-switch-track${pageEnabled ? " is-on" : ""}`}
              aria-hidden="true"
            />
          </button>
        </div>
        <dl className={`shortcuts-modal-list${pageEnabled ? "" : " is-muted"}`}>
          {WORKSPACE_SHORTCUTS[activeTab].map((item) => (
            <div key={item.label} className="shortcuts-modal-row">
              <dt>{t(item.label)}</dt>
              <dd>
                <KeyCombo keys={item.keys} />
              </dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}

export function KeyboardShortcutsModal() {
  const { t } = useUI();
  const { setShortcutsOpen } = useWorkspace();

  return (
    <Dialog
      title={t("Keyboard shortcuts")}
      className="shortcuts-modal"
      onClose={() => setShortcutsOpen(false)}
    >
      <KeyboardShortcutsContent />
    </Dialog>
  );
}
