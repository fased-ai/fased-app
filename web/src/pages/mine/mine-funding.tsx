import { useEffect, useState } from "react";
import type { fetchMiningPortfolio, SessionRecord } from "../../wen-mining";

type Core = Parameters<typeof fetchMiningPortfolio>[0];
type Quote = {
  walletId: string;
  cluster: string;
  roundSlot: number;
  balanceLamports: string;
  rentLamports: string;
  feeLamports: string;
  reserveLamports: string;
};
type Estimate = {
  balance: bigint;
  rent: bigint;
  fees: bigint;
  reserve: bigint;
};
type State = Estimate | "unavailable" | undefined;

export async function fetchFunding(
  core: Core,
  cluster: string,
  walletId: string,
  roundSlot: number,
  legs: number,
  rounds: number,
): Promise<Estimate> {
  const query = new URLSearchParams({
    cluster,
    roundSlot: String(roundSlot),
    legs: String(legs),
    rounds: String(rounds),
    walletId,
  });
  const q = await core.request<Quote>("mining/funding?" + query);
  if (
    q.cluster !== cluster ||
    q.walletId !== walletId ||
    q.roundSlot !== roundSlot ||
    ![
      q.balanceLamports,
      q.rentLamports,
      q.feeLamports,
      q.reserveLamports,
    ].every((v) => typeof v === "string" && /^\d+$/.test(v)) ||
    BigInt(q.feeLamports) === 0n
  )
    throw Error("Could not verify wallet funding.");
  return {
    balance: BigInt(q.balanceLamports),
    rent: BigInt(q.rentLamports),
    fees: BigInt(q.feeLamports),
    reserve: BigInt(q.reserveLamports),
  };
}

// A changed amount only changes the arithmetic. Never reuse a quote for another
// wallet, round, allocation shape or schedule, including during a pending read.
export function useFunding(
  core: Core,
  cluster: string,
  ids: string[],
  slot: number,
  legs: number,
  rounds: number,
) {
  const wallets = JSON.stringify(ids.filter(Boolean));
  const key = JSON.stringify([cluster, wallets, slot, legs, rounds]);
  const [result, setResult] = useState<{
    key: string;
    quotes: Record<string, State>;
  }>();
  useEffect(() => {
    if (!slot || !legs || !rounds || wallets === "[]") return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      const quotes: Record<string, State> = {};
      for (const id of JSON.parse(wallets) as string[]) {
        if (stopped) return;
        try {
          quotes[id] = await fetchFunding(
            core,
            cluster,
            id,
            slot,
            legs,
            rounds,
          );
        } catch {
          quotes[id] = "unavailable";
        }
      }
      if (!stopped) {
        setResult({ key, quotes });
        timer = setTimeout(refresh, 60000);
      }
    };
    timer = setTimeout(refresh, 180);
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [key, core.request, cluster, wallets, slot, legs, rounds]);
  return result?.key === key ? result.quotes : {};
}

export function fundingStatus(q: State, deposit: bigint) {
  if (!q || q === "unavailable")
    return {
      blocked: true,
      label: q ? "Funding unavailable" : "Checking funding…",
      balance: 0n,
      overhead: 0n,
      short: 0n,
      minimum: 0n,
      detail: "",
    };
  const overhead = q.rent + q.fees + q.reserve;
  const minimum = deposit + overhead;
  const short = minimum > q.balance ? minimum - q.balance : 0n;
  return {
    blocked: short > 0n,
    label: short ? "Insufficient SOL" : "",
    balance: q.balance,
    overhead,
    minimum,
    short,
    detail:
      "Deposit " +
      fundingSOL(deposit) +
      " + rent " +
      fundingSOL(q.rent) +
      " + estimated fees " +
      fundingSOL(q.fees) +
      " + wallet reserve " +
      fundingSOL(q.reserve) +
      " SOL",
  };
}
export function fundingSOL(v: bigint) {
  return (
    (v / 1000000000n).toString() +
    ("." + (v % 1000000000n).toString().padStart(9, "0")).replace(/\.?0+$/, "")
  );
}
export type FundingStatus = ReturnType<typeof fundingStatus>;
export function FundingLine({ status: s }: { status: FundingStatus }) {
  return (
    <small
      className="mine-funding"
      role="status"
      title={s.detail}
      aria-label={s.detail || undefined}
    >
      {s.minimum > 0n
        ? "Est. minimum " + fundingSOL(s.minimum) + " SOL"
        : s.label}
      {s.short > 0n && <strong> · Short {fundingSOL(s.short)} SOL</strong>}
    </small>
  );
}

export function fundingNotice(s: SessionRecord, slot: number) {
  if (slot <= 0 || (s.status !== "active" && s.status !== "closed")) return "";
  const hold = s.fundingHold;
  if (
    s.status === "active" &&
    hold?.roundSlot === slot &&
    /^\d+$/.test(hold.shortLamports)
  ) {
    return (
      "#" +
      slot +
      " · Wallet short " +
      fundingSOL(BigInt(hold.shortLamports)) +
      " SOL"
    );
  }
  const missed = s.lastLowSolRound;
  return missed && (missed === slot || missed === slot - 1)
    ? "Skipped #" + missed + " · Low SOL"
    : "";
}
