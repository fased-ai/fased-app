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
const reads = new WeakMap<Client, ReturnType<typeof fetchIntelEvents>>();
export function readWire(client: Client) {
  const pending = reads.get(client);
  if (pending) return pending;
  const request = fetchIntelEvents(client, { limit: 80 }).finally(() =>
    reads.delete(client),
  );
  reads.set(client, request);
  return request;
}
