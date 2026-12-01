import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeftRight, Bot, Search, Sparkles } from "../../icons";
import {
  listSolanaDeFiPools,
  listWalletDeFiPositions,
  previewSolanaDeFiAction,
  type CoreRequestOnly,
  type SolanaDeFiActionPreview,
  type SolanaDeFiPool,
  type SolanaWallet,
  type WalletDeFiPosition,
} from "../../wallets";

const CATEGORIES = [
  { id: "all", label: "All" },
  { id: "wen_fcode", label: "WEN & FCOD" },
  { id: "meteora", label: "Meteora" },
  { id: "raydium", label: "Raydium" },
  { id: "orca", label: "Orca" },
  { id: "kamino", label: "Kamino" },
  { id: "lst", label: "LSTs" },
] as const;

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
  const nativeWallets = wallets.filter((w) => w.custody === "native_signer");
  const [category, setCategory] = useState<string>("all");
  const [query, setQuery] = useState("");
  const [pools, setPools] = useState<SolanaDeFiPool[]>([]);
  const [positions, setPositions] = useState<WalletDeFiPosition[]>([]);
  const [walletId, setWalletId] = useState(nativeWallets[0]?.id ?? "");
  const [selectedPool, setSelectedPool] = useState<SolanaDeFiPool | null>(null);
  const [amount, setAmount] = useState("100");
  const [rangeWidth, setRangeWidth] = useState("10");
  const [autopilot, setAutopilot] = useState("lp-auto-compound");
  const [preview, setPreview] = useState<SolanaDeFiActionPreview | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!walletId && nativeWallets[0]?.id) {
      setWalletId(nativeWallets[0].id);
    }
  }, [nativeWallets, walletId]);

  useEffect(() => {
    let cancelled = false;
    void listSolanaDeFiPools(core, category, query)
      .then((res) => {
        if (!cancelled) setPools(res.pools ?? []);
      })
      .catch(() => {
        if (!cancelled) setPools([]);
      });
    return () => {
      cancelled = true;
    };
  }, [core, category, query]);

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

  async function handlePreview(e: FormEvent) {
    e.preventDefault();
    if (!selectedPool || !walletId) return;
    setBusy(true);
    setError("");
    setPreview(null);
    try {
      const res = await previewSolanaDeFiAction(core, {
        walletId,
        poolId: selectedPool.id,
        amountHuman: amount.trim(),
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
                        onClick={() => {
                          setSelectedPool(pool);
                          setPreview(null);
                          setError("");
                          setAutopilot(pool.autopilotModes[0] || "");
                        }}
                      >
                        <Sparkles size={12} aria-hidden="true" />
                        <span>{t("Preview")}</span>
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

            {error && <div className="wt-notice-err">{error}</div>}

            <form className="wt-wform" onSubmit={(e) => void handlePreview(e)}>
              <label className="wt-field">
                <span>{`${t("Amount")} (${selectedPool.tokenASymbol})`}</span>
                <input
                  value={amount}
                  onChange={(e) => setAmount(e.target.value)}
                  inputMode="decimal"
                  required
                />
              </label>

              {selectedPool.supportsRange && (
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
                type="submit"
                className="wt-btn-rose"
                disabled={busy || !walletId}
              >
                {walletId
                  ? t("Simulate yield & route")
                  : t("Create Solana wallet first")}
              </button>
            </form>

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
                      const activeWallet = wallets.find(
                        (w) => w.id === walletId,
                      );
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
    </div>
  );
}
