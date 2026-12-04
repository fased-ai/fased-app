export type WalletMode = "watch" | "external" | "automation" | "skip";
export type Host = "local" | "vps";
export const providerValues = [
  "none",
  "openai",
  "anthropic",
  "xai",
  "moonshot",
  "moonshot-intl",
  "kimi-code",
  "ollama-cloud",
  "google",
  "openrouter",
  "qwen",
  "opencode",
  "local",
] as const;
export type Provider = (typeof providerValues)[number];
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
export const providerNames: Record<Provider, string> = {
  none: "No AI connection",
  openai: "OpenAI",
  anthropic: "Claude",
  xai: "Grok / xAI",
  moonshot: "Kimi",
  "moonshot-intl": "Kimi International",
  "kimi-code": "Kimi Code",
  "ollama-cloud": "Ollama Cloud",
  google: "Google",
  openrouter: "OpenRouter",
  qwen: "Qwen",
  opencode: "OpenCode Zen",
  local: "Local server",
};
export const walletNames: Record<WalletMode, string> = {
  watch: "Watch-only",
  external: "External wallet",
  automation: "Automation wallet",
  skip: "Set up later",
};
