// Only the supported, losslessly reversible FasedScript subset is editable.
// Anything else stays in the original script editor, including annotations.
export type CrossRule = {
  version: 1;
  fast: number;
  slow: number;
  side: "long" | "short";
  stop: number;
};
export function ruleSource(rule: CrossRule) {
  const { fast, slow, side, stop } = rule;
  if (
    rule.version !== 1 ||
    !Number.isInteger(fast) ||
    !Number.isInteger(slow) ||
    fast < 1 ||
    fast >= slow ||
    slow > 500 ||
    !Number.isFinite(stop) ||
    stop < 0.1 ||
    stop > 100 ||
    Math.round(stop * 10) / 10 !== stop ||
    !["long", "short"].includes(side)
  )
    throw new Error("Invalid crossover settings");
  const entry = side === "long" ? "long: crossover" : "short: crossunder";
  const exit =
    side === "long" ? "exitLong: crossunder" : "exitShort: crossover";
  return [
    "const ef = ema(close, " + fast + ");",
    "const es = ema(close, " + slow + ");",
    'plot("EF", ef, "accent", "overlay");',
    "strategy({ " +
      entry +
      "(ef, es), " +
      exit +
      "(ef, es), stopLossPct: " +
      stop.toFixed(1) +
      " });",
  ].join("\n");
}
export const initialRuleSource = ruleSource({
  version: 1,
  fast: 8,
  slow: 21,
  side: "long",
  stop: 2,
});
export function readRule(source: string): CrossRule | null {
  const parts = source.match(
    /^const ef = ema\(close, (\d{1,3})\);\nconst es = ema\(close, (\d{1,3})\);/,
  );
  const stop = source.match(/stopLossPct: (\d{1,3}\.\d) \}\);$/);
  if (!parts || !stop) return null;
  const rule: CrossRule = {
    version: 1,
    fast: Number(parts[1]),
    slow: Number(parts[2]),
    side: source.includes("short:") ? "short" : "long",
    stop: Number(stop[1]),
  };
  try {
    return ruleSource(rule) === source ? rule : null;
  } catch {
    return null;
  }
}
