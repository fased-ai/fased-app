// One priced, fully revealed round. Mirror range_with_bounds, credit_with_bounds
// and forfeiture in lib.rs. Exclude pool-dependent refunds and token rewards.
export function pricedRoundExample(amounts, inner, outer, open, close) {
  if (
    !Array.isArray(amounts) ||
    amounts.length !== 5 ||
    !Array.from(amounts).every(
      (a) => typeof a === "string" && /^(0|[1-9][0-9]*)$/.test(a),
    )
  )
    return null;
  return pricedEntries(
    amounts.map((lamports, range) => ({ lamports, range })),
    inner,
    outer,
    open,
    close,
  );
}

function pricedEntries(entries, inner, outer, open, close) {
  if (inner === 0 && outer === 0) {
    inner = 5;
    outer = 20;
  }
  if (
    !Number.isInteger(inner) ||
    !Number.isInteger(outer) ||
    inner < 4 ||
    inner > 50 ||
    outer > 200 ||
    outer < 2 * inner
  )
    return null;
  if (
    typeof open !== "bigint" ||
    typeof close !== "bigint" ||
    open <= 0n ||
    close <= 0n
  )
    return null;

  const move = 10000n * (close - open);
  const edges = [-outer, -inner, inner, outer].map((bp) => BigInt(bp) * open);
  const width = BigInt(Math.min(2 * inner, outer - inner)) * open;
  let total = 0n,
    back = 0n;
  const rows = [];
  for (const { range: i, lamports: raw } of entries) {
    if (
      !Number.isInteger(i) ||
      i < 0 ||
      i > 4 ||
      typeof raw !== "string" ||
      !/^(0|[1-9][0-9]{0,19})$/.test(raw)
    )
      return null;
    const a = BigInt(raw);
    if (a !== 0n && a < 10000000n) return null;
    const below = i > 0 && move < edges[i - 1];
    const above = i < 4 && move >= edges[i];
    // An excluded upper endpoint can earn full proximity credit without winning.
    const distance = below ? edges[i - 1] - move : above ? move - edges[i] : 0n;
    const credit =
      distance >= width ? 0n : ((width - distance) * 1000000n) / width;
    const fee =
      below || above
        ? (a * (100000000000n - 50000n * credit)) / 1000000000000n
        : a / 200n;
    rows.push(String(a - fee));
    total += a;
    back += a - fee;
  }
  if (total === 0n || total >= 1n << 64n) return null;
  return {
    rows,
    total: String(total),
    back: String(back),
    deduction: String(total - back),
  };
}

// Convert the displayed USD feed once to the same P2 scale as the opening price.
// Never round basis points before testing a boundary.
function p2(price) {
  if (typeof price !== "number" || price <= 0) return null;
  const cents = Math.round(price * 100);
  return cents > 0 && Number.isSafeInteger(cents) ? BigInt(cents) : null;
}

export function priceRange(open, close, inner, outer) {
  const a = p2(open),
    b = p2(close);
  if (a === null || b === null) return null;
  if (inner === 0 && outer === 0) {
    inner = 5;
    outer = 20;
  }
  if (
    !Number.isInteger(inner) ||
    !Number.isInteger(outer) ||
    inner < 4 ||
    inner > 50 ||
    outer > 200 ||
    outer < 2 * inner
  )
    return null;
  const move = 10000n * (b - a);
  return [-outer, -inner, inner, outer].filter((bp) => move >= BigInt(bp) * a)
    .length;
}

// Each entry is rounded separately, even when several entries share one range.
export function livePositionExample(entries, inner, outer, open, close) {
  if (
    !Array.isArray(entries) ||
    !entries.length ||
    Array.from(entries).some((e) => !e || e.lamports === "0")
  )
    return null;
  const result = pricedEntries(entries, inner, outer, p2(open), p2(close));
  if (!result) return null;
  const amount = BigInt(result.back);
  const format = (amount) =>
    (amount / 1000000000n).toString() +
    ("." + (amount % 1000000000n).toString().padStart(9, "0")).replace(
      /\.?0+$/,
      "",
    );
  const total = BigInt(result.total);
  const tenths = (amount * 1000n + total / 2n) / total;
  return {
    ...result,
    sol: format(amount),
    deductionSol: format(BigInt(result.deduction)),
    pct: (Number(tenths) / 10).toFixed(1) + "%",
  };
}
