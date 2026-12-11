import type { IntelEvent } from "../../news";

export interface DeduplicatedHeadline {
  primary: IntelEvent;
  corroborating: IntelEvent[];
  sourceNames: string[];
  totalSources: number;
}

const STOP_WORDS = new Set([
  "the",
  "and",
  "for",
  "with",
  "from",
  "that",
  "this",
  "into",
  "over",
  "after",
  "amid",
  "says",
  "said",
  "will",
  "have",
  "been",
  "more",
  "than",
  "about",
  "under",
  "near",
]);

function tokenizeTitle(title: string): Set<string> {
  const words = title
    .toLowerCase()
    .replace(/[^a-z0-9\u0400-\u04ff\u4e00-\u9fff]+/g, " ")
    .trim()
    .split(/\s+/)
    .filter((w) => w.length >= 3 && !STOP_WORDS.has(w));
  return new Set(words);
}

function jaccard(a: Set<string>, b: Set<string>): number {
  if (a.size === 0 || b.size === 0) return 0;
  let inter = 0;
  for (const tok of a) {
    if (b.has(tok)) inter++;
  }
  const union = a.size + b.size - inter;
  return union > 0 ? inter / union : 0;
}

function eventRankScore(ev: IntelEvent): number {
  const cred = ev.credibility ?? (ev.verified ? 75 : 50);
  const imp = ev.importance ?? Math.round(ev.urgency * 100);
  const fastBonus = ev.lane === "fast" ? 12 : 0;
  return cred * 2 + imp + fastBonus;
}

/**
 * Collapses duplicate or near-duplicate headlines (by storyId or title Jaccard >= 0.62
 * within 12 hours) into clean canonical items while preserving corroborating sources.
 */
export function deduplicateHeadlines(
  events: readonly IntelEvent[],
  maxItems = 120,
): DeduplicatedHeadline[] {
  type Bucket = {
    primary: IntelEvent;
    primaryTokens: Set<string>;
    corroborating: IntelEvent[];
    sourceSet: Set<string>;
  };

  const buckets: Bucket[] = [];
  const byStoryId = new Map<string, Bucket>();
  const WINDOW_SEC = 12 * 3600;

  for (const ev of events) {
    if (!ev.title?.trim()) continue;
    const tokens = tokenizeTitle(ev.title);
    let target: Bucket | undefined;

    if (ev.storyId) {
      target = byStoryId.get(ev.storyId);
    }
    if (!target && tokens.size >= 3) {
      for (let i = 0; i < buckets.length; i++) {
        const b = buckets[i];
        if (
          ev.publishedAt > 0 &&
          b.primary.publishedAt > 0 &&
          Math.abs(ev.publishedAt - b.primary.publishedAt) > WINDOW_SEC
        ) {
          continue;
        }
        if (jaccard(tokens, b.primaryTokens) >= 0.62) {
          target = b;
          break;
        }
      }
    }

    if (!target) {
      const created: Bucket = {
        primary: ev,
        primaryTokens: tokens,
        corroborating: [],
        sourceSet: new Set(ev.sourceName ? [ev.sourceName] : []),
      };
      buckets.push(created);
      if (ev.storyId) byStoryId.set(ev.storyId, created);
    } else {
      if (eventRankScore(ev) > eventRankScore(target.primary)) {
        target.corroborating.push(target.primary);
        target.primary = ev;
        target.primaryTokens = tokens;
      } else {
        target.corroborating.push(ev);
      }
      if (ev.sourceName) target.sourceSet.add(ev.sourceName);
    }
  }

  return buckets.slice(0, maxItems).map((b) => ({
    primary: b.primary,
    corroborating: b.corroborating,
    sourceNames: Array.from(b.sourceSet),
    totalSources: Math.max(
      b.sourceSet.size,
      b.primary.uniquePublishers ?? 1,
      1 + b.corroborating.length,
    ),
  }));
}
