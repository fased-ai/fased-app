// Describe the selected order account, never permissions or a chart's network.
export function accountNetwork(network?: string) {
  switch (network?.trim().toLowerCase()) {
    case "devnet":
      return "Devnet";
    case "testnet":
      return "Testnet";
    case "mainnet":
    case "mainnet-beta":
      return "Live";
    default:
      return "Unavailable";
  }
}
export function orderAccountLabel(
  id: string,
  venues: readonly { id: string; network?: string }[],
  wallets: readonly {
    id: string;
    role?: string;
    rpc?: { cluster?: string };
    policy?: { archived?: boolean };
  }[],
) {
  if (id === "paper") return "Paper";
  if (id.startsWith("venue:") && id.length > 6) {
    const found = venues.filter((a) => a.id === id.slice(6));
    return found.length === 1
      ? accountNetwork(found[0].network)
      : "Unavailable";
  }
  if (id.startsWith("@wallet:") && id.length > 8) {
    const found = wallets.filter((w) => w.id === id.slice(8));
    const w = found[0];
    return found.length === 1 && w.role !== "watch" && !w.policy?.archived
      ? accountNetwork(w.rpc?.cluster)
      : "Unavailable";
  }
  return "Unavailable";
}
