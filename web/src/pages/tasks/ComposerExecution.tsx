import { selectedTradeAccount } from "../../trade-engine";
import { type ApprovalPolicy, type MacroGuardAction } from "../../tasks";

import type { ComposerForm } from "./useTaskComposer";
export function ComposerWallet({
  form,
  spanTwo = false,
}: {
  form: ComposerForm;
  spanTwo?: boolean;
}) {
  const { t } = form;
  return (
    <label className={`tsk-field${spanTwo ? " tsk-span-2" : ""}`}>
      <span>{t("Wallet")}</span>
      {form.tradeTicket ? (
        <select
          value={form.tradeId}
          onChange={(e) => form.setWalletHandle(e.target.value)}
        >
          {form.unavailable && (
            <option value={form.tradeId} disabled>
              {t("Unavailable")} · {form.tradeId}
            </option>
          )}
          <option value="paper">{t("Paper")}</option>
          {form.venueAccounts.some(
            (v) =>
              v.venue === form.venue.trim().toLowerCase() &&
              v.agentApproved &&
              !v.policy?.frozen &&
              !selectedTradeAccount(
                form.tradeAccounts,
                "venue:" + v.id,
                form.venue,
              ),
          ) && (
            <option disabled>{t("Check trading access in Exchanges")}</option>
          )}
          {form.tradeAccounts
            .filter(
              (a) =>
                a.id !== "paper" &&
                selectedTradeAccount(form.tradeAccounts, a.id, form.venue),
            )
            .map((a) => (
              <option key={a.id} value={a.id}>
                {a.label}
                {a.cluster ? " · " + a.cluster : ""}
              </option>
            ))}
        </select>
      ) : form.hasMultiBindings ? (
        <select
          value={form.walletHandle}
          onChange={(e) => {
            const handle = e.target.value;
            if (form.goalDomain === "trading" && handle.startsWith("@venue:")) {
              const account = form.venueAccounts.find(
                (v) => "@venue:" + v.id === handle,
              );
              if (account) form.setVenue(account.venue);
            }
            form.setWalletHandle(handle);
          }}
        >
          <option value="">{t("Default wallet")}</option>
          {form.walletList.length > 0 && (
            <optgroup label={t("Solana Wallets")}>
              {form.walletList.map((w) => (
                <option key={w.id} value={w.handle}>
                  {form.formatWalletOption(w)}
                </option>
              ))}
            </optgroup>
          )}
          {form.walletClusters.length > 0 && (
            <optgroup label={t("HD Clusters")}>
              {form.walletClusters.map((c) => (
                <option key={c.id} value={`@cluster:${c.id}`}>
                  {`${c.name} (${c.walletIds.length} ${t("wallets")})`}
                </option>
              ))}
            </optgroup>
          )}
          {form.evmWallets.length > 0 && (
            <optgroup label={t("EVM Wallets")}>
              {form.evmWallets
                .filter((w) => !w.policy.frozen)
                .map((w) => (
                  <option key={w.id} value={`@evm:${w.id}`}>
                    {`${w.name} (${w.role})`}
                  </option>
                ))}
            </optgroup>
          )}
          {form.venueAccounts.length > 0 && (
            <optgroup label={t("API Wallets")}>
              {form.venueAccounts.map((v) => (
                <option key={v.id} value={`@venue:${v.id}`}>
                  {`${v.name} (${v.venue})`}
                </option>
              ))}
            </optgroup>
          )}
        </select>
      ) : (
        <input
          type="text"
          value={form.walletHandle}
          onChange={(e) => form.setWalletHandle(e.target.value)}
          placeholder={t("Default wallet")}
        />
      )}
    </label>
  );
}

export function ComposerExecution({ form }: { form: ComposerForm }) {
  const { t } = form;
  return (
    <details className="tsk-disclosure" open={form.hasAdvancedValues}>
      <summary>{t("Execution & Limits")}</summary>
      <div className="tsk-disclosure-body">
        <div className="tsk-form-grid">
          <label className="tsk-field">
            <span>{t("Approval")}</span>
            <select
              value={form.approvalPolicy}
              onChange={(e) =>
                form.setApprovalPolicy(e.target.value as ApprovalPolicy)
              }
            >
              <option value="manual">{t("Manual")}</option>
              <option value="semi_auto">{t("Review first")}</option>
              <option value="auto">{t("Automatic")}</option>
            </select>
          </label>

          <label className="tsk-field">
            <span>{t("Role")}</span>
            <select
              value={form.personaId}
              onChange={(e) => {
                form.setPersonaTouched(true);
                form.setPersonaId(e.target.value);
              }}
            >
              <option value="">{t("None")}</option>
              {(form.libraries?.personas ?? []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </label>

          {!form.promoteWalletPicker && <ComposerWallet form={form} />}

          <label className="tsk-field">
            <span>{t("Venue / Strategy")}</span>
            <div className="tsk-dual-inputs">
              <input
                type="text"
                aria-label={t("Venue")}
                value={form.venue}
                onChange={(e) => form.setVenue(e.target.value)}
                placeholder="hyperliquid / wen"
              />
              <input
                type="text"
                aria-label={t("Strategy")}
                value={form.strategyId}
                onChange={(e) => {
                  form.setStrategyTouched(true);
                  form.setStrategyId(e.target.value);
                }}
                placeholder="wide / ev"
              />
            </div>
          </label>

          <label className="tsk-field">
            <span>{t("Symbol")}</span>
            <input
              type="text"
              value={form.symbol}
              onChange={(e) => form.setSymbol(e.target.value)}
              placeholder="BTC / SOL"
            />
          </label>

          <label className="tsk-field">
            <span>{t("Script ID")}</span>
            <input
              type="text"
              aria-label={t("Script ID")}
              value={form.scriptId}
              onChange={(e) => form.setScriptId(e.target.value)}
              placeholder="ema-rsi-trend"
            />
          </label>

          {form.goalDomain !== "mining" && (
            <label className="tsk-field">
              <span>{t("Expires")}</span>
              <input
                type="datetime-local"
                value={
                  form.expiresAt
                    ? new Date(
                        form.expiresAt * 1000 -
                          new Date(form.expiresAt * 1000).getTimezoneOffset() *
                            60000,
                      )
                        .toISOString()
                        .slice(0, 16)
                    : ""
                }
                onChange={(e) =>
                  form.setExpiresAt(
                    Math.floor(Date.parse(e.target.value) / 1000) || 0,
                  )
                }
              />
            </label>
          )}
          <label className="tsk-field">
            <span>{t("Max runs / USD cap")}</span>
            <div className="tsk-dual-inputs">
              <input
                type="number"
                min={0}
                aria-label={t("Max runs")}
                value={form.maxRuns}
                onChange={(e) => form.setMaxRuns(e.target.value)}
                placeholder="0 (∞)"
              />
              <input
                type="number"
                min={0}
                aria-label={t("USD cap")}
                value={form.maxSpendUsd}
                onChange={(e) => form.setMaxSpendUsd(e.target.value)}
                placeholder="USD"
              />
            </div>
          </label>

          {(form.goalDomain === "trading" || form.goalDomain === "news") && (
            <>
              <label className="tsk-field">
                <span>{t("Daily loss cap ($)")}</span>
                <input
                  type="number"
                  min={0}
                  step={0.01}
                  aria-label={t("Daily loss cap ($)")}
                  value={form.dailyLossCapUsd}
                  onChange={(e) => form.setDailyLossCapUsd(e.target.value)}
                  placeholder="0"
                />
              </label>
              <div
                className="tsk-macro-guard-box tsk-span-2"
                data-testid="task-macro-guard-section"
              >
                <label className="tsk-check">
                  <input
                    type="checkbox"
                    data-testid="task-macro-guard-toggle"
                    checked={form.macroGuardEnabled}
                    onChange={(e) => {
                      form.setMacroGuardEnabled(e.target.checked);
                      if (e.target.checked && !form.macroBlackoutMin) {
                        form.setMacroBlackoutMin(form.macroPreMin || "15");
                      }
                    }}
                  />
                  <span>{t("Macro Calendar Auto-Guard")}</span>
                </label>
                {form.macroGuardEnabled && (
                  <div className="tsk-macro-guard-grid">
                    <label className="tsk-field">
                      <span>{t("Pre-event (min)")}</span>
                      <input
                        type="number"
                        min={0}
                        max={240}
                        data-testid="task-macro-pre-input"
                        value={form.macroPreMin}
                        onChange={(e) => {
                          form.setMacroPreMin(e.target.value);
                          form.setMacroBlackoutMin(e.target.value);
                        }}
                      />
                    </label>
                    <label className="tsk-field">
                      <span>{t("Post-event (min)")}</span>
                      <input
                        type="number"
                        min={0}
                        max={240}
                        data-testid="task-macro-post-input"
                        value={form.macroPostMin}
                        onChange={(e) => form.setMacroPostMin(e.target.value)}
                      />
                    </label>
                    <label className="tsk-field">
                      <span>{t("Impact")}</span>
                      <select
                        data-testid="task-macro-impact-select"
                        value={form.macroImpacts}
                        onChange={(e) =>
                          form.setMacroImpacts(
                            e.target.value as "high" | "high_medium",
                          )
                        }
                      >
                        <option value="high">{t("High only")}</option>
                        <option value="high_medium">
                          {t("High + Medium")}
                        </option>
                      </select>
                    </label>
                    <label className="tsk-field">
                      <span>{t("Action")}</span>
                      <select
                        data-testid="task-macro-action-select"
                        value={form.macroAction}
                        onChange={(e) =>
                          form.setMacroAction(
                            e.target.value as MacroGuardAction,
                          )
                        }
                      >
                        <option value="pause">{t("Pause")}</option>
                        <option value="reduce_size">
                          {t("Halve size (0.5x)")}
                        </option>
                        <option value="switch_regime">
                          {t("Switch regime")}
                        </option>
                      </select>
                    </label>
                    {form.macroAction === "switch_regime" && (
                      <label className="tsk-field">
                        <span>{t("Target regime")}</span>
                        <select
                          value={form.macroRegimeTarget}
                          onChange={(e) =>
                            form.setMacroRegimeTarget(e.target.value)
                          }
                        >
                          <option value="trend">{t("Trend")}</option>
                          <option value="defensive">{t("Defensive")}</option>
                        </select>
                      </label>
                    )}
                  </div>
                )}
              </div>
            </>
          )}
        </div>

        {form.availableSkills.length > 0 && form.composerMode === "single" && (
          <div className="tsk-skills-wrap">
            <span className="tsk-field-label">{t("Skills")}</span>
            <div className="f-chip-group">
              {form.availableSkills.map((sk) => {
                const selected = form.skillIds.includes(sk.id);
                return (
                  <button
                    key={sk.id}
                    type="button"
                    aria-pressed={selected}
                    className={`tsk-chip ${selected ? "is-selected" : ""}`}
                    onClick={() => form.toggleSkill(sk.id)}
                  >
                    {sk.name}
                  </button>
                );
              })}
            </div>
          </div>
        )}

        <label className="tsk-check">
          <input
            type="checkbox"
            checked={form.stopOnReversal}
            onChange={(e) => form.setStopOnReversal(e.target.checked)}
          />
          <span>{t("Stop automatically on trend reversal")}</span>
        </label>
      </div>
    </details>
  );
}
