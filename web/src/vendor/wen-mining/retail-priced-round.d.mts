// Shared with WEN src/retail-priced-round.mjs. Prices are USD, amounts are raw lamports.
export type PricedEntry = { range: number; lamports: string };
export function priceRange(
  open: number | null | undefined,
  close: number | null | undefined,
  inner: number,
  outer: number,
): number | null;
export function livePositionExample(
  entries: readonly PricedEntry[] | undefined,
  inner: number,
  outer: number,
  open: number | null | undefined,
  close: number | null | undefined,
): {
  back: string;
  deductionSol: string;
  sol: string;
  pct: string;
  deduction: string;
} | null;

export function pricedRoundExample(
  amounts: string[],
  inner: number,
  outer: number,
  open: bigint,
  close: bigint,
): { rows: string[]; total: string; back: string; deduction: string } | null;
