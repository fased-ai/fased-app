import { combinedScenarios, OutcomeTable } from "./MineOutcome";
import { useFunding, fundingStatus } from "./mine-funding";
import type { RoundTelemetry } from "../../wen-mining";
import { useEffect, useState } from "react";
import type { SolanaWallet } from "../../wallets";
import {
  listTaskPulses,
  type TaskPulse,
  type UniversalTask,
} from "../../tasks";
import { formatRetailAmount, miningTaskBudget } from "./mine-format";
import { planWallets } from "./MineWalletBatch";

export type GroupDraft = {
  requestId: string;
  maxRounds: string;
  budget?: string;
  feeLimit?: string;
  rentLimit?: string;
  amounts: Record<string, string>;
};

export function reviewTaskGroup(
  draft: GroupDraft,
  wallets: SolanaWallet[],
  weights: number[],
) {
  const ids = Object.keys(draft.amounts);
  let total = 0n;
  const members = ids.map((id) => {
    const wallet = wallets.find((w) => w.id === id);
    const amount = draft.amounts[id];
    const lamports = miningTaskBudget(amount);
    const row =
      wallet && planWallets([wallet], amount, false, weights, 1, false)[0];
    const error =
      !wallet || wallet.custody !== "native_signer" || wallet.role !== "mining"
        ? "Wallet unavailable"
        : !row || !lamports || row.perRound !== BigInt(lamports)
          ? "Check amount and allocation"
          : row.error;
    if (lamports) total += BigInt(lamports);
    return {
      walletId: id,
      publicKey: wallet?.publicKey ?? "",
      policyHash: wallet?.policy.policyHash ?? "",
      lamports: lamports ?? 0,
      error,
    };
  });
  const selectionValid =
    ids.length >= 2 &&
    ids.length <= 32 &&
    total <= BigInt(Number.MAX_SAFE_INTEGER) &&
    new Set(members.map((m) => m.publicKey)).size === ids.length &&
    members.every((m) => !m.error);
  const maxRounds =
    /^[1-9]\d*$/.test(draft.maxRounds) &&
    Number.isSafeInteger(Number(draft.maxRounds))
      ? Number(draft.maxRounds)
      : 0;
  const roundCap = total * BigInt(maxRounds);
  const suggested =
    roundCap > 0n && roundCap <= BigInt(Number.MAX_SAFE_INTEGER)
      ? (formatRetailAmount(roundCap, 9)?.replaceAll(",", "") ?? "")
      : "";
  const budgetInput = draft.budget ?? suggested;
  const budget = BigInt(miningTaskBudget(budgetInput) ?? 0);
  const rounds = total > 0n ? Math.min(maxRounds, Number(budget / total)) : 0;
  const spend = BigInt(rounds) * total;
  const feeInput = draft.feeLimit ?? "0.0005";
  const rentInput = draft.rentLimit ?? "0.02";
  const feeLimit = miningTaskBudget(feeInput, 1);
  const rentLimit = miningTaskBudget(rentInput, 1);
  const issue =
    !feeLimit || !rentLimit
      ? "Enter positive fee and rent limits with up to 9 decimal places."
      : !maxRounds
        ? "Enter a positive whole number of rounds."
        : !budget
          ? "Enter a SOL budget with up to 9 decimal places."
          : !rounds
            ? "Budget must cover at least one full round for all selected wallets."
            : "";
  return {
    valid: selectionValid && !issue,
    selectionValid,
    issue,
    total,
    members,
    maxRounds,
    rounds,
    feeInput,
    rentInput,
    feeLimit,
    rentLimit,
    budgetInput,
    budget,
    spend,
  };
}

export function taskRoundProgress(t: UniversalTask) {
  const c = t.constraints;
  if (!c.miningMaxRounds || !c.miningBudgetLamports || !c.miningGroupLamports)
    return "";
  const limit = Math.min(
    c.miningMaxRounds,
    Number(BigInt(c.miningBudgetLamports) / BigInt(c.miningGroupLamports)),
  );
  return (t.miningRounds ?? 0) + "/" + limit + " funded";
}

export function TaskGroupFields({
  draft,
  wallets,
  selected,
  amount,
  review,
  change,
  core,
  weights,
  round,
}: {
  draft: GroupDraft;
  core: Parameters<typeof useFunding>[0];
  weights: number[];
  round?: RoundTelemetry | null;
  wallets: SolanaWallet[];
  selected: string;
  amount: string;
  review: ReturnType<typeof reviewTaskGroup>;
  change: (d: GroupDraft) => void;
}) {
  function update(id: string, value?: string) {
    const amounts = { ...draft.amounts };
    if (value === undefined) delete amounts[id];
    else amounts[id] = value;
    change({ ...draft, amounts });
  }
  return (
    <div className="mine-field">
      {wallets.map((w) => {
        const member = review.members.find((m) => m.walletId === w.id);
        return (
          <div className="mine-batch-row" key={w.id}>
            <input
              type="checkbox"
              aria-label={"Include " + w.name}
              checked={!!member}
              disabled={w.id === selected}
              onChange={(e) =>
                update(w.id, e.target.checked ? amount : undefined)
              }
            />
            <span>
              {w.name} · …{w.publicKey.slice(-5)}
            </span>
            {member && (
              <input
                className="mine-modal-input mine-task-amount"
                aria-label={w.name + " SOL per round"}
                inputMode="decimal"
                value={draft.amounts[w.id]}
                onChange={(e) => update(w.id, e.target.value)}
              />
            )}
            {member?.error && <small role="alert">{member.error}</small>}
          </div>
        );
      })}
      <strong aria-live="polite">
        {review.members.length} wallets · {formatRetailAmount(review.total, 9)}{" "}
        SOL per round
      </strong>
      {!review.selectionValid && !review.members.some((m) => m.error) && (
        <small>Select 2–32 distinct wallets with valid amounts.</small>
      )}
      {review.members.some(
        (m) => !wallets.some((w) => w.id === m.walletId),
      ) && <small role="alert">Wallet list changed. Reopen Automate.</small>}
      <div className="mine-automate-grid">
        <label className="mine-field">
          Scheduled rounds
          <input
            className="mine-modal-input"
            inputMode="numeric"
            value={draft.maxRounds}
            onChange={(e) => change({ ...draft, maxRounds: e.target.value })}
          />
        </label>
        <label className="mine-field">
          Group principal (SOL)
          <input
            className="mine-modal-input"
            inputMode="decimal"
            value={review.budgetInput}
            onChange={(e) => change({ ...draft, budget: e.target.value })}
          />
        </label>
      </div>
      {draft.budget !== undefined && (
        <button
          type="button"
          className="wt-btn-soft"
          onClick={() => change({ ...draft, budget: undefined })}
        >
          Match budget to rounds
        </button>
      )}
      {review.selectionValid &&
        (review.issue ? (
          <small role="alert">{review.issue}</small>
        ) : (
          <strong aria-live="polite">
            Stops after {review.rounds} scheduled{" "}
            {review.rounds === 1 ? "round" : "rounds"} per wallet ·{" "}
            {formatRetailAmount(review.spend, 9)} SOL maximum
            {review.budget > review.spend &&
              " · " +
                formatRetailAmount(review.budget - review.spend, 9) +
                " SOL unused"}
          </strong>
        ))}
      {review.valid && round && (
        <GroupProjection
          core={core}
          wallets={wallets}
          review={review}
          weights={weights}
          round={round}
        />
      )}
      <details>
        <summary>
          Preflight per wallet per round · fees up to {review.feeInput} SOL ·
          rent up to {review.rentInput} SOL
        </summary>
        <div className="mine-automate-grid">
          <label className="mine-field">
            Fee allowance (SOL)
            <input
              className="mine-modal-input"
              inputMode="decimal"
              value={review.feeInput}
              onChange={(e) => change({ ...draft, feeLimit: e.target.value })}
            />
          </label>
          <label className="mine-field">
            Rent allowance (SOL)
            <input
              className="mine-modal-input"
              inputMode="decimal"
              value={review.rentInput}
              onChange={(e) => change({ ...draft, rentLimit: e.target.value })}
            />
          </label>
        </div>
        <small>
          Checked before each entry. Already funded reveals and settlement
          continue under wallet policy.
        </small>
      </details>
      <small>
        Each skipped round expires for that wallet. Unused SOL stays in the
        wallet.
      </small>
    </div>
  );
}

export function projectedMembers(
  review: ReturnType<typeof reviewTaskGroup>,
  weights: number[],
  round: Pick<RoundTelemetry, "innerBps" | "outerBps">,
) {
  const entries = review.members.map((m) => ({
    id: m.walletId,
    perRound: BigInt(m.lamports),
  }));
  const price = (rows: typeof entries) =>
    combinedScenarios(
      rows,
      weights,
      review.rounds,
      round.innerBps,
      round.outerBps,
    );
  return {
    members: entries.map((m) => ({
      ...m,
      flat: price([m]).find((s) => s.bp === 0),
    })),
    all: price(entries),
  };
}

function GroupProjection({
  core,
  wallets,
  review,
  weights,
  round,
}: Pick<
  Parameters<typeof TaskGroupFields>[0],
  "core" | "wallets" | "review" | "weights"
> & { round: RoundTelemetry }) {
  const { members, all } = projectedMembers(review, weights, round);
  const quotes = useFunding(
    core,
    "devnet",
    members.map((m) => m.id),
    round.roundSlot,
    weights.filter((w) => w > 0).length,
    1,
  );
  const flat = all.find((s) => s.bp === 0);
  const count = BigInt(review.rounds);
  const sol = (n: bigint) => formatRetailAmount(n, 9) + " SOL";
  const rows = members.map((m) => {
    const q = quotes[m.id];
    const quote = typeof q === "object" ? q : undefined;
    const funding = fundingStatus(q, m.perRound);
    const warning = funding.blocked
      ? funding.label
      : quote && quote.fees > BigInt(review.feeLimit!)
        ? "Fee limit exceeded"
        : quote && quote.rent > BigInt(review.rentLimit!)
          ? "Rent limit exceeded"
          : "";
    return { ...m, quote, warning, funding };
  });
  const total = (key: "fees" | "rent" | "balance") =>
    rows.every((r) => r.quote)
      ? sol(
          rows.reduce((sum, r) => sum + r.quote![key], 0n) *
            (key === "balance" ? 1n : count),
        )
      : "—";
  return (
    <section className="mine-projection" aria-label="Group projection">
      <strong>
        {flat
          ? `Flat BTC · ${flat.back} SOL returned · −${flat.deduction} SOL`
          : "Estimate unavailable"}
      </strong>
      {rows
        .filter((r) => r.warning)
        .map((r) => (
          <small key={r.id}>
            {wallets.find((w) => w.id === r.id)?.name} · {r.warning}
            {r.funding.short > 0n ? " · short " + sol(r.funding.short) : ""}
          </small>
        ))}
      <details>
        <summary>By wallet · {review.rounds} scheduled rounds</summary>
        <div className="mine-projection-grid">
          {[
            ...rows.map((r) => ({
              label: wallets.find((w) => w.id === r.id)?.name,
              principal: sol(r.perRound * count),
              flat: r.flat,
              balance: r.quote ? sol(r.quote.balance) : "—",
              fees: r.quote ? sol(r.quote.fees * count) : "—",
              rent: r.quote ? sol(r.quote.rent * count) : "—",
            })),
            {
              label: "Total",
              principal: sol(review.spend),
              flat,
              balance: total("balance"),
              fees: total("fees"),
              rent: total("rent"),
            },
          ].map((r, i) => (
            <div key={i}>
              <strong>{r.label}</strong>
              <div>
                Balance {r.balance} · Principal {r.principal}
              </div>
              <div>
                Returned {r.flat?.back ?? "—"} SOL · Deducted{" "}
                {r.flat?.deduction ?? "—"} SOL
              </div>
              <div>
                Fees ≈ {r.fees} · Rent ≈ {r.rent}
              </div>
            </div>
          ))}
        </div>
        <OutcomeTable rows={all} />
        <small>
          Each scenario repeats the same move and current costs across all
          rounds. Returns exclude fees, rent and rewards. Funding is checked per
          wallet before each entry.
        </small>
      </details>
    </section>
  );
}

export function memberSummary(t: UniversalTask, pulses: TaskPulse[]) {
  const p = t.miningProgress;
  if (p?.pendingRound) return "Awaiting confirmation · #" + p.pendingRound;
  if (p?.failedRound) return "Failed · #" + p.failedRound + " · " + t.status;
  if (p?.reason) return t.status + " · " + p.reason;
  if (t.status !== "active") return t.status;
  const last = pulses.find((p) => (p.run?.taskId ?? p.taskId) === t.id);
  return (
    t.lastError ||
    last?.run?.decisionSummary ||
    last?.lastSummary ||
    (t.runCount ? "See run history" : "Scheduled")
  );
}

export function GroupBudget({ task }: { task: UniversalTask }) {
  const p = task.miningProgress;
  const budget = task.constraints.miningBudgetLamports;
  if (!p || !budget) return <small>Group accounting unavailable</small>;
  const sol = (n: number) => formatRetailAmount(BigInt(n), 9) + " SOL";
  const fields: [string, number][] = [
    ["Principal limit", budget],
    ["Confirmed", p.confirmedLamports],
    ["Pending", p.pendingLamports],
    ["Unspent", p.remainingLamports],
    ["Expired or unused", p.expiredLamports],
    ["Available for scheduled entries", p.availableLamports],
  ];
  return (
    <details className="mine-accounting mine-round-receipt">
      <summary>
        {p.state} · {sol(p.confirmedLamports)} confirmed ·{" "}
        {sol(p.pendingLamports)} pending
      </summary>
      {p.firstRound > 0 && (
        <small>
          Scheduled window · #{p.firstRound}–#{p.lastRound}
        </small>
      )}
      <dl>
        {fields.map(([key, amount]) => (
          <div key={key}>
            <dt>{key}</dt>
            <dd>{sol(amount)}</dd>
          </div>
        ))}
      </dl>
    </details>
  );
}

export function GroupProgress({
  tasks,
  wallets,
  selected,
  core,
  select,
  pause,
  busy,
  compact,
}: {
  pause?: (group: string, member?: string) => void;
  busy?: boolean;
  compact?: boolean;
  tasks: UniversalTask[];
  wallets: SolanaWallet[];
  selected: string;
  core: Parameters<typeof listTaskPulses>[0];
  select: (id: string) => void;
}) {
  const [pulses, setPulses] = useState<TaskPulse[]>([]);
  const groups = new Set(
    tasks
      .filter(
        (t) =>
          t.swarmGroupId?.startsWith("mine_") &&
          t.executionBinding.walletHandle === "@wallet:" + selected &&
          t.executionBinding.cluster === "devnet",
      )
      .map((t) => t.swarmGroupId),
  );
  const members = tasks.filter(
    (t) =>
      groups.has(t.swarmGroupId) && t.executionBinding.cluster === "devnet",
  );
  const key = compact
    ? ""
    : members.map((t) => t.id + ":" + t.runCount).join(",");
  useEffect(() => {
    if (!key) return;
    let live = true;
    void listTaskPulses(core, { goal: "mining", limit: 100 })
      .then((p) => {
        if (live) setPulses(p);
      })
      .catch(() => {
        if (live) setPulses([]);
      });
    return () => {
      live = false;
    };
  }, [core, key]);
  if (!members.length) return null;
  return (
    <div className="wt-hairline-table">
      {Array.from(groups).map((id) => {
        const rows = members.filter((t) => t.swarmGroupId === id);
        const running = rows.filter((t) => t.status === "active");
        if (
          !id ||
          (compact &&
            !running.length &&
            !rows.some(
              (t) =>
                t.miningProgress?.pendingRound ||
                t.status === "paused" ||
                t.status === "error",
            ))
        )
          return null;
        return (
          <div key={id}>
            <strong>
              {rows[0].name} ·{" "}
              {rows.filter((t) => t.status === "active").length}/{rows.length}{" "}
              active
            </strong>
            {pause && running.length > 0 && (
              <button
                className="wrx-table-cta"
                type="button"
                disabled={busy}
                onClick={() => pause(id)}
              >
                Pause group
              </button>
            )}
            {!compact && <GroupBudget task={rows[0]} />}
            {rows.map((t) => {
              const w = wallets.find(
                (w) => t.executionBinding.walletHandle === "@wallet:" + w.id,
              );
              return (
                <div key={t.id} className="mine-member-line">
                  <button
                    type="button"
                    className="wt-hairline-row mine-task-row"
                    key={t.id}
                    disabled={!w || w.id === selected}
                    onClick={() => w && select(w.id)}
                  >
                    <span>
                      {w?.name ?? "Unavailable"} ·{" "}
                      {formatRetailAmount(
                        BigInt(t.constraints.maxSpendLamports ?? 0),
                        9,
                      )}{" "}
                      SOL{taskRoundProgress(t) && " · " + taskRoundProgress(t)}
                      {t.miningProgress &&
                        t.miningProgress.skippedRounds > 0 &&
                        " · " + t.miningProgress.skippedRounds + " skipped"}
                    </span>
                    <span>
                      {memberSummary(t, pulses)}
                      {t.status === "active" &&
                        !!t.nextRunAt &&
                        " · Next check " +
                          new Date(t.nextRunAt * 1000).toLocaleTimeString()}
                      {t.miningProgress?.pendingRound
                        ? " · Await confirmation"
                        : t.status === "paused"
                          ? " · Review in Tasks"
                          : ""}
                    </span>
                  </button>
                  {pause && t.status === "active" && (
                    <button
                      type="button"
                      className="wrx-table-cta"
                      disabled={busy}
                      aria-label={"Pause " + (w?.name ?? t.name)}
                      onClick={() => pause(id, t.id)}
                    >
                      Pause
                    </button>
                  )}
                </div>
              );
            })}
            {pause && running.length > 0 && (
              <small>
                Pausing stops future entries. Funded rounds continue to
                settlement.
              </small>
            )}
          </div>
        );
      })}
    </div>
  );
}
