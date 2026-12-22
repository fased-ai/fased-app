import { useEffect, useMemo, useRef, useState, useEffectEvent } from "react";
import {
  createReplaySimState,
  defaultReplayStartIndex,
  replayIntervalMs,
  sliceReplayCandles,
  pinReplayHistory,
  sliceReplayCandlesByTime,
  stepReplayBars,
  type ReplaySimState,
  type ReplaySpeed,
} from "./chart-replay";
import { type Candle } from "../../market-data";

export function useChartReplay({
  tileId,
  seriesKey,
  liveCandles,
  barSeconds,
  accountEquityUsd,
  replayCutoffTime,
  onReplayCutoffChange,
  effectiveActive,
  isFootprint,
  setError,
}: {
  tileId: string;
  seriesKey: string;
  liveCandles: Candle[];
  barSeconds: number;
  accountEquityUsd: number;
  replayCutoffTime: number | null;
  onReplayCutoffChange?: (owner: string, cutoff: number | null) => void;
  effectiveActive: boolean;
  isFootprint: boolean;
  setError: (message: string) => void;
}) {
  const [pinnedHistory, setPinnedHistory] = useState<Candle[] | null>(null);
  const candles = pinnedHistory ?? liveCandles;
  const [replayActive, setReplayActive] = useState(false);
  const [replayIndex, setReplayIndex] = useState(0);
  const [replayPlaying, setReplayPlaying] = useState(false);
  const [replaySpeed, setReplaySpeed] = useState<ReplaySpeed>(1);
  const [replaySim, setReplaySim] = useState<ReplaySimState>(() =>
    createReplaySimState(accountEquityUsd),
  );
  const replayIndexRef = useRef(replayIndex);
  replayIndexRef.current = replayIndex;

  const resetSeries = useEffectEvent(() => {
    if (replayActive) onReplayCutoffChange?.(tileId, null);
    setPinnedHistory(null);
    setReplayActive(false);
    setReplayPlaying(false);
    replayIndexRef.current = 0;
    setReplayIndex(0);
    setReplaySim(createReplaySimState(accountEquityUsd));
  });
  useEffect(() => {
    resetSeries();
  }, [seriesKey]);
  // A follower keeps the same observations even if its provider reconnects or revises history.
  useEffect(() => {
    if (replayActive || !effectiveActive) return;
    if (replayCutoffTime == null) {
      if (pinnedHistory) setPinnedHistory(null);
      return;
    }
    if (!pinnedHistory && liveCandles.length)
      setPinnedHistory(
        pinReplayHistory(
          liveCandles,
          Math.floor(Date.now() / 1000),
          barSeconds,
        ),
      );
  }, [
    effectiveActive,
    replayActive,
    replayCutoffTime,
    liveCandles,
    pinnedHistory,
    barSeconds,
  ]);
  const displayCandles = useMemo(() => {
    if (replayActive) {
      return sliceReplayCandles(candles, replayIndex);
    }
    if (replayCutoffTime !== null && replayCutoffTime !== undefined) {
      return sliceReplayCandlesByTime(
        pinnedHistory ?? [],
        replayCutoffTime,
        barSeconds,
      );
    }
    return candles;
  }, [
    candles,
    pinnedHistory,
    barSeconds,
    replayActive,
    replayIndex,
    replayCutoffTime,
  ]);
  const effectiveReplayView = replayActive || replayCutoffTime != null;
  const decisionTime = replayActive
    ? (displayCandles.at(-1)?.time ?? 0) + barSeconds
    : replayCutoffTime;

  function seek(index: number, reset = false) {
    const next = Math.max(0, Math.min(candles.length - 1, index));
    const bar = candles[next];
    if (!bar) return;
    const prev = replayIndexRef.current;
    replayIndexRef.current = next;
    setReplayIndex(next);
    if (reset || next < prev)
      setReplaySim(createReplaySimState(accountEquityUsd));
    else if (next > prev) {
      const bars = candles.slice(prev + 1, next + 1);
      setReplaySim((state) => stepReplayBars(state, bars));
    }
    onReplayCutoffChange?.(tileId, bar.time + barSeconds);
  }
  function scrubReplay(index: number) {
    setReplayPlaying(false);
    seek(index);
  }
  function stepReplayForward(steps = 1) {
    scrubReplay(replayIndexRef.current + steps);
  }
  function resetReplayMode() {
    setReplayPlaying(false);
    seek(defaultReplayStartIndex(candles.length), true);
  }
  const tick = useEffectEvent(() => {
    if (!effectiveActive || !replayActive || !replayPlaying) return;
    if (replayIndexRef.current >= candles.length - 1) setReplayPlaying(false);
    else seek(replayIndexRef.current + 1);
  });
  useEffect(() => {
    if (!effectiveActive || !replayActive || !replayPlaying || isFootprint)
      return;
    const timer = window.setInterval(tick, replayIntervalMs(replaySpeed));
    return () => window.clearInterval(timer);
  }, [effectiveActive, replayActive, replayPlaying, replaySpeed, isFootprint]);
  function toggleReplayMode() {
    if (
      isFootprint ||
      candles.length === 0 ||
      (!replayActive && replayCutoffTime != null)
    )
      return;

    if (replayActive) {
      setReplayPlaying(false);
      setPinnedHistory(null);
      setReplayActive(false);
      onReplayCutoffChange?.(tileId, null);
      return;
    }
    const history = pinReplayHistory(
      candles,
      Math.floor(Date.now() / 1000),
      barSeconds,
    );
    if (!history.length) {
      setError(
        "Replay needs continuous, closed bars available at each decision.",
      );
      return;
    }
    setError("");
    setPinnedHistory(history);
    const startIdx = defaultReplayStartIndex(history.length);
    setReplayPlaying(false);
    replayIndexRef.current = startIdx;
    setReplayIndex(startIdx);
    setReplaySim(createReplaySimState(accountEquityUsd));
    setReplayActive(true);
    if (history[startIdx]) {
      onReplayCutoffChange?.(tileId, history[startIdx].time + barSeconds);
    }
  }

  return {
    candles,
    displayCandles,
    effectiveReplayView,
    decisionTime,
    replayActive,
    replayIndex,
    replaySim,
    setReplaySim,
    replayPlaying,
    setReplayPlaying,
    replaySpeed,
    setReplaySpeed,
    toggleReplayMode,
    stepReplayForward,
    resetReplayMode,
    scrubReplay,
  };
}
