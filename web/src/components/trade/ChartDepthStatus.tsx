import type { OrderbookHeatmap } from "../../market-data";

// Core's recorder errors are plain text and may contain private paths.
// Only classify known evidence. Network failures say nothing about the copy.
export function recordingReadError(error: unknown, layer: "depth" | "trades") {
  const message = error instanceof Error ? error.message : "";
  if (
    /^(?:invalid recorder (?:partition file|gap metadata|session metadata)|recorder partition (?:date mismatch|disappeared)|empty recorder partition|invalid recorded trade in replay)/.test(
      message,
    ) ||
    /^(?:truncated WAL:|invalid (?:indexed WAL|WAL|shared-memory file)|WAL (?:header|commit) does not match index)/.test(
      message,
    ) ||
    /(?:database disk image is malformed|file is not a database|no such table: rec_)/.test(
      message,
    )
  )
    return "Recording incomplete or damaged.";
  return layer === "depth" ? "Could not read depth." : "Could not read trades.";
}

export type DepthRead =
  | { data: OrderbookHeatmap; failure?: never }
  | { data: null; failure: ReturnType<typeof recordingReadError> };

export function depthResult(
  data: OrderbookHeatmap,
  cutoff: number | null | undefined,
): DepthRead {
  if (
    (data.slices != null && !Array.isArray(data.slices)) ||
    (data.source === "missing-depth" && data.slices?.length) ||
    (cutoff != null &&
      (data.to !== cutoff ||
        (data.source !== "recorder-sqlite" && data.source !== "missing-depth")))
  )
    return { data: null, failure: "Could not read depth." };
  // Go can encode a successful empty slice as null.
  return { data: data.slices == null ? { ...data, slices: [] } : data };
}

export function ChartDepthStatus({
  book,
  t,
}: {
  book: DepthRead | null;
  t: (key: string) => string;
}) {
  const data = book?.data;
  const label =
    book?.failure ??
    (!data
      ? "Loading depth"
      : ["missing-depth", "sequence-gap", "recorder-idle"].includes(data.source)
        ? "Missing depth"
        : !data.slices.length
          ? "No depth samples"
          : data.source === "recorder-sqlite"
            ? "Sampled depth"
            : "Snapshot");
  return <span role="status"> · {t(label)}</span>;
}
