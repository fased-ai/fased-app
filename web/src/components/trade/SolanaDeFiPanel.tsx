import { useEffect, useMemo, useState, type FormEvent } from "react";
import {
  ArrowLeftRight,
  Bot,
  Check,
  ExternalLink,
  Search,
  ShieldCheck,
  Sparkles,
} from "../../icons";
import {
  executeNativeWalletReview,
  listSolanaDeFiPools,
  listWalletDeFiPositions,
  prepareSolanaDeFiAction,
  previewSolanaDeFiAction,
  requestPasskeyStepUpToken,
  requestStepUpToken,
  type CoreRequestOnly,
  type LedgerEntry,
  type SolanaDeFiActionPrepareResponse,
  type SolanaDeFiActionPreview,
  type SolanaDeFiPool,
  type SolanaWallet,
  type WalletDeFiPosition,
} from "../../wallets";
import { SimulationDiffCard } from "../wallets/SimulationDiffCard";
import { StepUpModal } from "../wallets/StepUpModal";
import { shortAddress, solscanTxUrl } from "../wallets/wallet-helpers";

const CATEGORIES = [
  { id: "all", label: "All" },
  { id: "wen_fcode", label: "WEN & FCOD" },
  { id: "meteora", label: "Meteora" },
  { id: "raydium", label: "Raydium" },
  { id: "orca", label: "Orca" },
  { id: "kamino", label: "Kamino" },
  { id: "lst", label: "LSTs" },
] as const;

type DeFiActionId =
  | "deposit_lp"
  | "withdraw_lp"
  | "claim_fees"
  | "stake_lst"
  | "supply_collateral";

function actionsForPool(
  pool: SolanaDeFiPool,
): { id: DeFiActionId; label: string }[] {
  if (pool.kind === "lst_stake") {
    return [
      { id: "stake_lst", label: "Stake LST" },
      { id: "withdraw_lp", label: "Unstake LST" },
    ];
  }
  if (pool.kind === "lending_rwa") {
    return [
      { id: "supply_collateral", label: "Supply Collateral" },
      { id: "withdraw_lp", label: "Withdraw Collateral" },
      { id: "claim_fees", label: "Claim Rewards" },
    ];
  }
  if (pool.protocol === "orca") {
    return [
      { id: "withdraw_lp", label: "Withdraw LP" },
      { id: "claim_fees", label: "Claim Fees" },
    ];
  }
  return [
    { id: "deposit_lp", label: "Deposit LP" },
    { id: "withdraw_lp", label: "Withdraw LP" },
    { id: "claim_fees", label: "Claim Fees" },
  ];
}

function formatCompactUSD(n: number): string {
  if (n >= 1_000_000_000) return `$${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `$${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `$${(n / 1_000).toFixed(0)}K`;
  return `$${n.toFixed(0)}`;
}

export function SolanaDeFiPanel({
  core,
  wallets,
  t,
  onSwapToken,
  onOpenTasks,
}: {
  core: CoreRequestOnly;
  wallets: SolanaWallet[];
  t: (key: string) => string;
  onSwapToken: (mint: string, symbol: string) => void;
  onOpenTasks: (draft?: {
    title: string;
    strategy: string;
    cron: string;
    description: string;
    walletHandle?: string;
    symbol?: string;
  }) => void;
}) {
  const nativeWallets = useMemo(
    () => wallets.filter((w) => w.custody === "native_signer"),
    [wallets],
  );
  const [category, setCategory] = useState<string>("all");
  const [query, setQuery] = useState("");
  const [pools, setPools] = useState<SolanaDeFiPool[]>([]);
  const [positions, setPositions] = useState<WalletDeFiPosition[]>([]);
  const [walletId, setWalletId] = useState(nativeWallets[0]?.id ?? "");
  const [selectedPool, setSelectedPool] = useState<SolanaDeFiPool | null>(null);
  const [action, setAction] = useState<DeFiActionId>("deposit_lp");
  const [amount, setAmount] = useState("1");
  const [rangeWidth, setRangeWidth] = useState("10");
  const [slippageBps, setSlippageBps] = useState("50");
  const [autopilot, setAutopilot] = useState("lp-auto-compound");
  const [showRawTx, setShowRawTx] = useState(false);
  const [rawUnsignedTx, setRawUnsignedTx] = useState("");
  const [preview, setPreview] = useState<SolanaDeFiActionPreview | null>(null);
  const [prepared, setPrepared] =
    useState<SolanaDeFiActionPrepareResponse | null>(null);
  const [executedEntry, setExecutedEntry] = useState<LedgerEntry | null>(null);
  const [busy, setBusy] = useState(false);
  const [execBusy, setExecBusy] = useState(false);
  const [error, setError] = useState("");

  const [stepUpOpen, setStepUpOpen] = useState(false);
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpError, setStepUpError] = useState("");

  useEffect(() => {
    if (!walletId && nativeWallets[0]?.id) {
      setWalletId(nativeWallets[0].id);
    }
  }, [nativeWallets, walletId]);

  useEffect(() => {
    let cancelled = false;
    const delayMs = query.trim() ? 250 : 0;
    const timer = window.setTimeout(() => {
      void listSolanaDeFiPools({ request: core.request }, category, query)
        .then((res) => {
          if (!cancelled) setPools(res.pools ?? []);
        })
        .catch(() => {
          if (!cancelled) setPools([]);
        });
    }, delayMs);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [core.request, category, query]);

  useEffect(() => {
    if (!walletId) {
      setPositions([]);
      return;
    }
    let cancelled = false;
    void listWalletDeFiPositions(core, walletId)
      .then((res) => {
        if (!cancelled) setPositions(res.positions ?? []);
      })
      .catch(() => {
        if (!cancelled) setPositions([]);
      });
    return () => {
      cancelled = true;
    };
  }, [core, walletId]);

  function selectPool(pool: SolanaDeFiPool) {
    const acts = actionsForPool(pool);
    setSelectedPool(pool);
    setAction(acts[0].id);
    setPreview(null);
    setPrepared(null);
    setExecutedEntry(null);
    setRawUnsignedTx("");
    setShowRawTx(false);
    setError("");
    setAutopilot(pool.autopilotModes[0] || "");
  }

  async function handleSimulateOnly() {
    if (!selectedPool || !walletId) return;
    setBusy(true);
    setError("");
    setPreview(null);
    setPrepared(null);
    setExecutedEntry(null);
    try {
      const res = await previewSolanaDeFiAction(core, {
        walletId,
        poolId: selectedPool.id,
        action,
        amountHuman: action === "claim_fees" ? "0" : amount.trim(),
        rangeWidthPct: selectedPool.supportsRange
          ? Number.parseInt(rangeWidth, 10) || 10
          : undefined,
        autopilotStrategy: autopilot || undefined,
      });
      setPreview(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not preview DeFi position",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handlePrepareSigned(e: FormEvent) {
    e.preventDefault();
    if (!selectedPool || !walletId) return;
    setBusy(true);
    setError("");
    setPrepared(null);
    setExecutedEntry(null);
    try {
      const res = await prepareSolanaDeFiAction(core, {
        walletId,
        poolId: selectedPool.id,
        action,
        amountHuman: action === "claim_fees" ? "0" : amount.trim(),
        rangeWidthPct: selectedPool.supportsRange
          ? Number.parseInt(rangeWidth, 10) || 10
          : undefined,
        slippageBps: Number.parseInt(slippageBps, 10) || 50,
        autopilotStrategy: autopilot || undefined,
        rawUnsignedTxBase64: rawUnsignedTx.trim() || undefined,
      });
      setPreview(res.preview);
      setPrepared(res);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : "Could not prepare signed DeFi transaction",
      );
    } finally {
      setBusy(false);
    }
  }

  async function executePrepared(stepUpToken?: string) {
    if (!prepared || !walletId) return;
    setExecBusy(true);
    setError("");
    try {
      const res = await executeNativeWalletReview(
        core,
        walletId,
        prepared.review.id,
        stepUpToken,
      );
      if (res.error) {
        if (stepUpToken) {
          throw new Error(res.error);
        }
        setError(res.error);
      } else {
        setExecutedEntry(res.entry);
        setPrepared(null);
        setStepUpOpen(false);
        setStepUpPassword("");
        setStepUpError("");
      }
    } catch (err) {
      if (stepUpToken) throw err;
      const msg =
        err instanceof Error ? err.message : "Signed execution failed";
      if (
        msg.toLowerCase().includes("step-up") ||
        msg.toLowerCase().includes("step_up") ||
        msg.toLowerCase().includes("owner authorization")
      ) {
        setStepUpError("");
        setStepUpOpen(true);
      } else {
        setError(msg);
      }
    } finally {
      setExecBusy(false);
    }
  }

  async function submitStepUpPassword(e: FormEvent) {
    e.preventDefault();
    if (!prepared || !walletId) return;
    setExecBusy(true);
    setStepUpError("");
    try {
      const tok = await requestStepUpToken(
        core,
        stepUpPassword,
        "execute",
        walletId,
        prepared.review.txDigest,
      );
      await executePrepared(tok.stepUpToken);
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Owner Confirmation"),
      );
    } finally {
      setExecBusy(false);
    }
  }

  async function submitStepUpPasskey() {
    if (!prepared || !walletId) return;
    setExecBusy(true);
    setStepUpError("");
    try {
      const tok = await requestPasskeyStepUpToken(
        core,
        "execute",
        walletId,
        prepared.review.txDigest,
      );
      await executePrepared(tok.stepUpToken);
    } catch (err) {
      setStepUpError(
        err instanceof Error ? err.message : t("Owner Confirmation"),
      );
    } finally {
      setExecBusy(false);
    }
  }

  const activeWallet = wallets.find((w) => w.id === walletId);
  const poolActions = selectedPool ? actionsForPool(selectedPool) : [];

  return (
    <div className="trd-defi-root" data-testid="trade-defi-pools">
      <div className="trd-defi-head">
        <div
          className="trd-defi-filters"
          role="tablist"
          aria-label={t("DeFi Pools")}
        >
          {CATEGORIES.map((c) => (
            <button
              key={c.id}
              type="button"
              role="tab"
              aria-selected={category === c.id}
              className={`trd-chip${category === c.id ? " is-selected" : ""}`}
              onClick={() => setCategory(c.id)}
            >
              {t(c.label)}
            </button>
          ))}
        </div>

        <div className="trd-defi-tools">
          {nativeWallets.length > 0 && (
            <select
              aria-label={t("Wallet")}
              value={walletId}
              onChange={(e) => setWalletId(e.target.value)}
            >
              {nativeWallets.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </select>
          )}
          <div className="trd-defi-search">
            <Search size={13} aria-hidden="true" />
            <input
              aria-label={t("Search pools")}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("Search WENSAT, SOL, Kamino, JitoSOL")}
            />
          </div>
        </div>
      </div>

      {positions.length > 0 && (
        <div className="trd-defi-positions">
          {positions.map((pos) => (
            <div key={pos.poolId} className="trd-defi-pos-chip">
              <strong>{pos.symbol}</strong>
              <span className="f-mono">{pos.amountHuman}</span>
              <span className="f-pill is-ok">{`${pos.estApy.toFixed(1)}% APY`}</span>
            </div>
          ))}
        </div>
      )}

      <div className="trd-defi-body">
        <div className="trd-defi-table-wrap">
          <table className="trd-defi-table">
            <thead>
              <tr>
                <th>{t("Pool")}</th>
                <th>{t("Protocol")}</th>
                <th>{t("APY")}</th>
                <th>{t("TVL")}</th>
                <th>{t("24h Vol")}</th>
                <th>{t("Fee")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {pools.map((pool) => {
                const isSel = selectedPool?.id === pool.id;
                return (
                  <tr
                    key={pool.id}
                    className={isSel ? "is-selected" : undefined}
                  >
                    <td>
                      <div className="trd-defi-pool-name">
                        <strong>{pool.name}</strong>
                        {pool.highlight && (
                          <span className="f-pill">{pool.highlight}</span>
                        )}
                      </div>
                    </td>
                    <td>{pool.protocol}</td>
                    <td className="f-mono trd-defi-apy">
                      {`${pool.apy.toFixed(1)}%`}
                    </td>
                    <td className="f-mono">{formatCompactUSD(pool.tvlUsd)}</td>
                    <td className="f-mono">
                      {formatCompactUSD(pool.volume24hUsd)}
                    </td>
                    <td className="f-mono">{pool.feeTierPct}</td>
                    <td className="trd-defi-row-actions">
                      <button
                        type="button"
                        className="wt-btn-soft"
                        onClick={() =>
                          onSwapToken(pool.tokenAMint, pool.tokenASymbol)
                        }
                      >
                        <ArrowLeftRight size={12} aria-hidden="true" />
                        <span>{t("Swap")}</span>
                      </button>
                      <button
                        type="button"
                        className="wt-btn-rose-sm"
                        onClick={() => selectPool(pool)}
                      >
                        <Sparkles size={12} aria-hidden="true" />
                        <span>{t("Manage")}</span>
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>

        {selectedPool && (
          <aside className="trd-defi-drawer" aria-label={selectedPool.name}>
            <div className="trd-defi-drawer-head">
              <h3>{selectedPool.name}</h3>
              <span className="f-pill">{`${selectedPool.apy.toFixed(1)}% APY`}</span>
            </div>

            <div className="trd-defi-action-chips" role="tablist">
              {poolActions.map((act) => (
                <button
                  key={act.id}
                  type="button"
                  role="tab"
                  aria-selected={action === act.id}
                  className={`trd-chip${action === act.id ? " is-selected" : ""}`}
                  onClick={() => {
                    setAction(act.id);
                    setPrepared(null);
                    setError("");
                  }}
                >
                  {t(act.label)}
                </button>
              ))}
            </div>

            {error && <div className="wt-notice-err">{error}</div>}

            <form
              className="wt-wform"
              onSubmit={(e) => void handlePrepareSigned(e)}
            >
              {action !== "claim_fees" && (
                <label className="wt-field">
                  <span>
                    {`${t("Amount")} (${selectedPool.kind === "lst_stake" && action === "stake_lst" ? "SOL" : selectedPool.tokenASymbol})`}
                  </span>
                  <input
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                    inputMode="decimal"
                    required
                  />
                </label>
              )}

              {selectedPool.supportsRange && action === "deposit_lp" && (
                <label className="wt-field">
                  <span>{t("Concentrated range (±%)")}</span>
                  <input
                    type="number"
                    min="2"
                    max="80"
                    value={rangeWidth}
                    onChange={(e) => setRangeWidth(e.target.value)}
                  />
                </label>
              )}

              {action !== "claim_fees" && (
                <label className="wt-field">
                  <span>{t("Max slippage (bps)")}</span>
                  <input
                    type="number"
                    min="5"
                    max="1000"
                    value={slippageBps}
                    onChange={(e) => setSlippageBps(e.target.value)}
                  />
                </label>
              )}

              <label className="wt-field">
                <span>{t("Yield Autopilot Task")}</span>
                <select
                  value={autopilot}
                  onChange={(e) => setAutopilot(e.target.value)}
                >
                  <option value="">{t("None (manual)")}</option>
                  {selectedPool.autopilotModes.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
              </label>

              <button
                type="button"
                className="trd-chip"
                onClick={() => setShowRawTx((v) => !v)}
              >
                {showRawTx
                  ? t("Hide unsigned tx")
                  : t("Protocol unsigned tx (base64)")}
              </button>

              {showRawTx && (
                <label className="wt-field">
                  <span>{t("Unsigned tx (base64)")}</span>
                  <textarea
                    rows={2}
                    className="f-mono"
                    value={rawUnsignedTx}
                    onChange={(e) => setRawUnsignedTx(e.target.value)}
                    placeholder="AQAAAA..."
                  />
                </label>
              )}

              <div className="trd-defi-btn-row">
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy || !walletId}
                  onClick={() => void handleSimulateOnly()}
                >
                  {t("Preview")}
                </button>
                <button
                  type="submit"
                  className="wt-btn-rose"
                  disabled={busy || !walletId}
                >
                  <ShieldCheck size={13} aria-hidden="true" />
                  <span>
                    {walletId
                      ? t("Prepare & Sign")
                      : t("Create Solana wallet first")}
                  </span>
                </button>
              </div>
            </form>

            {prepared && (
              <div className="trd-defi-sign-stack">
                {prepared.executionPath && (
                  <div className="wt-review-kv">
                    <span>{t("Execution path")}</span>
                    <strong className="f-pill f-mono">
                      {prepared.executionPath}
                    </strong>
                  </div>
                )}
                <SimulationDiffCard review={prepared.review} t={t} />
                <button
                  type="button"
                  className="wt-btn-rose"
                  disabled={execBusy || !prepared.review.simulationOk}
                  onClick={() => void executePrepared()}
                >
                  <ShieldCheck size={13} aria-hidden="true" />
                  <span>{t("Sign & Broadcast")}</span>
                </button>
              </div>
            )}

            {executedEntry && (
              <div className="wt-review-box" role="status">
                <div className="wt-review-kv">
                  <span>{t("Status")}</span>
                  <strong className="f-pill is-ok">
                    <Check size={11} aria-hidden="true" /> {executedEntry.state}
                  </strong>
                </div>
                {executedEntry.txSignature && (
                  <div className="wt-review-kv">
                    <span>{t("Signature")}</span>
                    <a
                      href={solscanTxUrl(
                        executedEntry.txSignature,
                        activeWallet?.rpc.cluster,
                      )}
                      target="_blank"
                      rel="noreferrer"
                      className="f-mono"
                    >
                      {shortAddress(executedEntry.txSignature, 6, 6)}{" "}
                      <ExternalLink size={11} aria-hidden="true" />
                    </a>
                  </div>
                )}
              </div>
            )}

            {preview && (
              <div className="wt-review-box">
                <div className="wt-review-kv">
                  <span>{t("Route")}</span>
                  <strong>{preview.routeSummary}</strong>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Est. daily / annual yield")}</span>
                  <strong className="f-mono">
                    {`$${preview.estDailyYieldUsd.toFixed(2)}/d · $${preview.estAnnualYieldUsd.toFixed(0)}/yr`}
                  </strong>
                </div>
                {preview.rangeSummary && (
                  <div className="wt-review-kv">
                    <span>{t("Range")}</span>
                    <span>{preview.rangeSummary}</span>
                  </div>
                )}
                {preview.autopilotDraft && (
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => {
                      onOpenTasks({
                        ...preview.autopilotDraft!,
                        walletHandle: activeWallet?.handle,
                        symbol: preview.pool.name,
                      });
                    }}
                  >
                    <Bot size={13} aria-hidden="true" />
                    <span>{`${t("Automate in Tasks")}: ${preview.autopilotDraft.title}`}</span>
                  </button>
                )}
              </div>
            )}
          </aside>
        )}
      </div>

      {stepUpOpen && prepared && (
        <StepUpModal
          mode="step_up"
          summary={[
            { label: t("Pool"), value: selectedPool?.name || "" },
            {
              label: t("Action"),
              value:
                prepared.review.simPreview?.summary ||
                prepared.review.operation,
            },
          ]}
          error={stepUpError}
          password={stepUpPassword}
          confirmPassword=""
          securityPosture={null}
          busy={execBusy}
          t={t}
          onPasswordChange={(val) => {
            setStepUpPassword(val);
            if (stepUpError) setStepUpError("");
          }}
          onConfirmPasswordChange={() => {}}
          onSubmit={(e) => void submitStepUpPassword(e)}
          onSubmitPasskey={() => void submitStepUpPasskey()}
          onClose={() => {
            setStepUpOpen(false);
            setStepUpPassword("");
            setStepUpError("");
          }}
        />
      )}
    </div>
  );
}
