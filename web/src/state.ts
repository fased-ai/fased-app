import directory from "../../internal/providers/capabilities.json";
export type WalletMode = "watch" | "external" | "automation" | "skip";
export type Host = "local" | "vps";
export type Provider = "none" | keyof typeof directory.providers;
export const providerValues = [
  "none",
  ...Object.keys(directory.providers),
] as const;
export function isProvider(value: unknown): value is Provider {
  return (
    typeof value === "string" &&
    (providerValues as readonly string[]).includes(value)
  );
}
export type SetupSettings = {
  step: number;
  complete: boolean;
  host: Host;
  walletMode: WalletMode;
  provider: Provider;
};
export type Profile = {
  id: string;
  name: string;
  role: string;
  initials: string;
  color: string;
  provider: Provider;
};
export type Memory = {
  id: string;
  profileId: string;
  text: string;
  source: string;
  verified: string;
};
export type Notice = {
  id: string;
  title: string;
  detail: string;
  read: boolean;
  tone: "info" | "success";
};
export const defaultSetup: SetupSettings = {
  step: 0,
  complete: false,
  host: "local",
  walletMode: "skip",
  provider: "none",
};
export function providerName(provider: Provider) {
  if (provider === "none") return "No AI connection";
  const item = directory.providers[provider];
  return "DisplayName" in item ? item.DisplayName : item.Name;
}
