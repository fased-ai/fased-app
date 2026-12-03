import type {
  NotificationSeverity,
  TriggerActionType,
  TriggerComparator,
  TriggerIndicator,
  TriggerKind,
} from "../../automation";
import type { ChartDrawing } from "../../market-data";
import type { LabScript } from "../../quantlab-desk";
import { Dialog } from "../shared";

export interface TriggerEditorModalProps {
  t: (key: string) => string;
  editingId: string;
  busy: boolean;
  name: string;
  setName: (value: string) => void;
  kind: TriggerKind;
  setKind: (value: TriggerKind) => void;
  actionType: TriggerActionType;
  setActionType: (value: TriggerActionType) => void;
  deskMode: "shadow" | "paper";
  setDeskMode: (value: "shadow" | "paper") => void;
  scriptId: string;
  setScriptId: (value: string) => void;
  labScripts: LabScript[];
  venue: string;
  setVenue: (value: string) => void;
  symbol: string;
  setSymbol: (value: string) => void;
  interval: string;
  setInterval: (value: string) => void;
  cooldown: string;
  setCooldown: (value: string) => void;
  indicator: TriggerIndicator;
  setIndicator: (value: TriggerIndicator) => void;
  comparator: TriggerComparator;
  setComparator: (value: TriggerComparator) => void;
  drawingId: string;
  setDrawingId: (value: string) => void;
  drawings: ChartDrawing[];
  threshold: string;
  setThreshold: (value: string) => void;
  category: string;
  setCategory: (value: string) => void;
  minPriorityPct: string;
  setMinPriorityPct: (value: string) => void;
  region: string;
  setRegion: (value: string) => void;
  ticker: string;
  setTicker: (value: string) => void;
  minSpreadPct: string;
  setMinSpreadPct: (value: string) => void;
  cronExpr: string;
  setCronExpr: (value: string) => void;
  severity: NotificationSeverity;
  setSeverity: (value: NotificationSeverity) => void;
  sendTelegram: boolean;
  setSendTelegram: (value: boolean) => void;
  sendWebhook: boolean;
  setSendWebhook: (value: boolean) => void;
  onClose: () => void;
  onSubmit: () => void;
}

export function TriggerEditorModal({
  t,
  editingId,
  busy,
  name,
  setName,
  kind,
  setKind,
  actionType,
  setActionType,
  deskMode,
  setDeskMode,
  scriptId,
  setScriptId,
  labScripts,
  venue,
  setVenue,
  symbol,
  setSymbol,
  interval,
  setInterval,
  cooldown,
  setCooldown,
  indicator,
  setIndicator,
  comparator,
  setComparator,
  drawingId,
  setDrawingId,
  drawings,
  threshold,
  setThreshold,
  category,
  setCategory,
  minPriorityPct,
  setMinPriorityPct,
  region,
  setRegion,
  ticker,
  setTicker,
  minSpreadPct,
  setMinSpreadPct,
  cronExpr,
  setCronExpr,
  severity,
  setSeverity,
  sendTelegram,
  setSendTelegram,
  sendWebhook,
  setSendWebhook,
  onClose,
  onSubmit,
}: TriggerEditorModalProps) {
  return (
    <Dialog
      title={editingId ? t("Edit Trigger") : t("New Trigger")}
      onClose={onClose}
      wide
      className="tsk-modal"
    >
      <form
        className="auto-form"
        onSubmit={(e) => {
          e.preventDefault();
          onSubmit();
        }}
      >
        <div className="auto-form-row">
          <div className="auto-field auto-span-2">
            <label htmlFor="auto-trig-name">{t("Trigger name")}</label>
            <input
              id="auto-trig-name"
              type="text"
              aria-label={t("Trigger name")}
              placeholder={t("Energy Shock Monitor")}
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </div>
        </div>

        <div className="auto-form-row">
          <div className="auto-field">
            <label htmlFor="auto-trig-kind">{t("Trigger kind")}</label>
            <select
              id="auto-trig-kind"
              aria-label={t("Trigger kind")}
              value={kind}
              onChange={(e) => {
                const nextKind = e.target.value as TriggerKind;
                setKind(nextKind);
                if (
                  nextKind === "drawing_breach" &&
                  comparator === "pct_change_gte"
                ) {
                  setComparator("cross_above");
                }
              }}
            >
              <option value="news">{t("News")}</option>
              <option value="price">{t("Price")}</option>
              <option value="indicator">{t("Indicator")}</option>
              <option value="drawing_breach">{t("Chart level")}</option>
              <option value="fasedscript">{t("FasedScript")}</option>
              <option value="prediction">{t("Prediction spread")}</option>
              <option value="cron">{t("Scheduled")}</option>
            </select>
          </div>
          <div className="auto-field">
            <label htmlFor="auto-trig-action">{t("Action")}</label>
            <select
              id="auto-trig-action"
              aria-label={t("Action")}
              value={actionType}
              onChange={(e) =>
                setActionType(e.target.value as TriggerActionType)
              }
            >
              <option value="notify">{t("Notify")}</option>
              <option value="jev_triage">{t("AI Triage")}</option>
              <option value="agent_prompt">{t("Agent prompt")}</option>
              <option value="paper_alert">{t("Paper alert")}</option>
              <option value="desk_cycle">{t("Desk cycle")}</option>
            </select>
          </div>
        </div>

        {actionType === "desk_cycle" && (
          <div className="auto-form-row">
            <div className="auto-field">
              <label htmlFor="auto-trig-desk-mode">{t("Desk mode")}</label>
              <select
                id="auto-trig-desk-mode"
                aria-label={t("Desk mode")}
                value={deskMode}
                onChange={(e) =>
                  setDeskMode(e.target.value as "shadow" | "paper")
                }
              >
                <option value="paper">{t("Paper")}</option>
                <option value="shadow">{t("Dry run")}</option>
              </select>
            </div>
            {kind !== "fasedscript" && (
              <div className="auto-field">
                <label htmlFor="auto-trig-action-script">
                  {t("FasedScript")}
                </label>
                <select
                  id="auto-trig-action-script"
                  aria-label={t("FasedScript")}
                  value={scriptId}
                  onChange={(e) => setScriptId(e.target.value)}
                >
                  {labScripts.length > 0 ? (
                    labScripts.map((sc) => (
                      <option key={sc.id} value={sc.id}>
                        {sc.name}
                      </option>
                    ))
                  ) : (
                    <option value="ema-rsi-trend">ema-rsi-trend</option>
                  )}
                </select>
              </div>
            )}
          </div>
        )}

        {(kind === "price" ||
          kind === "indicator" ||
          kind === "drawing_breach" ||
          kind === "fasedscript") && (
          <>
            <div className="auto-form-row auto-cols-3">
              <div className="auto-field">
                <label htmlFor="auto-trig-venue">{t("Venue")}</label>
                <select
                  id="auto-trig-venue"
                  aria-label={t("Venue")}
                  value={venue}
                  onChange={(e) => setVenue(e.target.value)}
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="binance">Binance</option>
                  <option value="bybit">Bybit</option>
                  <option value="kraken">Kraken</option>
                  <option value="solana">Solana</option>
                </select>
              </div>
              <div className="auto-field">
                <label htmlFor="auto-trig-symbol">{t("Symbol")}</label>
                <input
                  id="auto-trig-symbol"
                  type="text"
                  aria-label={t("Symbol")}
                  value={symbol}
                  onChange={(e) => setSymbol(e.target.value)}
                />
              </div>
              <div className="auto-field">
                <label htmlFor="auto-trig-iv">{t("Interval")}</label>
                <select
                  id="auto-trig-iv"
                  aria-label={t("Interval")}
                  value={interval}
                  onChange={(e) => setInterval(e.target.value)}
                >
                  <option value="1m">1m</option>
                  <option value="5m">5m</option>
                  <option value="15m">15m</option>
                  <option value="1h">1h</option>
                  <option value="4h">4h</option>
                </select>
              </div>
            </div>
            {kind === "fasedscript" ? (
              <div className="auto-form-row">
                <div className="auto-field">
                  <label htmlFor="auto-trig-script">{t("FasedScript")}</label>
                  <select
                    id="auto-trig-script"
                    aria-label={t("FasedScript")}
                    value={scriptId}
                    onChange={(e) => setScriptId(e.target.value)}
                  >
                    {labScripts.length > 0 ? (
                      labScripts.map((sc) => (
                        <option key={sc.id} value={sc.id}>
                          {sc.name}
                        </option>
                      ))
                    ) : (
                      <option value="ema-rsi-trend">ema-rsi-trend</option>
                    )}
                  </select>
                </div>
                <div className="auto-field">
                  <label htmlFor="auto-trig-cd-script">
                    {t("Cooldown (s)")}
                  </label>
                  <input
                    id="auto-trig-cd-script"
                    type="number"
                    min="10"
                    max="86400"
                    aria-label={t("Cooldown (s)")}
                    value={cooldown}
                    onChange={(e) => setCooldown(e.target.value)}
                  />
                </div>
              </div>
            ) : (
              <>
                <div className="auto-form-row">
                  {kind === "indicator" && (
                    <div className="auto-field">
                      <label htmlFor="auto-trig-ind">{t("Indicator")}</label>
                      <select
                        id="auto-trig-ind"
                        aria-label={t("Indicator")}
                        value={indicator}
                        onChange={(e) =>
                          setIndicator(e.target.value as TriggerIndicator)
                        }
                      >
                        <option value="rsi_14">RSI(14)</option>
                        <option value="ema_cross">EMA 9/21</option>
                        <option value="vwap_cross">VWAP Cross</option>
                        <option value="volume_spike">Volume Spike</option>
                        <option value="cvd_delta">CVD Delta</option>
                      </select>
                    </div>
                  )}
                  <div className="auto-field">
                    <label htmlFor="auto-trig-comp">{t("Comparator")}</label>
                    <select
                      id="auto-trig-comp"
                      aria-label={t("Comparator")}
                      value={comparator}
                      onChange={(e) =>
                        setComparator(e.target.value as TriggerComparator)
                      }
                    >
                      <option value="above">{t("Above")}</option>
                      <option value="below">{t("Below")}</option>
                      <option value="cross_above">{t("Cross above")}</option>
                      <option value="cross_below">{t("Cross below")}</option>
                      {kind !== "drawing_breach" && (
                        <option value="pct_change_gte">{t("% change")}</option>
                      )}
                    </select>
                  </div>
                </div>
                <div className="auto-form-row">
                  {kind === "drawing_breach" ? (
                    <div className="auto-field">
                      <label htmlFor="auto-trig-drawing">
                        {t("Chart level")}
                      </label>
                      <input
                        id="auto-trig-drawing"
                        type="text"
                        list="auto-trig-drawings-list"
                        aria-label={t("Chart level")}
                        placeholder={t("Select chart drawing")}
                        value={drawingId}
                        onChange={(e) => setDrawingId(e.target.value)}
                      />
                      <datalist id="auto-trig-drawings-list">
                        {drawings.map((d) => (
                          <option key={d.id} value={d.id}>
                            {d.label
                              ? `${d.label} (${d.kind})`
                              : `${d.kind} @ ${d.p1.price}`}
                          </option>
                        ))}
                      </datalist>
                    </div>
                  ) : (
                    <div className="auto-field">
                      <label htmlFor="auto-trig-thresh">{t("Threshold")}</label>
                      <input
                        id="auto-trig-thresh"
                        type="number"
                        step="any"
                        aria-label={t("Threshold")}
                        value={threshold}
                        onChange={(e) => setThreshold(e.target.value)}
                      />
                    </div>
                  )}
                  <div className="auto-field">
                    <label htmlFor="auto-trig-cd">{t("Cooldown (s)")}</label>
                    <input
                      id="auto-trig-cd"
                      type="number"
                      min="10"
                      max="86400"
                      aria-label={t("Cooldown (s)")}
                      value={cooldown}
                      onChange={(e) => setCooldown(e.target.value)}
                    />
                  </div>
                </div>
              </>
            )}
          </>
        )}

        {kind === "news" && (
          <div className="auto-form-row">
            <div className="auto-field">
              <label htmlFor="auto-trig-cat">{t("Category")}</label>
              <select
                id="auto-trig-cat"
                aria-label={t("Category")}
                value={category}
                onChange={(e) => setCategory(e.target.value)}
              >
                <option value="">{t("All")}</option>
                <option value="macro">{t("Macro")}</option>
                <option value="crypto">{t("Crypto")}</option>
                <option value="policy">{t("Policy")}</option>
                <option value="geopolitics">{t("Geopolitics")}</option>
                <option value="energy">{t("Energy")}</option>
                <option value="conflict">{t("Conflict")}</option>
                <option value="seismic">{t("Seismic")}</option>
              </select>
            </div>
            <div className="auto-field">
              <label htmlFor="auto-trig-urg">{t("Min priority (%)")}</label>
              <input
                id="auto-trig-urg"
                type="number"
                step="5"
                min="0"
                max="100"
                aria-label={t("Min priority (%)")}
                value={minPriorityPct}
                onChange={(e) => setMinPriorityPct(e.target.value)}
              />
            </div>
            <div className="auto-field">
              <label htmlFor="auto-trig-reg">{t("Region")}</label>
              <input
                id="auto-trig-reg"
                type="text"
                aria-label={t("Region")}
                placeholder={t("All regions")}
                value={region}
                onChange={(e) => setRegion(e.target.value)}
              />
            </div>
            <div className="auto-field">
              <label htmlFor="auto-trig-ticker">{t("Ticker")}</label>
              <input
                id="auto-trig-ticker"
                type="text"
                aria-label={t("Ticker")}
                placeholder="BTC"
                value={ticker}
                onChange={(e) => setTicker(e.target.value)}
              />
            </div>
          </div>
        )}

        {kind === "prediction" && (
          <div className="auto-form-row">
            <div className="auto-field">
              <label htmlFor="auto-trig-spread">{t("Min spread %")}</label>
              <input
                id="auto-trig-spread"
                type="number"
                step="0.5"
                min="0"
                max="100"
                aria-label={t("Min spread %")}
                value={minSpreadPct}
                onChange={(e) => setMinSpreadPct(e.target.value)}
              />
            </div>
            <div className="auto-field">
              <label htmlFor="auto-trig-cd-pred">{t("Cooldown (s)")}</label>
              <input
                id="auto-trig-cd-pred"
                type="number"
                min="10"
                max="86400"
                value={cooldown}
                onChange={(e) => setCooldown(e.target.value)}
              />
            </div>
          </div>
        )}

        {kind === "cron" && (
          <div className="auto-form-row">
            <div className="auto-field">
              <label htmlFor="auto-trig-cron">{t("Cron schedule")}</label>
              <input
                id="auto-trig-cron"
                type="text"
                aria-label={t("Cron schedule")}
                value={cronExpr}
                onChange={(e) => setCronExpr(e.target.value)}
              />
            </div>
            <div className="auto-field">
              <label htmlFor="auto-trig-cd-cron">{t("Cooldown (s)")}</label>
              <input
                id="auto-trig-cd-cron"
                type="number"
                min="10"
                max="86400"
                value={cooldown}
                onChange={(e) => setCooldown(e.target.value)}
              />
            </div>
          </div>
        )}

        <div className="auto-form-row">
          <div className="auto-field">
            <label htmlFor="auto-trig-sev">{t("Severity")}</label>
            <select
              id="auto-trig-sev"
              aria-label={t("Severity")}
              value={severity}
              onChange={(e) =>
                setSeverity(e.target.value as NotificationSeverity)
              }
            >
              <option value="info">{t("Info")}</option>
              <option value="warn">{t("Warning")}</option>
              <option value="critical">{t("Critical")}</option>
            </select>
          </div>
          <div className="auto-checks">
            <label className="auto-checkbox">
              <input
                type="checkbox"
                checked={sendTelegram}
                onChange={(e) => setSendTelegram(e.target.checked)}
              />
              {t("Telegram")}
            </label>
            <label className="auto-checkbox">
              <input
                type="checkbox"
                checked={sendWebhook}
                onChange={(e) => setSendWebhook(e.target.checked)}
              />
              {t("Webhook")}
            </label>
          </div>
        </div>

        <div className="tsk-modal-foot">
          <button type="button" className="wt-btn-soft" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            type="submit"
            className="wt-btn-rose-sm"
            disabled={busy || !name.trim()}
          >
            {t("Save trigger")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
