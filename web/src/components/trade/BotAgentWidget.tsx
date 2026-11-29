import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import { Pause, Play, Plus, Trash2 } from "../../icons";
import type { LabScript } from "../../quantlab-desk";
import { venueDisplayName, type Interval } from "../../market-data";
import type { TradeAccountOption, TradeBot } from "../../trade-engine";

export function BotAgentWidget({
  venue,
  symbol,
  interval,
  scripts,
  bots,
  accounts = [],
  agentProfiles = [],
  busy = false,
  compactComposer = false,
  onCreateBot,
  onBotAction,
  onDeleteBot,
  onOpenBotComposer,
}: {
  venue: string;
  symbol: string;
  interval: Interval;
  scripts: LabScript[];
  bots: TradeBot[];
  accounts?: TradeAccountOption[];
  agentProfiles?: { id: string; name: string }[];
  busy?: boolean;
  compactComposer?: boolean;
  onCreateBot?: (req: {
    name: string;
    kind: "fasedscript" | "ai_agent";
    accountId: string;
    venue: string;
    symbol: string;
    interval: string;
    scriptId?: string;
    agentId?: string;
    maxNotionalUsd: number;
  }) => void;
  onBotAction?: (id: string, action: "start" | "pause" | "stop") => void;
  onDeleteBot?: (id: string) => void;
  onOpenBotComposer?: () => void;
}) {
  const { t } = useUI();
  const [kind, setKind] = useState<"fasedscript" | "ai_agent">("fasedscript");
  const [name, setName] = useState(`${symbol} Bot`);
  const nameDirtyRef = useRef(false);
  const [accountId, setAccountId] = useState("paper");
  const [scriptId, setScriptId] = useState(scripts[0]?.id ?? "");
  const [agentId, setAgentId] = useState(agentProfiles[0]?.id ?? "");
  const [maxUsd, setMaxUsd] = useState("250");

  useEffect(() => {
    if (!nameDirtyRef.current) {
      setName(`${symbol} Bot`);
    }
  }, [symbol]);

  useEffect(() => {
    if (!scriptId && scripts.length > 0) {
      setScriptId(scripts[0].id);
    }
  }, [scripts, scriptId]);

  useEffect(() => {
    if (!agentId && agentProfiles.length > 0) {
      setAgentId(agentProfiles[0].id);
    }
  }, [agentProfiles, agentId]);

  const accountOptions: TradeAccountOption[] =
    accounts.length > 0
      ? accounts
      : [
          {
            id: "paper",
            label: "Paper",
            kind: "paper",
            executionMode: "paper",
          },
        ];

  function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!onCreateBot) return;
    onCreateBot({
      name: name.trim() || `${symbol} Bot`,
      kind,
      accountId,
      venue,
      symbol,
      interval,
      scriptId: kind === "fasedscript" ? scriptId || scripts[0]?.id : undefined,
      agentId:
        kind === "ai_agent" ? agentId || agentProfiles[0]?.id : undefined,
      maxNotionalUsd: Number(maxUsd) > 0 ? Number(maxUsd) : 250,
    });
    nameDirtyRef.current = false;
  }

  if (compactComposer) {
    return (
      <form className="trd-composer-form" onSubmit={submit}>
        <div className="trd-composer-body">
          <div className="wt-seg-bar" role="group" aria-label={t("Kind")}>
            <button
              type="button"
              className={kind === "fasedscript" ? "is-selected" : ""}
              aria-pressed={kind === "fasedscript"}
              onClick={() => setKind("fasedscript")}
            >
              {t("Strategy")}
            </button>
            <button
              type="button"
              className={kind === "ai_agent" ? "is-selected" : ""}
              aria-pressed={kind === "ai_agent"}
              onClick={() => setKind("ai_agent")}
            >
              {t("AI")}
            </button>
          </div>

          <div className="wt-field">
            <span>{t("Account")}</span>
            <div
              className="wt-chip-group"
              role="group"
              aria-label={t("Account")}
            >
              {accountOptions.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  className={`trade-mini-btn ${accountId === a.id ? "is-selected" : ""}`}
                  onClick={() => setAccountId(a.id)}
                >
                  {a.id === "paper" ? t("Paper") : a.label}
                </button>
              ))}
            </div>
          </div>

          <div className="wt-inline-fields">
            <label>
              <span>{t("Name")}</span>
              <input
                aria-label={t("Name")}
                value={name}
                onChange={(e) => {
                  nameDirtyRef.current = true;
                  setName(e.target.value);
                }}
              />
            </label>

            {kind === "fasedscript" ? (
              <div className="wt-field">
                <span>{t("Strategy")}</span>
                <div
                  className="wt-chip-group"
                  role="group"
                  aria-label={t("Strategy")}
                >
                  {scripts.map((s) => (
                    <button
                      key={s.id}
                      type="button"
                      className={`trade-mini-btn ${(scriptId || scripts[0]?.id) === s.id ? "is-selected" : ""}`}
                      onClick={() => setScriptId(s.id)}
                    >
                      {s.name}
                    </button>
                  ))}
                  {scripts.length === 0 && (
                    <span className="subtle">{t("None")}</span>
                  )}
                </div>
              </div>
            ) : (
              <div className="wt-field">
                <span>{t("Agent")}</span>
                <div
                  className="wt-chip-group"
                  role="group"
                  aria-label={t("Agent")}
                >
                  {agentProfiles.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      className={`trade-mini-btn ${(agentId || agentProfiles[0]?.id) === p.id ? "is-selected" : ""}`}
                      onClick={() => setAgentId(p.id)}
                    >
                      {p.name}
                    </button>
                  ))}
                  {agentProfiles.length === 0 && (
                    <span className="subtle">{t("None")}</span>
                  )}
                </div>
              </div>
            )}

            <label>
              <span>{t("Max order")}</span>
              <input
                aria-label={t("Max order")}
                type="number"
                min="1"
                value={maxUsd}
                onChange={(e) => setMaxUsd(e.target.value)}
              />
            </label>
          </div>
        </div>

        <div className="trd-composer-foot">
          <button type="submit" className="wt-btn-rose" disabled={busy}>
            {`${t("Create bot")} · ${symbol}`}
          </button>
        </div>
      </form>
    );
  }

  return (
    <div className="trade-bots-widget">
      <div className="trade-desk-head">
        <span className="subtle mono">
          {venueDisplayName(venue)} · {symbol} · {interval}
        </span>
        {onOpenBotComposer && (
          <button
            type="button"
            className="trade-mini-btn"
            onClick={onOpenBotComposer}
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("New bot")}</span>
          </button>
        )}
      </div>

      <div className="wt-hairline-table">
        {bots.map((b) => (
          <div className="wt-hairline-row" key={b.id}>
            <div>
              <strong>{b.name}</strong>
              <small className="subtle mono">
                {` · ${b.symbol} · ${b.interval} · ${t(b.status === "running" ? "Running" : b.status === "paused" ? "Paused" : "Stopped")}`}
                {b.lastSignal ? ` · ${b.lastSignal}` : ""}
              </small>
            </div>
            <div className="trade-desk-actions">
              {b.status !== "running" ? (
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Start")}
                  title={t("Start")}
                  disabled={busy}
                  onClick={() => onBotAction?.(b.id, "start")}
                >
                  <Play size={13} aria-hidden="true" />
                </button>
              ) : (
                <button
                  type="button"
                  className="icon-button"
                  aria-label={t("Pause")}
                  title={t("Pause")}
                  disabled={busy}
                  onClick={() => onBotAction?.(b.id, "pause")}
                >
                  <Pause size={13} aria-hidden="true" />
                </button>
              )}
              <button
                type="button"
                className="icon-button"
                aria-label={t("Remove")}
                title={t("Remove")}
                disabled={busy}
                onClick={() => onDeleteBot?.(b.id)}
              >
                <Trash2 size={13} aria-hidden="true" />
              </button>
            </div>
          </div>
        ))}
        {bots.length === 0 && (
          <p className="subtle">{t("No trading bots yet")}</p>
        )}
      </div>
    </div>
  );
}
