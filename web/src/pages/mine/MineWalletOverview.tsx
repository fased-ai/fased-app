import { useEffect, useState } from "react";
import { Dialog } from "../../components/shared";
import type { SolanaWallet } from "../../wallets";
import type { UniversalTask } from "../../tasks";
import {
  fetchMiningPortfolio,
  miningTaskScope,
  type PortfolioResponse,
} from "../../wen-mining";
import { claimSummary, walletRoundHistory } from "./mine-round-history";
import {
  combineStatements,
  comparisonStatement,
  units,
  type ComparisonStatement,
} from "./mine-accounting";
import { formatRetailAmount } from "./mine-format";

// Sum per wallet first. The same slot in two wallets represents two positions.
export function recordedTotals(p: PortfolioResponse, beforeSlot: number) {
  const rounds = walletRoundHistory(p, beforeSlot);
  return rounds
    .filter(
      (r) =>
        r.roundSlot < beforeSlot &&
        r.committedLamports > 0n &&
        (r.archive !== undefined || r.solReturnLamports > 0n),
    )
    .reduce(
      (a, r) => ({
        count: a.count + 1,
        stake: a.stake + r.committedLamports,
        returned: a.returned + r.solReturnLamports,
        sat: a.sat + r.satAwardedAtoms,
        btc: a.btc + r.btcAcquiredAtoms,
      }),
      { count: 0, stake: 0n, returned: 0n, sat: 0n, btc: 0n },
    );
}
type OverviewRow = {
  statement?: ComparisonStatement;
  satBalance?: bigint | null;
  btcBalance?: bigint | null;
  history: ReturnType<typeof recordedTotals>;
  wallet: SolanaWallet;
  balance: bigint;
  claims: ReturnType<typeof claimSummary>;
};
export function MineWalletOverview({
  replay,
  beforeSlot,
  wallets,
  cluster,
  core,
  tasks,
  onSelect,
  onClose,
}: {
  wallets: SolanaWallet[];
  cluster: string;
  beforeSlot: number;
  replay?: { label: string; rates: ReadonlyMap<number, number> };
  core: Parameters<typeof fetchMiningPortfolio>[0];
  tasks: UniversalTask[];
  onSelect: (id: string) => void;
  onClose: () => void;
}) {
  const [snapshot] = useState(() => ({
    wallets,
    cluster,
    core,
    beforeSlot,
    replay,
  }));
  const [rows, setRows] = useState<OverviewRow[]>([]);
  const [checked, setChecked] = useState(0);
  useEffect(() => {
    let disposed = false;
    async function read() {
      const seen = new Set<string>();
      for (const [i, w] of snapshot.wallets.entries()) {
        if (disposed) return;
        try {
          if (seen.has(w.publicKey)) continue;
          const p = await fetchMiningPortfolio(
            snapshot.core,
            snapshot.cluster,
            w.id,
          );
          if (disposed) return;
          if (
            p.walletId !== w.id ||
            p.cluster !== snapshot.cluster ||
            p.walletPublicKey !== w.publicKey ||
            p.balancesReady === false ||
            p.source === "gated" ||
            p.source === "stopped" ||
            units(p.solBalanceLamports) === null
          )
            continue;
          seen.add(w.publicKey);
          const row = {
            history: recordedTotals(p, snapshot.beforeSlot),
            wallet: w,
            balance: units(p.solBalanceLamports)!,
            satBalance: units(p.satBalanceAtoms),
            btcBalance: units(p.btcBalanceAtoms),
            statement: comparisonStatement(
              p,
              snapshot.beforeSlot,
              snapshot.replay?.rates,
            ),
            claims: claimSummary(p.claimItems ?? []),
          };
          setRows((prev) => [...prev, row]);
        } catch {
          /* Unavailable balances stay outside totals. */
        } finally {
          if (!disposed) setChecked(i + 1);
        }
      }
    }
    void read();
    return () => {
      disposed = true;
    };
  }, [snapshot]);
  return (
    <Dialog
      title={snapshot.replay ? "Backtest vs wallet results" : "Mining wallets"}
      wide
      className="mine-dialog"
      onClose={onClose}
    >
      <div className="mine-modal-form mine-wallet-overview">
        <div role="status">
          {snapshot.cluster} · {rows.length} of {snapshot.wallets.length}{" "}
          wallets ·{" "}
          {checked < snapshot.wallets.length
            ? "Checking…"
            : rows.length === snapshot.wallets.length
              ? "Snapshot"
              : "Partial totals"}
        </div>
        {snapshot.replay && (
          <small>
            {snapshot.replay.label} · {snapshot.replay.rates.size} simulated
            rounds
          </small>
        )}
        <WalletComparison
          comparing={!!snapshot.replay}
          rows={rows}
          members={snapshot.wallets}
          checked={checked}
          onSelect={onSelect}
          wallets={wallets}
          tasks={tasks}
          cluster={cluster}
        />
      </div>
    </Dialog>
  );
}

type Amounts = Omit<OverviewRow, "wallet" | "claims"> & {
  claims: Pick<OverviewRow["claims"], "sol" | "sat" | "btc">;
};

function change(history: Amounts["history"]) {
  const delta = history.returned - history.stake;
  return (
    (delta < 0n ? "−" : delta > 0n ? "+" : "") +
    formatRetailAmount(delta < 0n ? -delta : delta, 9)
  );
}

export function WalletComparison({
  comparing = false,
  rows,
  members,
  wallets,
  tasks,
  cluster,
  checked,
  onSelect,
}: {
  comparing?: boolean;
  rows: OverviewRow[];
  members: SolanaWallet[];
  wallets: SolanaWallet[];
  tasks: UniversalTask[];
  cluster: string;
  checked: number;
  onSelect: (id: string) => void;
}) {
  const total: Amounts = {
    balance: 0n,
    history: { count: 0, stake: 0n, returned: 0n, sat: 0n, btc: 0n },
    claims: { sol: 0n, sat: 0n, btc: 0n },
  };
  const statements = rows.flatMap((r) => (r.statement ? [r.statement] : []));
  if (statements.length === rows.length)
    total.statement = combineStatements(statements);
  for (const k of ["satBalance", "btcBalance"] as const) {
    total[k] = rows.every((r) => r[k] != null)
      ? rows.reduce((a, r) => a + r[k]!, 0n)
      : null;
  }
  const byId = new Map(rows.map((r) => [r.wallet.id, r]));
  for (const r of rows) {
    total.balance += r.balance;
    total.history.count += r.history.count;
    for (const k of ["stake", "returned", "sat", "btc"] as const)
      total.history[k] += r.history[k];
    for (const k of ["sol", "sat", "btc"] as const)
      total.claims[k] += r.claims[k];
  }
  const metrics: [string, (r: Amounts) => string | number | null][] = [
    ["Balance · SOL", (r) => formatRetailAmount(r.balance, 9)],
    ["Balance · WENSAT", (r) => formatRetailAmount(r.satBalance, 9) ?? "—"],
    ["Balance · BTC", (r) => formatRetailAmount(r.btcBalance, 8) ?? "—"],
    ["Positions", (r) => r.history.count],
    ["Allocated · SOL", (r) => formatRetailAmount(r.history.stake, 9)],
    ["Returned · SOL", (r) => formatRetailAmount(r.history.returned, 9)],
    ["Change · SOL", (r) => change(r.history)],
    ["WENSAT awarded", (r) => formatRetailAmount(r.history.sat, 9)],
    ["BTC awarded", (r) => formatRetailAmount(r.history.btc, 8)],
  ];
  const pending = Object.values(total.claims).some((amount) => amount > 0n);
  for (const [k, asset, decimals] of [
    ["sol", "SOL", 9],
    ["sat", "WENSAT", 9],
    ["btc", "BTC", 8],
  ] as const) {
    if (total.claims[k] > 0n)
      metrics.push([
        asset + " claimable",
        (r) => formatRetailAmount(r.claims[k], decimals),
      ]);
  }
  if (comparing) metrics.length = 0;
  if (statements.length) {
    const amount = (n: bigint | undefined, d = 9) =>
      n === undefined
        ? "—"
        : (n < 0n ? "−" : "") + formatRetailAmount(n < 0n ? -n : n, d);
    metrics.push(
      ["Verified positions", (r) => r.statement?.matched ?? "—"],
      ["Unresolved rounds", (r) => r.statement?.unresolved ?? "—"],
      ["Failed transactions", (r) => r.statement?.failed ?? "—"],
    );
    if (comparing) {
      for (const [i, letter] of [..."ABCDE"].entries())
        metrics.push([
          "Actual " + letter + " · SOL",
          (r) => amount(r.statement?.allocations[i]),
        ]);
      metrics.push([
        "Simulated return · SOL",
        (r) =>
          r.statement?.matched ? "≈ " + amount(r.statement.estimated) : "—",
      ]);
    }
    metrics.push(
      ["Verified stake · SOL", (r) => amount(r.statement?.principal)],
      ["Verified return · SOL", (r) => amount(r.statement?.returned)],
      ["Included fallback · SOL", (r) => amount(r.statement?.fallback)],
      ["Network fees · SOL", (r) => amount(r.statement?.fees)],
      [
        "Net after fees · SOL",
        (r) =>
          r.statement && (r.statement.matched || r.statement.failed)
            ? amount(r.statement.net)
            : "—",
      ],
      ["Rent deposited · SOL", (r) => amount(r.statement?.deposited)],
      ["Rent refunded · SOL", (r) => amount(r.statement?.refunded)],
      ["WENSAT credited", (r) => amount(r.statement?.sat)],
      ["BTC credited", (r) => amount(r.statement?.btc, 8)],
    );
  }
  return (
    <>
      <div
        className="mine-wallet-scroll"
        tabIndex={0}
        role="region"
        aria-label="Compare mining wallets"
      >
        <table aria-label="Mining balances and recorded positions">
          <thead>
            <tr>
              <th scope="col">Wallet</th>
              <th scope="col">
                {rows.length === members.length ? "Total" : "Subtotal"}
              </th>
              {members.map((w, i) => {
                const active = tasks.filter(
                  (t) =>
                    t.status === "active" &&
                    miningTaskScope(
                      t.executionBinding,
                      cluster,
                      w.id,
                      w.handle,
                    ) === "selected",
                ).length;
                const available = byId.has(w.id);
                return (
                  <th scope="col" key={w.id}>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      disabled={
                        !wallets.some(
                          (v) => v.id === w.id && v.publicKey === w.publicKey,
                        )
                      }
                      onClick={() => onSelect(w.id)}
                      title={w.name + " · …" + w.publicKey.slice(-5)}
                    >
                      <span>{w.name}</span>
                      <small>…{w.publicKey.slice(-5)}</small>
                    </button>
                    {!available ? (
                      <small>{checked > i ? "Unavailable" : "Checking…"}</small>
                    ) : (
                      active > 0 && (
                        <small>
                          {active} active {active === 1 ? "task" : "tasks"}
                        </small>
                      )
                    )}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {metrics.map(([label, read]) => (
              <tr key={label}>
                <th scope="row">{label}</th>
                <td>{rows.length ? read(total) : "—"}</td>
                {members.map((w) => {
                  const r = byId.get(w.id);
                  return <td key={w.id}>{r ? read(r) : "—"}</td>;
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <small>
        {comparing
          ? "Only rounds entered by the simulation are compared. Estimated returns use each wallet’s actual stake before fees. Actual allocations may differ."
          : "Recorded change includes paid fallback before fees."}{" "}
        Verified figures exclude unresolved rounds. Net includes failed
        transaction fees and excludes rent.
        {!comparing &&
          !pending &&
          rows.length > 0 &&
          rows.length === members.length &&
          " No pending mining claims."}
      </small>
    </>
  );
}
