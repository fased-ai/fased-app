import { useMemo } from "react";
import { Plus, Wallet } from "../../icons";
import type { SolanaWallet, WalletBalanceResult } from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import {
  formatReadableAmount,
  formatUsdValue,
  normalizeClusterChoice,
} from "./wallet-helpers";
import { WalletRoleIcon } from "./WalletRoleIcon";

interface AggAsset {
  mint: string;
  symbol: string;
  name: string;
  logoUri: string;
  amount: number;
  valueUsd: number;
}

interface NetworkGroup {
  cluster: "mainnet-beta" | "devnet";
  label: string;
  wallets: SolanaWallet[];
  totalUsd: number;
  totalSol: number;
  assets: AggAsset[];
}

const NATIVE_SOL_MINT = "So11111111111111111111111111111111111111112";

export function AllWalletsOverview({
  wallets,
  balances,
  t,
  onSelectWallet,
  onOpenNew,
}: {
  wallets: SolanaWallet[];
  balances: Record<string, WalletBalanceResult>;
  t: (key: string) => string;
  onSelectWallet: (id: string) => void;
  onOpenNew: () => void;
}) {
  const groups = useMemo<NetworkGroup[]>(() => {
    const byCluster = new Map<"mainnet-beta" | "devnet", SolanaWallet[]>();
    for (const w of wallets) {
      const c = normalizeClusterChoice(w.rpc.cluster);
      const list = byCluster.get(c) ?? [];
      list.push(w);
      byCluster.set(c, list);
    }
    const out: NetworkGroup[] = [];
    for (const cluster of ["mainnet-beta", "devnet"] as const) {
      const list = byCluster.get(cluster);
      if (!list || list.length === 0) continue;
      let totalUsd = 0;
      let totalSol = 0;
      const assetMap = new Map<string, AggAsset>();
      for (const w of list) {
        const b = balances[w.id];
        if (!b) continue;
        totalUsd += b.totalUsd || 0;
        const solN = Number(b.sol || "0");
        if (Number.isFinite(solN)) totalSol += solN;
        const solCur = assetMap.get(NATIVE_SOL_MINT) ?? {
          mint: NATIVE_SOL_MINT,
          symbol: "SOL",
          name: "Solana",
          logoUri: "/wen/sol-icon.svg",
          amount: 0,
          valueUsd: 0,
        };
        solCur.amount += Number.isFinite(solN) ? solN : 0;
        solCur.valueUsd += b.solValueUsd || 0;
        assetMap.set(NATIVE_SOL_MINT, solCur);

        for (const tok of b.tokens ?? []) {
          const n = Number(tok.amountHuman || "0");
          const cur = assetMap.get(tok.mint) ?? {
            mint: tok.mint,
            symbol: tok.symbol || tok.mint.slice(0, 4),
            name: tok.name || tok.mint.slice(0, 8),
            logoUri: tok.logoUri || "",
            amount: 0,
            valueUsd: 0,
          };
          cur.amount += Number.isFinite(n) ? n : 0;
          cur.valueUsd += tok.valueUsd || 0;
          assetMap.set(tok.mint, cur);
        }
      }
      const assets = Array.from(assetMap.values()).sort(
        (a, b) => b.valueUsd - a.valueUsd,
      );
      out.push({
        cluster,
        label: cluster === "devnet" ? "Test network" : "Portfolio",
        wallets: list,
        totalUsd,
        totalSol,
        assets,
      });
    }
    return out;
  }, [wallets, balances]);

  const mixed = groups.length > 1;

  return (
    <div className="wt-wtab-stack">
      <div className="wt-wpanel wt-whero wt-all-hero">
        <div className="wt-whero-top">
          <div className="wt-whero-id">
            <Wallet size={17} aria-hidden="true" />
            <h2>{t("All Wallets")}</h2>
            <span className="f-pill">{`${wallets.length}`}</span>
          </div>
          <button type="button" className="wt-btn-rose-sm" onClick={onOpenNew}>
            <Plus size={13} aria-hidden="true" />
            <span>{t("New")}</span>
          </button>
        </div>
        {!mixed && groups[0] && (
          <div className="wt-whero-bal">
            <div className="wt-whero-bal-line">
              <strong className="f-mono">
                {groups[0].totalUsd > 0
                  ? formatUsdValue(groups[0].totalUsd)
                  : `${groups[0].totalSol.toFixed(4).replace(/\.?0+$/, "")} SOL`}
              </strong>
              {groups[0].totalUsd > 0 && (
                <span className="wt-whero-usd f-mono">
                  {`${groups[0].totalSol.toFixed(4).replace(/\.?0+$/, "")} SOL`}
                </span>
              )}
            </div>
          </div>
        )}
      </div>

      {groups.map((grp) => (
        <div className="wt-wtab-stack" key={grp.cluster}>
          <section className="wt-wcard" aria-label={t(grp.label)}>
            <div className="wt-wcard-head">
              <div className="wt-wcard-title">
                <h3>{mixed ? t(grp.label) : t("Combined Holdings")}</h3>
                {mixed && (
                  <span className="f-pill f-mono">
                    {grp.totalUsd > 0
                      ? formatUsdValue(grp.totalUsd)
                      : `${grp.totalSol.toFixed(4).replace(/\.?0+$/, "")} SOL`}
                  </span>
                )}
              </div>
              <span className="wt-wmeta-note">
                {`${grp.wallets.length} ${grp.wallets.length === 1 ? t("Wallet") : t("Wallets")}`}
              </span>
            </div>

            <div className="wt-hairline-table">
              {grp.assets.map((asset) => (
                <div className="wt-hairline-row wt-tok-row" key={asset.mint}>
                  <div className="wt-tok-left">
                    <TokenAvatar
                      mint={asset.mint}
                      symbol={asset.symbol}
                      logoUri={asset.logoUri}
                      size={28}
                    />
                    <div className="wt-tok-meta">
                      <strong>{asset.symbol}</strong>
                      <span className="wt-wmeta-note">{asset.name}</span>
                    </div>
                  </div>
                  <div className="wt-tok-val f-mono">
                    <strong>
                      {`${asset.amount.toFixed(4).replace(/\.?0+$/, "")} ${asset.symbol}`}
                    </strong>
                    {asset.valueUsd > 0 && (
                      <span className="wt-wmeta-note">
                        {formatUsdValue(asset.valueUsd)}
                      </span>
                    )}
                  </div>
                </div>
              ))}
            </div>
          </section>

          <section className="wt-wcard" aria-label={t("Wallets")}>
            <div className="wt-wcard-head">
              <div className="wt-wcard-title">
                <h3>{t("Wallets")}</h3>
              </div>
            </div>
            <div className="wt-hairline-table">
              {grp.wallets.map((w) => {
                const bal = balances[w.id];
                return (
                  <button
                    key={w.id}
                    type="button"
                    className="wt-hairline-row wt-all-wrow"
                    onClick={() => onSelectWallet(w.id)}
                  >
                    <div className="wt-tok-title">
                      <WalletRoleIcon
                        role={w.role}
                        custody={w.custody}
                        compact
                        t={t}
                      />
                      <strong>{w.name}</strong>
                      {w.policy.frozen && (
                        <span className="wt-wstatus-pill is-danger">
                          {t("Frozen")}
                        </span>
                      )}
                    </div>
                    <div className="wt-tok-val f-mono">
                      <strong>
                        {bal
                          ? bal.totalUsd
                            ? formatUsdValue(bal.totalUsd)
                            : `${formatReadableAmount(bal.sol)} SOL`
                          : "—"}
                      </strong>
                      {bal?.totalUsd ? (
                        <span
                          className="wt-wmeta-note"
                          data-tooltip={`${bal.sol} SOL`}
                          data-tooltip-align="right"
                        >
                          {`${formatReadableAmount(bal.sol)} SOL`}
                        </span>
                      ) : null}
                    </div>
                  </button>
                );
              })}
            </div>
          </section>
        </div>
      ))}
    </div>
  );
}
