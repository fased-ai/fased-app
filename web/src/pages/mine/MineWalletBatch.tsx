import {
  fetchFunding,
  useFunding,
  fundingStatus,
  fundingNotice,
  FundingLine,
} from "./mine-funding";
import { useEffect, useMemo, useState } from "react";
import { combinedScenarios, OutcomeTable } from "./MineOutcome";
import { Dialog } from "../../components/shared";
import type { SolanaWallet } from "../../wallets";
import { MineAllocationFit } from "./MineAllocationFit";
import {
  computeMiningBudget,
  parseDecimalToLamports,
  suggestAllocation,
} from "./mine-budget";
import { listWallets } from "../../wallets";
import { listUniversalTasks } from "../../tasks";
import { networkWallets } from "./mine-network";
import {
  filterRoleMiningWallets,
  fetchMiningPortfolio,
  fetchMiningStatus,
  miningTaskScope,
  listMiningActivity,
  type SessionRecord,
  type WalletRoundProgress,
  type RoundTelemetry,
} from "../../wen-mining";
import { formatRetailAmount } from "./mine-format";
import { bigStr } from "./mine-round-history";

// Never share a grant between members. The server resolves the signer
// wallet again and requires a matching policy before storing the session.
export function sessionPolicyHash(
  w: SolanaWallet | undefined | null,
  cluster: string,
) {
  const p = w?.policy;
  return cluster === "devnet" &&
    w?.role === "mining" &&
    w.custody === "native_signer" &&
    p?.mining?.cluster === cluster &&
    p.mining.allowPasswordlessSessions &&
    p.approvalMode === "bounded_auto" &&
    !p.frozen &&
    !p.draining &&
    !p.archived
    ? p.policyHash || undefined
    : undefined;
}

// A missing grant must never become an automatic session on a different wallet.
export function sessionWalletBinding(
  w: SolanaWallet | undefined,
  cluster: string,
) {
  if (
    !w ||
    !w.id ||
    !cluster ||
    !filterRoleMiningWallets([w], cluster).length ||
    w.policy?.mining?.cluster !== cluster ||
    w.policy.frozen ||
    w.policy.draining
  )
    throw Error("Mining wallet changed. Review the wallet and network again.");
  return {
    walletId: w.id,
    walletHandle: w.handle,
    cluster,
    sessionPolicyHash: sessionPolicyHash(w, cluster),
    autoClaim: !!w.policy.mining.autoClaim,
  };
}

export type BatchMember = {
  id: string;
  name: string;
  publicKey: string;
  policyHash: string;
  deposit: bigint;
  perRound: bigint;
  error?: string;
};
// Mirrors the mining signer's 10,000 lamport estimate. The signer checks live caps again.
function walletBudgetIssue(w: SolanaWallet, deposit: bigint, perRound: bigint) {
  const p = w.policy;
  if (p.frozen || p.draining || p.archived) return "Unavailable";
  if (p.approvalMode !== "bounded_auto") return "Requires bounded auto";
  const m = p.mining;
  if (!m || !p.policyHash || m.cluster !== "devnet")
    return "Missing Devnet policy";
  if (
    deposit > BigInt(Number.MAX_SAFE_INTEGER) ||
    BigInt(Math.round((Number(deposit) / 1e9) * 1e9)) !== deposit ||
    BigInt(Math.round((Number(perRound) / 1e9) * 1e9)) !== perRound
  )
    return "Amount cannot be represented exactly";
  const cost = perRound + 10000n;
  if (cost > bigStr(p.solCap?.maxPerTxRaw))
    return "No room for transaction fees";
  if (perRound > bigStr(m.maxSolPerRoundLamports)) return "Over round limit";
  const reserved =
    bigStr(w.dailySpentLamports) + bigStr(w.dailyReservedLamports);
  const daily = bigStr(p.solCap?.maxDailyRaw);
  const miningDaily = bigStr(m.maxDailySolLamports);
  if (
    (daily === 0n && miningDaily === 0n) ||
    (daily > 0n && reserved + cost > daily) ||
    (miningDaily > 0n && reserved + cost > miningDaily)
  )
    return "Over remaining daily limit";
}
export function planWallets(
  wallets: SolanaWallet[],
  amount: string,
  split: boolean,
  weights: number[],
  rounds: number,
  consecutive: boolean,
) {
  const total = parseDecimalToLamports(amount) ?? 0n;
  const count = BigInt(wallets.length || 1);
  if (
    new Set(wallets.map((w) => w.publicKey)).size !== wallets.length ||
    new Set(wallets.map((w) => w.id)).size !== wallets.length ||
    wallets.some((w) => !w.publicKey) ||
    weights.length !== 5 ||
    weights.some((v) => !Number.isInteger(v) || v < 0) ||
    weights.reduce((a, b) => a + b, 0) !== 10000
  )
    return [];
  return wallets.map((w, i): BatchMember => {
    const deposit = split
      ? total / count + (BigInt(i) < total % count ? 1n : 0n)
      : total;
    const b = computeMiningBudget({
      depositInput:
        deposit / 1000000000n +
        "." +
        (deposit % 1000000000n).toString().padStart(9, "0"),
      roundsCount: rounds,
      weightsBps: weights,
      consecutive,
    });
    const p = w.policy;
    const perRound = b.perRoundLamports;
    const error = b.valid
      ? walletBudgetIssue(w, deposit, perRound)
      : b.depositLamports > 0n && b.depositLamports < b.minPerRoundLamports
        ? "Below 0.01 SOL per selected range"
        : (b.error ?? "Invalid allocation");
    return {
      id: w.id,
      name: w.name,
      publicKey: w.publicKey,
      policyHash: p.policyHash,
      deposit,
      perRound,
      error,
    };
  });
}
export function reviewedBatchWeights(
  members: BatchMember[],
  draft: number[],
  rounds: number,
  adjusted?: number[],
) {
  if (!adjusted) return draft;
  const smallest = members.reduce(
    (min, r) => (r.deposit < min ? r.deposit : min),
    members[0]?.deposit ?? 0n,
  );
  const fit = suggestAllocation(draft, smallest, rounds);
  if (
    !fit ||
    adjusted.length !== 5 ||
    !fit.weights.every((w, i) => w === adjusted[i]) ||
    members.some((m) => m.perRound !== m.deposit / BigInt(rounds))
  )
    throw Error("Review the wallet split again.");
  return fit.weights;
}

// Keep the exact reviewed order, amounts and policy pins. Never infer
// eligibility for resubmission from an error message or a refreshed wallet list.
export function remainingBatch(
  members: BatchMember[],
  attempted: number,
  adjusted?: number[],
) {
  const index = attempted + 1;
  if (!Number.isInteger(attempted) || attempted < 0 || index >= members.length)
    return null;
  return { members, adjusted, index };
}

export function MineWalletBatch({
  core,
  wallets,
  initial,
  round,
  amount,
  weights: draftWeights,
  slots,
  consecutive,
  onClose,
  onSchedule,
  continuation,
  reviewChanged = false,
  busy,
  results,
}: {
  core: Parameters<typeof fetchFunding>[0];
  wallets: SolanaWallet[];
  initial: string;
  round?: RoundTelemetry;
  amount: string;
  weights: number[];
  slots: number[];
  consecutive: boolean;
  onClose: () => void;
  onSchedule: (
    members: BatchMember[],
    adjusted?: number[],
    index?: number,
  ) => void;
  continuation?: ReturnType<typeof remainingBatch>;
  reviewChanged?: boolean;
  busy: boolean;
  results: Record<string, string>;
}) {
  const [ids, setIds] = useState([initial]);
  const [split, setSplit] = useState(false);
  const [adjustment, setAdjustment] = useState<{
    scope: string;
    weights: number[];
  } | null>(null);
  const scope = JSON.stringify([ids, split, amount, slots, draftWeights]);
  const override = adjustment?.scope === scope ? adjustment.weights : undefined;
  const weights = override ?? draftWeights;
  const selected = ids
    .map((id) => wallets.find((w) => w.id === id))
    .filter((w): w is SolanaWallet => !!w);
  const rows = planWallets(
    selected,
    amount,
    split,
    weights,
    slots.length,
    consecutive,
  );
  const estimates = useFunding(
    core,
    "devnet",
    reviewChanged ? [] : selected.map((w) => w.id),
    slots[0],
    weights.filter((w) => w > 0).length,
    slots.length,
  );
  const total = rows.reduce((n, r) => n + r.deposit, 0n);
  const smallest = rows.reduce(
    (min, r) => (r.deposit < min ? r.deposit : min),
    total,
  );
  const summary =
    rows.length +
    " " +
    (rows.length === 1 ? "wallet" : "wallets") +
    " · " +
    formatRetailAmount(total, 9) +
    " SOL";
  const scenarios =
    round &&
    rows.length === ids.length &&
    rows.length > 0 &&
    !rows.some((r) => r.error)
      ? combinedScenarios(
          rows,
          weights,
          slots.length,
          round.innerBps ?? 5,
          round.outerBps ?? 20,
        )
      : [];
  const flat = scenarios.find((s) => s.bp === 0);
  const costs = rows.map((r) => estimates[r.id]);
  const totalCost = (field: "fees" | "rent") =>
    costs.every((q) => typeof q === "object")
      ? formatRetailAmount(
          costs.reduce(
            (sum, q) => sum + (typeof q === "object" ? q[field] : 0n),
            0n,
          ),
          9,
        )
      : null;
  const locked = reviewChanged || busy || Object.keys(results).length > 0;
  const ordered = useMemo(
    () => [...wallets].sort((a, b) => a.name.localeCompare(b.name)),
    [wallets],
  );
  return (
    <Dialog
      title="Mine with multiple wallets"
      className="mine-dialog"
      onClose={() => {
        if (!busy) onClose();
      }}
    >
      <div className="mine-modal-form">
        <div>
          Devnet · {slots.map((s) => "#" + s).join(", ")} · A–E{" "}
          {weights.map((w) => w / 100 + "%").join(" / ")}
        </div>
        <label>
          Allocation
          <select
            className="mine-modal-input"
            disabled={locked}
            value={split ? "split" : "each"}
            onChange={(e) => {
              setAdjustment(null);
              setSplit(e.target.value === "split");
            }}
          >
            <option value="each">{amount} SOL per wallet</option>
            <option value="split">Split {amount} SOL equally</option>
          </select>
        </label>
        {override ? (
          <div className="mine-fit-actions">
            <span>Adjusted for this batch</span>
            <button
              type="button"
              disabled={locked}
              onClick={() => setAdjustment(null)}
            >
              Reset split
            </button>
          </div>
        ) : (
          rows.length === ids.length &&
          rows.length >= 2 &&
          rows.some((r) => r.error) && (
            <MineAllocationFit
              batch
              weights={draftWeights}
              deposit={smallest}
              rounds={slots.length}
              disabled={locked}
              onApply={(next) => setAdjustment({ scope, weights: next })}
            />
          )
        )}
        {ordered.map((w) => {
          const row = rows.find((r) => r.id === w.id);
          return (
            <label key={w.id} className="mine-batch-row">
              <input
                type="checkbox"
                checked={ids.includes(w.id)}
                disabled={locked}
                onChange={(e) => {
                  setAdjustment(null);
                  setIds(
                    e.target.checked
                      ? [...ids, w.id]
                      : ids.filter((id) => id !== w.id),
                  );
                }}
              />
              <span>
                {w.name} · …{w.publicKey.slice(-5)}
                <small style={{ display: "block" }}>
                  {sessionPolicyHash(w, "devnet")
                    ? "Passwordless"
                    : "Owner confirmation"}
                </small>
              </span>
              <strong>
                {row ? formatRetailAmount(row.deposit, 9) + " SOL" : ""}
              </strong>
              {row && (
                <FundingLine
                  status={fundingStatus(estimates[w.id], row.deposit)}
                />
              )}
              {row && (
                <small>
                  {results[w.id] ||
                    row.error ||
                    formatRetailAmount(row.perRound, 9) + " SOL / round"}
                </small>
              )}
            </label>
          );
        })}
        <strong>{summary} total deposit</strong>
        {flat && (
          <details className="mine-batch-outcomes">
            <summary>
              Flat BTC · {flat.back} SOL returned · −{flat.deduction} SOL
            </summary>
            {rows.map((row) => {
              const member = combinedScenarios(
                [row],
                weights,
                slots.length,
                round?.innerBps ?? 5,
                round?.outerBps ?? 20,
              ).find((s) => s.bp === 0);
              return (
                member && (
                  <div key={row.id}>
                    {selected.find((w) => w.id === row.id)?.name} ·{" "}
                    {member.back} SOL returned · −{member.deduction} SOL
                  </div>
                )
              );
            })}
            <div>
              Estimated fees {totalCost("fees") ?? "—"} SOL · Rent{" "}
              {totalCost("rent") ?? "—"} SOL
            </div>
            <OutcomeTable rows={scenarios} />
            <small>
              All {rows.length} wallets across {slots.length} rounds, assuming
              the same move each time. Turnover can reuse returned SOL. Excludes
              fees, rent, refunds and rewards.
            </small>
          </details>
        )}
        <small>
          Wallets start separately. If one fails, check Active before retrying.
        </small>
        {rows.length !== ids.length && (
          <p role="alert">Wallet selection changed. Reopen the review.</p>
        )}
        {reviewChanged ? (
          <p role="alert">
            Review expired. Check Active before reopening the schedule.
          </p>
        ) : (
          <button
            type="button"
            className="wrx-primary"
            disabled={
              locked ||
              rows.length < 2 ||
              rows.length !== ids.length ||
              !slots.length ||
              rows.some(
                (r) =>
                  !!r.error ||
                  fundingStatus(estimates[r.id], r.deposit).blocked,
              )
            }
            onClick={() => onSchedule(rows, override)}
          >
            Schedule {summary}
          </button>
        )}
        {!reviewChanged && continuation && (
          <button
            type="button"
            className="wrx-primary"
            disabled={
              busy ||
              rows.length !== ids.length ||
              continuation.members
                .slice(continuation.index)
                .some(
                  (m) =>
                    results[m.id] !== "Not started" ||
                    fundingStatus(estimates[m.id], m.deposit).blocked,
                )
            }
            onClick={() =>
              onSchedule(
                continuation.members,
                continuation.adjusted,
                continuation.index,
              )
            }
          >
            Continue unstarted wallets (
            {continuation.members.length - continuation.index})
          </button>
        )}
        <div role="status">
          {Object.entries(results).map(
            ([id, msg]) =>
              !rows.some((r) => r.id === id) && <p key={id}>{msg}</p>,
          )}
        </div>
      </div>
    </Dialog>
  );
}

export function executionStatus(row: WalletRoundProgress, entrySlot: number) {
  if (row.roundSlot !== entrySlot && row.roundSlot !== entrySlot - 1) return "";
  const parts: string[] = [];
  if (row.pending) parts.push(`${row.pending} pending`);
  if (row.committed) {
    if (row.revealed > 0)
      parts.push(`${row.revealed}/${row.committed} revealed`);
    else parts.push(`${row.committed} committed`);
  }
  return parts.length ? `#${row.roundSlot} · ${parts.join(" · ")}` : "";
}

export function sessionExecutionStatus(
  s: SessionRecord,
  entrySlot: number,
  hasEntries: boolean,
) {
  const notice = fundingNotice(s, entrySlot);
  if (["closed", "cancelled", "completed", "stopped"].includes(s.status))
    return notice;
  return [
    s.status,
    s.roundsCount ? `${s.roundsPlayed}/${s.roundsCount}` : "",
    notice || (!hasEntries ? s.lastDecision : ""),
  ]
    .filter(Boolean)
    .join(" · ");
}

export function MineWalletActivity({
  core,
  wallets,
  selected,
  cluster,
  entrySlot,
  onSelect,
  refresh,
}: {
  core: Parameters<typeof listMiningActivity>[0];
  wallets: SolanaWallet[];
  selected: string;
  cluster: string;
  entrySlot: number;
  onSelect: (id: string) => void;
  refresh: string;
}) {
  type Snapshot = Awaited<ReturnType<typeof listMiningActivity>>;
  const [data, setData] = useState<Snapshot | null>();
  useEffect(() => {
    if (!Number.isSafeInteger(entrySlot) || entrySlot < 1) return;
    let closed = false;
    let timer: number | undefined;
    async function read() {
      try {
        const snapshot = await listMiningActivity(core, cluster, entrySlot);
        if (!closed) setData(snapshot);
      } catch {
        if (!closed) setData(null);
      }
      if (!closed) timer = window.setTimeout(read, 15000);
    }
    void read();
    return () => {
      closed = true;
      window.clearTimeout(timer);
    };
  }, [cluster, core.request, entrySlot, refresh]);
  if (!entrySlot || data === undefined) return null;
  if (data === null)
    return (
      <small role="status">
        Session status unavailable. Check wallets before retrying.
      </small>
    );
  const rows = wallets.map((wallet) => {
    const entries = data.activity
      .filter((a) => a.walletId === wallet.id)
      .map((a) => executionStatus(a, entrySlot))
      .filter(Boolean);
    const schedules = data.sessions
      .filter((s) => s.cluster === cluster && s.walletId === wallet.id)
      .map((s) => sessionExecutionStatus(s, entrySlot, entries.length > 0))
      .filter(Boolean);
    return { wallet, status: [...entries, ...schedules].join(" / ") };
  });
  if (!rows.some((r) => r.status)) return null;
  return (
    <div className="mine-wallet-activity" aria-label="Wallet execution status">
      {rows.map(({ wallet, status }) => (
        <button
          type="button"
          key={wallet.id}
          aria-pressed={selected === wallet.id}
          onClick={() => onSelect(wallet.id)}
        >
          <strong>{wallet.name}</strong> {status || "Idle"}
        </button>
      ))}
    </div>
  );
}

export async function checkWalletBatch(
  core: Parameters<typeof listUniversalTasks>[0],
  members: BatchMember[],
  slots: number[],
  round: RoundTelemetry,
  strategy: string,
  onCheck: (member: BatchMember) => void,
  mark: (id: string, msg: string) => void,
  legs = 5,
) {
  const cluster = "devnet";
  const fresh = networkWallets((await listWallets(core)).wallets, cluster);
  const tasks = await listUniversalTasks(core, {
    goal: "mining",
    status: "active",
    limit: 200,
  });
  if (tasks.length >= 200)
    throw Error("Task list incomplete. Review active tasks first.");
  for (const member of members) {
    onCheck(member);
    const w = fresh.find((x) => x.id === member.id);
    if (
      !w ||
      w.publicKey !== member.publicKey ||
      w.policy.policyHash !== member.policyHash ||
      w.policy.draining ||
      w.policy.frozen ||
      w.policy.archived
    )
      throw Error("Wallet or policy changed.");
    const issue = walletBudgetIssue(w, member.deposit, member.perRound);
    if (issue) throw Error(issue);
    const allowed = w.policy.mining?.allowedStrategies;
    if (
      allowed?.length &&
      !allowed.some(
        (id) => id.replaceAll("_", "-") === strategy.replaceAll("_", "-"),
      )
    )
      throw Error("Strategy is outside wallet policy.");
    if (
      tasks.some(
        (t) =>
          t.status === "active" &&
          t.approvalPolicy === "auto" &&
          miningTaskScope(t.executionBinding, cluster, w.id, w.handle) ===
            "selected" &&
          !["auto-claim", "auto-sweep", "yield-sweep"].includes(
            t.attachments?.strategyId ?? "",
          ),
      )
    )
      throw Error("Check the active mining task first.");
    const st = await fetchMiningStatus(core, cluster, w.id);
    const life = st.lifecycle;
    if (
      st.cluster !== cluster ||
      st.round.programId !== round.programId ||
      st.round.ledgerId !== round.ledgerId ||
      !life?.miningEnabled ||
      life.miningStopping ||
      !life.selfKeeperEnabled ||
      !life.rpcVerified ||
      life.walletId !== w.id
    )
      throw Error("Check wallet RPC, network and keeper readiness.");
    if (
      st.round.roundSlot > slots[0] ||
      (st.round.roundSlot === slots[0] && st.round.remainingSec <= 65)
    )
      throw Error("Entry window closed. Review a new round.");
    if (
      (st.sessions ?? []).some(
        (x) =>
          x.status === "active" &&
          x.cluster === cluster &&
          x.walletId === w.id &&
          (!x.selectedSlots?.length ||
            x.selectedSlots.some((v) => slots.includes(v))),
      )
    )
      throw Error("Overlapping mining session.");
    const funds = await fetchMiningPortfolio(core, cluster, w.id);
    if (
      funds.walletId !== w.id ||
      funds.cluster !== cluster ||
      funds.walletPublicKey !== w.publicKey ||
      !funds.solBalanceLamports ||
      !/^\d+$/.test(funds.solBalanceLamports)
    )
      throw Error("Could not verify wallet balance.");
    const quote = await fetchFunding(
      core,
      cluster,
      w.id,
      slots[0],
      legs,
      slots.length,
    );
    if (fundingStatus(quote, member.deposit).blocked)
      throw Error("Insufficient SOL including rent, fees and reserve.");
    if (
      funds.history?.some(
        (h) =>
          slots.includes(h.roundSlot) &&
          h.kind === "commit" &&
          h.status !== "failed",
      )
    )
      throw Error("Already entered this round.");
    mark(w.id, "Checked");
  }

  return fresh;
}
