import { Bot, Eye, Pickaxe, Shield, TrendingUp } from "../../icons";

export function walletRoleMeta(
  role: string,
  custody?: string,
  t: (k: string) => string = (k) => k,
): { Icon: typeof Pickaxe; label: string } {
  if (custody === "watch_only" || role === "watch") {
    return { Icon: Eye, label: t("Watch") };
  }
  switch (role) {
    case "mining":
      return { Icon: Pickaxe, label: t("Mining") };
    case "agent":
      return { Icon: Bot, label: t("Automation") };
    case "vault":
      return { Icon: Shield, label: t("Vault") };
    case "trading":
    default:
      return { Icon: TrendingUp, label: t("Trading") };
  }
}

export function WalletRoleIcon({
  role,
  custody,
  size = 12,
  compact = false,
  tooltipAlign,
  t,
}: {
  role: string;
  custody?: string;
  size?: number;
  compact?: boolean;
  tooltipAlign?: "left" | "right";
  t: (key: string) => string;
}) {
  const { Icon, label } = walletRoleMeta(role, custody, t);
  return (
    <span
      className={`wt-role-icon${compact ? " wt-role-icon-sm" : ""}`}
      data-tooltip={label}
      data-tooltip-align={tooltipAlign}
      aria-label={label}
    >
      <Icon size={size} aria-hidden="true" />
    </span>
  );
}
