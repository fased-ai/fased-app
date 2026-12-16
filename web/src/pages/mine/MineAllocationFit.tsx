import { DEFAULT_PRESETS, type StrategyPreset } from "../../wen-mining";
import { suggestAllocation } from "./mine-budget";
import { fundingSOL } from "./mine-funding";

export function draftAllocationPreset(
  weights: number[],
  presets: StrategyPreset[],
): StrategyPreset {
  const match = presets.find(
    (p) =>
      p.id !== "custom" &&
      p.bucketsBps.length === 5 &&
      p.bucketsBps.every((w, i) => w === weights[i]),
  );
  return (
    match ?? {
      ...DEFAULT_PRESETS.find((p) => p.id === "custom")!,
      bucketsBps: [...weights],
    }
  );
}

export function MineAllocationFit({
  id,
  error,
  weights,
  deposit,
  rounds,
  disabled,
  onApply,
  batch = false,
}: {
  id?: string;
  error?: string;
  weights: number[];
  deposit: bigint;
  rounds: number;
  disabled: boolean;
  onApply: (weights: number[]) => void;
  batch?: boolean;
}) {
  const fit = suggestAllocation(weights, deposit, rounds);
  if (!fit)
    return error ? (
      <p id={id} className="mine-error" role="alert">
        {error}
      </p>
    ) : null;
  return (
    <div className="mine-fit">
      <div id={id} role="status">
        <span>Suggested split · 0.01 SOL minimum per range</span>
        {fit.dropped.length > 0 && (
          <strong> · Removes {fit.dropped.join(", ")}</strong>
        )}
        <div className="mine-fit-weights">
          {fit.weights.map((w, i) => (
            <span key={i} title={fundingSOL(fit.amounts[i]) + " SOL"}>
              {"ABCDE"[i]}
              <b>{w / 100}%</b>
            </span>
          ))}
        </div>
      </div>
      <div className="mine-fit-actions">
        <span>
          {batch ? "Smallest wallet · " : ""}
          {fundingSOL(fit.perRound)} SOL / round
        </span>
        <button
          type="button"
          disabled={disabled}
          onClick={() => onApply(fit.weights)}
        >
          {batch ? "Apply to batch" : "Apply to draft"}
        </button>
      </div>
    </div>
  );
}
