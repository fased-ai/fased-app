import { fetchIntelEvents } from "../../news";

// Stable host contract. View state (filter, focus, scrolling) stays with each instance.
export const newsWire = {
  id: "news_wire",
  version: 1,
  hosts: ["overview", "trade"],
  capabilities: ["read"],
  lifetime: "visible",
} as const;

// Share only concurrent reads on the same Core connection. Never cache completed
// headlines across sessions or let one unmount cancel another host's read.
type Client = Parameters<typeof fetchIntelEvents>[0];
type WireRead = {
  request: ReturnType<typeof fetchIntelEvents>;
  release: (this: AbortSignal) => void;
  readers: Set<AbortSignal>;
};
const reads = new WeakMap<Client, WireRead>();
export function readWire(client: Client, signal: AbortSignal) {
  if (signal.aborted) return Promise.reject(signal.reason);
  let entry = reads.get(client);
  if (!entry) {
    const controller = new AbortController();
    const readers = new Set<AbortSignal>();
    const request = fetchIntelEvents(
      client,
      { limit: 80 },
      controller.signal,
    ).finally(() => {
      if (reads.get(client)?.request === request) reads.delete(client);
      for (const reader of readers)
        reader.removeEventListener("abort", release);
      readers.clear();
    });
    function release(this: AbortSignal) {
      readers.delete(this);
      if (!readers.size) {
        reads.delete(client);
        controller.abort();
      }
    }
    entry = { request, readers, release };
    reads.set(client, entry);
  }
  entry.readers.add(signal);
  signal.addEventListener("abort", entry.release, { once: true });
  return entry.request;
}
