import { useMemo, useState } from "react";
import type {
  PortfolioResponse,
  StakingOverviewResponse,
} from "../../wen-mining";
import { units, walletStatement } from "./mine-accounting";
import { formatRetailAmount } from "./mine-format";
import { claimSummary } from "./mine-round-history";

function value(n: bigint | null | undefined, asset = "SOL") {
  if (n == null) return "Pending";
  return (
    (n < 0n ? "−" : "") +
    formatRetailAmount(n < 0n ? -n : n, asset === "BTC" ? 8 : 9) +
    " " +
    asset
  );
}

export function MineAccounting({
  portfolio,
  walletId,
  slot,
  staking,
}: {
  portfolio?: PortfolioResponse | null;
  walletId?: string;
  slot?: number;
  staking?: StakingOverviewResponse | null;
}) {
  const [picked, pick] = useState<number>();
  const p = portfolio?.walletId === walletId ? portfolio : null;
  const rows = useMemo(() => (p ? walletStatement(p) : []), [p]);
  const r =
    slot !== undefined
      ? rows.find((x) => x.roundSlot === slot)
      : (rows.find((x) => x.roundSlot === picked) ??
        rows.find((x) => x.amounts || x.failedOnly) ??
        rows[0]);
  if (!p || !r) return null;
  const addr = p.walletPublicKey;
  const stake = rows.find((x) => !x.roundSlot);
  const ready = claimSummary(p.claimItems ?? []);
  const metrics: [string, string][] = [];
  const add = (label: string, n?: bigint | null, asset?: string) =>
    metrics.push([label, value(n, asset)]);
  if (r.roundSlot) {
    if (!r.failedOnly) {
      add("Committed", r.amounts?.stake ?? (r.pending ? null : r.committed));
      add("Principal returned", r.amounts?.principal);
      add("Deducted", r.amounts ? r.amounts.stake - r.amounts.principal : null);
      add("Fallback paid", r.amounts?.fallback || (r.net !== null ? 0n : null));
      add("Awarded", r.awards?.sat, "WENSAT");
      add("Awarded", r.awards?.btc, "BTC");
      add("Credited", r.pending ? null : r.satCredited, "WENSAT");
      add("Credited", r.pending ? null : r.btcCredited, "BTC");
    }
    add("Mining change after fees", r.net);
  }
  add("Network fees", r.pending ? null : r.fees);
  add("Rent deposited", r.pending ? null : r.deposited);
  add("Rent refunded", r.pending ? null : r.refunded);
  if (!r.pending && r.deposited >= r.refunded)
    add("Rent without verified refund", r.deposited - r.refunded);
  if (stake && r.roundSlot === 0) {
    add("Staked", stake.pending ? null : stake.staked, "WENSAT");
    add("Withdrawn", stake.pending ? null : stake.withdrawn, "WENSAT");
    add("Staking credits", stake.pending ? null : stake.stakingBtc, "BTC");
  }
  return (
    <details className="mine-accounting mine-round-receipt">
      <summary>
        Wallet accounting ·{" "}
        {addr ? addr.slice(0, 4) + "…" + addr.slice(-4) : walletId}
      </summary>
      <header>
        {slot === undefined ? (
          <select
            aria-label="Accounting period"
            value={r.roundSlot}
            onChange={(event) => pick(Number(event.target.value))}
          >
            {rows.map((x) => (
              <option key={x.roundSlot} value={x.roundSlot}>
                {x.roundSlot ? "Round #" + x.roundSlot : "Staking transactions"}
              </option>
            ))}
          </select>
        ) : (
          <strong>#{r.roundSlot}</strong>
        )}
        {r.failed > 0 && <span>{r.failed} failed</span>}
        {r.pending && <span>Waiting for finalized transactions</span>}
      </header>
      <dl>
        {metrics.map(([label, text], i) => (
          <div key={i}>
            <dt>{label}</dt>
            <dd>{text}</dd>
          </div>
        ))}
      </dl>
      {!slot && (
        <>
          <header>Wallet balances</header>
          <p>
            {p.balancesReady === false ||
            p.source === "gated" ||
            p.source === "stopped" ? (
              "Pending"
            ) : (
              <>
                {value(units(p.solBalanceLamports))} ·{" "}
                {value(units(p.satBalanceAtoms), "WENSAT")} ·{" "}
                {value(units(p.btcBalanceAtoms), "BTC")}
              </>
            )}
          </p>
          <header>Available to claim now · all rounds</header>
          <p>
            {value(ready.sol)} · {value(ready.sat, "WENSAT")} ·{" "}
            {value(ready.btc, "BTC")}
          </p>
          {staking?.cluster === p.cluster &&
            staking.walletId === p.walletId && (
              <dl>
                <div>
                  <dt>Active stake</dt>
                  <dd>{value(units(staking.userActiveSatAtoms), "WENSAT")}</dd>
                </div>
                <div>
                  <dt>Pending stake</dt>
                  <dd>{value(units(staking.userPendingSatAtoms), "WENSAT")}</dd>
                </div>
                <div>
                  <dt>Staking claimable</dt>
                  <dd>{value(units(staking.claimableBtcAtoms), "BTC")}</dd>
                </div>
              </dl>
            )}
        </>
      )}
    </details>
  );
}
