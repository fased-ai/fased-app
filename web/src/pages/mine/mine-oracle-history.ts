type Proof = {
  phase: 0 | 1;
  recorder: number;
  status: "valid" | "missing" | "unavailable" | "invalid";
  medianP2?: string;
};

export function oracleCoverage(response: unknown, expected: string) {
  const { round, reports } = response as { round: string; reports: Proof[] };
  if (round !== expected || !Array.isArray(reports) || reports.length !== 6)
    throw Error("Invalid oracle history");
  const verified = [0, 0];
  for (const [i, r] of reports.entries()) {
    if (r.phase !== Math.floor(i / 3) || r.recorder !== i % 3)
      throw Error("Wrong oracle window");
    if (r.status === "valid") {
      if (
        typeof r.medianP2 !== "string" ||
        !/^[1-9]\d{0,15}$/.test(r.medianP2) ||
        BigInt(r.medianP2) > 2_000_000_000_000_000n
      )
        throw Error("Invalid oracle price");
      verified[r.phase]++;
    } else if (
      !["missing", "unavailable", "invalid"].includes(r.status) ||
      r.medianP2 !== undefined
    )
      throw Error("Invalid proof status");
  }
  const all = (status: Proof["status"]) =>
    reports.every((r) => r.status === status);
  const status = reports.some((r) => r.status === "invalid")
    ? "Invalid evidence"
    : all("valid")
      ? "Verified"
      : all("missing")
        ? "Missing"
        : all("unavailable")
          ? "Unavailable"
          : "Incomplete";
  return { reports, status, open: verified[0], close: verified[1] };
}
