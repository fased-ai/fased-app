import { useMemo, useState } from "react";
import type {
  PortfolioResponse,
  MiningLifecycleStatus,
  RoundTelemetry,
  SelfKeeperStatus,
} from "../../wen-mining";
import type { SolanaWallet } from "../../wallets";
import { walletStatement } from "./mine-accounting";
import { formatSolHuman } from "./mine-format";

// Only commits with an explicit binding identify a task. Shared transfers
// and later keeper actions stay at wallet/round level.
export function executionGroups(p: PortfolioResponse) {
  const groups = new Map<
    string,
    {
      round: number;
      task: string;
      strategy: Set<string>;
      confirmed: bigint;
      failed: number;
      pending: number;
      legs: number;
    }
  >();
  for (const h of p.history ?? []) {
    if (
      h.walletId !== p.walletId ||
      h.cluster !== p.cluster ||
      h.kind !== "commit"
    )
      continue;
    const task = h.miningTaskId || "";
    const key = JSON.stringify([task, h.roundSlot]);
    const row = groups.get(key) ?? {
      round: h.roundSlot,
      task,
      strategy: new Set<string>(),
      confirmed: 0n,
      failed: 0,
      pending: 0,
      legs: 0,
    };
    if (h.strategyId) row.strategy.add(h.strategyId);
    const n = Math.round((h.amountSol ?? 0) * 1e9);
    if (h.status === "failed") row.failed++;
    else if (h.status === "confirmed" && Number.isSafeInteger(n) && n > 0) {
      row.confirmed += BigInt(n);
      row.legs++;
    } else row.pending++;
    groups.set(key, row);
  }
  return [...groups.values()].sort((a, b) => b.round - a.round);
}

export function ExecutionJournal({
  portfolio,
  label,
  open,
}: {
  portfolio: PortfolioResponse;
  label: string;
  open: (round: number) => void;
}) {
  const rows = useMemo(() => executionGroups(portfolio), [portfolio]);
  const [filter, setFilter] = useState("");
  if (!rows.length) return null;
  const tasks = [...new Set(rows.map((r) => r.task))];
  return (
    <details className="mine-trace">
      <summary>{label} · Execution by task and round</summary>
      <select
        aria-label="Filter execution by task"
        value={filter}
        onChange={(e) => setFilter(e.target.value)}
      >
        <option value="">All tasks</option>
        {tasks.map((task) => (
          <option key={task} value={"task:" + task}>
            {task || "No task ID"}
          </option>
        ))}
      </select>
      {rows
        .filter((r) => !filter || filter === "task:" + r.task)
        .map((r) => (
          <div className="mine-member-line" key={r.round + ":" + r.task}>
            <span title={r.task}>
              {r.task ? r.task.slice(-10) : "No task ID"} ·{" "}
              {[...r.strategy].join(", ") || "—"}
            </span>
            <span>
              {r.legs && (r.failed || r.pending)
                ? "Partial"
                : r.pending
                  ? "Pending"
                  : r.failed
                    ? "Failed"
                    : "Confirmed"}{" "}
              · {formatSolHuman(r.confirmed)} SOL
            </span>
            <button
              type="button"
              className="wrx-table-cta"
              onClick={() => open(r.round)}
            >
              #{r.round} · Wallet log
            </button>
          </div>
        ))}
      <small>
        Confirmed principal in the local log. Failed and pending entries are
        excluded. Shared payments are shown by wallet and round.
      </small>
    </details>
  );
}

const time = (ms?: number) =>
  ms && ms > 0 ? new Date(ms).toLocaleString() : "—";
export function MineReadiness({
  wallet,
  portfolio,
  round,
  lifecycle,
  keeper,
  signer,
  age,
  stale,
  feed,
  quota,
  ends,
  historyOK,
  refreshing,
  tasksOK,
}: {
  wallet: SolanaWallet;
  portfolio: PortfolioResponse | null;
  round?: RoundTelemetry | null;
  lifecycle?: MiningLifecycleStatus | null;
  keeper?: SelfKeeperStatus | null;
  signer: string;
  age: number | null;
  stale: boolean;
  feed: string;
  quota?: { creditsToday: number; dailyCreditBudget?: number } | null;
  ends: number;
  historyOK: boolean;
  refreshing: boolean;
  tasksOK: boolean;
}) {
  const rows = useMemo(
    () => (portfolio ? walletStatement(portfolio) : []),
    [portfolio],
  );
  const pending = new Set(
    (portfolio?.history ?? [])
      .filter(
        (h) =>
          h.walletId === wallet.id &&
          !["confirmed", "failed"].includes(h.status),
      )
      .map((h) => h.txSignature || h.id),
  );
  const archived = portfolio?.archivedRounds ?? [];
  const last = Math.max(
    0,
    ...archived.map((a) => a.receiptTiming?.writeAtMs ?? 0),
  );
  const lastSettled = rows.find((r) => r.amounts);
  const rpc = wallet.rpc;
  const traffic = keeper?.traffic;
  return (
    <details className="mine-trace">
      <summary>
        {wallet.name} ·{" "}
        {refreshing
          ? "Refreshing history"
          : historyOK
            ? "History loaded"
            : "History unavailable"}{" "}
        · #{round?.roundSlot ?? "—"}{" "}
        {ends > 60 && (
          <>
            {" "}
            · Commit by {new Date((ends - 60) * 1000).toLocaleTimeString()} ·
            Reveal by {new Date((ends - 30) * 1000).toLocaleTimeString()}
          </>
        )}
      </summary>
      <p>
        Signer {signer} · Tasks {tasksOK ? "loaded" : "unavailable"} · Keeper{" "}
        {keeper?.running ? "running" : "unavailable"} · Last sweep{" "}
        {time((keeper?.lastSweepAt ?? 0) * 1000)}
      </p>
      <p>
        RPC {lifecycle?.rpcVerified ? "verified" : "unverified"} ·{" "}
        {lifecycle?.rpcHost || rpc?.host || "—"} · Last probe{" "}
        {rpc?.latencyMs != null ? rpc.latencyMs + " ms" : "—"} ·{" "}
        {lifecycle?.usingPublicFallback
          ? "Public fallback active"
          : rpc?.fallbackHost
            ? "Backup configured"
            : "Backup unknown"}{" "}
        · App RPC credits today{" "}
        {quota
          ? quota.creditsToday + " / " + (quota.dailyCreditBudget || "—")
          : "—"}
      </p>
      {traffic && traffic.since > 0 && (
        <details>
          <summary>
            All mining wallets · {traffic.attempts} RPC attempts since{" "}
            {time(traffic.since * 1000)}
          </summary>
          <p>
            Helius {traffic.heliusAttempts} · Other providers{" "}
            {traffic.attempts - traffic.heliusAttempts - traffic.unattributed}
            {traffic.unattributed > 0 && (
              <> · Unknown provider {traffic.unattributed}</>
            )}{" "}
            · {traffic.retries} recorded retries
          </p>
          <p>
            Estimated credits {traffic.credits} · Helius {traffic.heliusCredits}{" "}
            · Other {traffic.credits - traffic.heliusCredits}
          </p>
          <p>
            WebSocket payloads · Received {traffic.wsIn} ({traffic.wsBytesIn}{" "}
            bytes) · Sent {traffic.wsOut} ({traffic.wsBytesOut} bytes)
          </p>
          <small>
            Includes background reads since startup. WebSocket billing is
            unknown.
          </small>
        </details>
      )}
      <p>
        Chart {feed || "—"} · {stale ? "Stale" : "Last update"}{" "}
        {age === null
          ? "unknown"
          : Math.max(0, Math.floor((Date.now() - age) / 1000)) + "s ago"}{" "}
        · Settlement oracle{" "}
        {round?.oracleHealthy === undefined
          ? "unknown"
          : round.oracleHealthy
            ? "healthy"
            : "degraded"}
      </p>
      <p>
        Pending transactions {historyOK ? pending.size : "—"} · Unresolved
        receipts{" "}
        {historyOK
          ? rows.filter((r) => r.pending || (r.roundSlot > 0 && r.net === null))
              .length
          : "—"}{" "}
        · Last settled {lastSettled ? "#" + lastSettled.roundSlot : "—"} · Last
        archive write {time(last)}
      </p>
    </details>
  );
}
