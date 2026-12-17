import { useState } from "react";
import { Dialog } from "../../components/shared";
import {
  allocateLamportsToRanges,
  type MiningBudgetResult,
} from "./mine-budget";
import { formatRetailAmount } from "./mine-format";
import { pricedRoundExample } from "../../vendor/wen-mining/retail-priced-round.mjs";
import type { RoundTelemetry } from "../../wen-mining";

export function flatRoundOutcome(
  budget: MiningBudgetResult,
  inner: number,
  outer: number,
) {
  if (!budget.valid || !budget.allocationsLamports) return null;
  const sample = pricedRoundExample(
    budget.allocationsLamports.map(String),
    inner,
    outer,
    1n,
    1n,
  );
  if (!sample || BigInt(sample.total) !== budget.perRoundLamports) return null;
  return {
    back: formatRetailAmount(sample.back, 9),
    deduction: formatRetailAmount(sample.deduction, 9),
  };
}
export function roundScenarios(
  budget: MiningBudgetResult,
  inner: number,
  outer: number,
) {
  if (!budget.valid || !budget.allocationsLamports) return [];
  return priceScenarios([budget.allocationsLamports], 1, inner, outer);
}

export function combinedScenarios(
  rows: readonly { perRound: bigint; error?: string }[],
  weights: readonly number[],
  rounds: number,
  inner: number,
  outer: number,
) {
  if (
    !rows.length ||
    rows.some((r) => r.error || r.perRound <= 0n) ||
    !Number.isSafeInteger(rounds) ||
    rounds < 1
  )
    return [];
  return priceScenarios(
    rows.map((r) => allocateLamportsToRanges(r.perRound, weights)),
    rounds,
    inner,
    outer,
  );
}

function priceScenarios(
  allocations: bigint[][],
  rounds: number,
  inner: number,
  outer: number,
) {
  if (inner === 0 && outer === 0) {
    inner = 5;
    outer = 20;
  }
  const mid = Math.floor((inner + outer) / 2);
  const tail = outer + Math.floor(outer / 2);
  return [-tail, -mid, 0, mid, tail].flatMap((bp, i) => {
    let back = 0n,
      deduction = 0n;
    for (const amounts of allocations) {
      const result = pricedRoundExample(
        amounts.map(String),
        inner,
        outer,
        10000n,
        BigInt(10000 + bp),
      );
      if (
        !result ||
        BigInt(result.total) !== amounts.reduce((a, b) => a + b, 0n)
      )
        return [];
      back += BigInt(result.back) * BigInt(rounds);
      deduction += BigInt(result.deduction) * BigInt(rounds);
    }
    return [
      {
        range: "ABCDE"[i],
        bp,
        back: formatRetailAmount(back, 9),
        deduction: formatRetailAmount(deduction, 9),
      },
    ];
  });
}

export function MineOutcome({
  budget,
  round,
  walletName,
}: {
  budget: MiningBudgetResult;
  round?: RoundTelemetry | null;
  walletName?: string;
}) {
  const [open, setOpen] = useState(false);
  if (!round) return null;
  const example = flatRoundOutcome(
    budget,
    round.innerBps ?? 5,
    round.outerBps ?? 20,
  );
  if (!example) return null;
  return (
    <>
      <button
        type="button"
        className="mine-outcome"
        aria-label={`Compare A–E outcomes. Flat BTC returns ${example.back} SOL, ${example.deduction} SOL deducted`}
        title="Compare BTC moves A–E"
        onClick={() => setOpen(true)}
      >
        <span>Flat BTC{budget.rounds > 1 ? " / round" : ""}</span>
        <strong>≈ {example.back} SOL back</strong>
        <span>−{example.deduction} SOL ⓘ</span>
      </button>
      {open && (
        <Dialog
          title="Allocation outcomes"
          className="mine-dialog"
          onClose={() => setOpen(false)}
        >
          <div className="mine-modal-form">
            <strong>
              {walletName && walletName + " · "}
              {formatRetailAmount(String(budget.perRoundLamports), 9)} SOL per
              round
            </strong>
            <OutcomeTable
              rows={roundScenarios(
                budget,
                round.innerBps ?? 5,
                round.outerBps ?? 20,
              )}
            />
            <small>
              One fully revealed round. Examples exclude network fees, rent,
              refunds and rewards.
            </small>
          </div>
        </Dialog>
      )}
    </>
  );
}

export function OutcomeTable({
  rows,
}: {
  rows: ReturnType<typeof roundScenarios>;
}) {
  return (
    <table className="wrx-entry-table mine-scenarios">
      <thead>
        <tr>
          <th>BTC move</th>
          <th>SOL back</th>
          <th>SOL deducted</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.range}>
            <th scope="row">
              {r.range} · {r.bp > 0 ? "+" : ""}
              {(r.bp / 100).toFixed(2)}%
            </th>
            <td>{r.back}</td>
            <td>{r.deduction}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
