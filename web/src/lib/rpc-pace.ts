/**
 * Pace parallel RPC-backed frontend calls (e.g., multi-wallet Helius DAS balance fetches)
 * so concurrent bursts never exceed Helius Free's 2 DAS RPS cap.
 */
export async function mapWithConcurrency<T, R>(
  items: readonly T[],
  concurrency: number,
  worker: (item: T, index: number) => Promise<R>,
  options?: { minWaveDelayMs?: number; isCancelled?: () => boolean },
): Promise<PromiseSettledResult<R>[]> {
  const limit = Math.max(1, Math.floor(concurrency));
  const waveDelay = Math.max(0, options?.minWaveDelayMs ?? 0);
  const results: PromiseSettledResult<R>[] = new Array(items.length);

  for (let start = 0; start < items.length; start += limit) {
    if (options?.isCancelled?.()) break;
    const waveStart = Date.now();
    const slice = items.slice(start, start + limit);
    const settled = await Promise.allSettled(
      slice.map((item, offset) => worker(item, start + offset)),
    );
    for (let i = 0; i < settled.length; i++) {
      results[start + i] = settled[i];
    }
    if (
      waveDelay > 0 &&
      start + limit < items.length &&
      !options?.isCancelled?.()
    ) {
      const elapsed = Date.now() - waveStart;
      if (elapsed < waveDelay) {
        await new Promise((resolve) =>
          setTimeout(resolve, waveDelay - elapsed),
        );
      }
    }
  }
  return results;
}
