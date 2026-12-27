import { ExternalLink } from "../../icons";

export function WalletExplorerLink({
  href,
  label,
  children,
  className = "wt-tok-ext-link",
  size = 12,
}: {
  href?: string;
  label: string;
  children?: string;
  className?: string;
  size?: number;
}) {
  if (!href) return children ?? null;
  return (
    <a
      className={className}
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      data-tooltip={label}
      aria-label={label}
    >
      {children ?? <ExternalLink size={size} aria-hidden="true" />}
    </a>
  );
}
