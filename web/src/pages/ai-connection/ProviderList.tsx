import {
  primaryAccount,
  accountLabel,
  connectionMethod,
} from "../../provider-signin-ui";
import { useState } from "react";
import { RefreshCw, Plus, Search, LockKeyhole } from "../../icons";

import type { ProviderSetup } from "./useProviderSetup";
const brands: Record<string, string> = {
  openai: "ChatGPT",
  anthropic: "Claude",
  google: "Google AI",
  local: "Local AI",
};
export function ProviderList({
  providerSetup,
  embedded,
  defaults,
}: {
  providerSetup: ProviderSetup;
  embedded: boolean;
  defaults?: React.ReactNode;
}) {
  const { root, view, signIn } = providerSetup;
  const [expanded, setExpanded] = useState<string[]>([]);
  function selectAccount(ref: string) {
    providerSetup.selectionChosen.current = true;
    providerSetup.setSelected(ref);
    providerSetup.setKey("");
    providerSetup.setPassphrase("");
    providerSetup.setCallback("");
  }
  const query = providerSetup.search.toLowerCase();
  const providers = root?.catalog?.providers ?? [];
  const catalog = new Map(providers.map((p) => [p.id, p]));
  const matches = providers
    .filter((p) => !p.family || p.family === p.id)
    .map((provider) => ({
      provider,
      accounts: (root?.connections ?? []).filter(
        (a) =>
          a.provider === provider.id ||
          catalog.get(a.provider ?? "")?.family === provider.id,
      ),
    }))
    .filter(
      ({ provider, accounts }) =>
        provider.name.toLowerCase().includes(query) ||
        brands[provider.id]?.toLowerCase().includes(query) ||
        provider.servers?.some((s) => s.name.toLowerCase().includes(query)) ||
        accounts.some(
          (a) =>
            accountLabel(a).toLowerCase().includes(query) ||
            a.name?.toLowerCase().includes(query),
        ),
    )
    .sort((a, b) => {
      const local =
        Number(a.provider.id === "local") - Number(b.provider.id === "local");
      if (local) return local;
      return Number(b.accounts.length > 0) - Number(a.accounts.length > 0);
    });
  const featured = matches.filter(
    ({ provider, accounts }) =>
      query ||
      brands[provider.id] ||
      accounts.length ||
      provider.id === providerSetup.providerFamily,
  );
  const more = matches.filter((row) => !featured.includes(row));
  const renderProvider = ({
    provider: p,
    accounts,
  }: (typeof matches)[number]) => (
    <div key={p.id} className="provider-brand" data-provider={p.id}>
      {!accounts.length && (
        <button
          type="button"
          className="provider-brand-button"
          aria-pressed={providerSetup.providerFamily === p.id && !view?.ref}
          disabled={providerSetup.busy || !!signIn}
          onClick={() => {
            const saved = primaryAccount(accounts, view?.ref, root?.ref);
            if (saved?.ref) selectAccount(saved.ref);
            else providerSetup.chooseProvider(p.id);
          }}
        >
          <span>{providerSetup.uiText(brands[p.id] ?? p.name)}</span>
          {!accounts.length && <Plus size={14} />}
        </button>
      )}
      {p.id === "local" &&
        providerSetup.isLocal &&
        !view?.ref &&
        p.servers
          ?.filter(
            (s) =>
              !providerSetup.search ||
              p.name.toLowerCase().includes(query) ||
              s.name.toLowerCase().includes(query),
          )
          .map((s) => (
            <button
              key={s.id}
              type="button"
              className="provider-account"
              aria-label={`${providerSetup.uiText("Connect")} ${s.name}`}
              aria-pressed={
                providerSetup.selected === "new" &&
                providerSetup.isLocal &&
                providerSetup.server?.id === s.id
              }
              disabled={providerSetup.busy || !!signIn}
              onClick={() => {
                if (providerSetup.selected !== "new" || !providerSetup.isLocal)
                  providerSetup.chooseProvider("local");
                else providerSetup.setKey("");
                providerSetup.setServerPreset(s.endpoint);
                providerSetup.setEndpoint(s.endpoint);
              }}
            >
              <span>{s.name}</span>
            </button>
          ))}
      {accounts.length > 1 && !query && (
        <button
          type="button"
          className="text-button"
          aria-expanded={expanded.includes(p.id)}
          onClick={() =>
            setExpanded((prev) =>
              prev.includes(p.id)
                ? prev.filter((id) => id !== p.id)
                : [...prev, p.id],
            )
          }
        >
          {providerSetup.uiText("Accounts")} ({accounts.length}){" "}
          {expanded.includes(p.id) ? "▴" : "▾"}
        </button>
      )}
      {(query || expanded.includes(p.id) || accounts.length < 2
        ? accounts
        : [primaryAccount(accounts, view?.ref, root?.ref)!]
      ).map((a) => {
        const accountButton = (
          <button
            key={a.ref}
            data-account={a.ref}
            data-disabled={a.disabled ? "true" : undefined}
            type="button"
            className="provider-account"
            aria-pressed={view?.ref === a.ref}
            disabled={providerSetup.busy || !!signIn}
            onClick={() => {
              selectAccount(a.ref);
            }}
          >
            {a.accentColor && (
              <i
                className="provider-accent-dot"
                style={{ backgroundColor: a.accentColor }}
                aria-hidden="true"
              />
            )}
            <span className="provider-account-copy">
              {accountLabel(a) || brands[p.id] || p.name}
              <small>
                {p.family &&
                  `${providerSetup.uiText(catalog.get(a.provider ?? "")?.route || "")} · `}
                {accountLabel(a) &&
                  accountLabel(a) !== (brands[p.id] || p.name) &&
                  accountLabel(a) !== p.name &&
                  (brands[p.id] || p.name) + " · "}
                {providerSetup.uiText(connectionMethod(a))}

                {a.disabled ? ` · ${providerSetup.uiText("Disabled")}` : ""}
              </small>
            </span>
            {a.locked && <LockKeyhole size={14} />}
          </button>
        );
        return accountButton;
      })}
    </div>
  );
  return (
    <aside
      className={`panel providers-list ${embedded ? "settings-providers-list" : ""}`}
      aria-label={providerSetup.uiText("Providers")}
    >
      {embedded && (
        <div className="providers-list-head">
          <button
            type="button"
            className="wt-btn-rose-sm"
            disabled={providerSetup.busy || !!signIn}
            onClick={() => providerSetup.setWizardOpen(true)}
          >
            <Plus size={14} aria-hidden="true" />
            <span>{providerSetup.uiText("Add provider")}</span>
          </button>
          {defaults}
          <button
            type="button"
            className="f-icon-btn"
            aria-label={providerSetup.uiText("Refresh")}
            title={providerSetup.uiText("Refresh")}
            disabled={providerSetup.busy || !!signIn}
            onClick={() => void providerSetup.change("cli-probe")}
          >
            <RefreshCw size={14} className={providerSetup.busy ? "spin" : ""} />
          </button>
        </div>
      )}
      {!embedded && defaults}
      <label className="providers-search">
        <Search size={16} />
        <input
          aria-label={providerSetup.uiText("Search providers")}
          placeholder={providerSetup.uiText("Search")}
          value={providerSetup.search}
          onChange={(e) => providerSetup.setSearch(e.target.value)}
        />
      </label>
      {!root && (
        <div
          className="agent-record-body"
          role={providerSetup.error ? "alert" : "status"}
        >
          {providerSetup.error
            ? providerSetup.uiText(providerSetup.error)
            : providerSetup.uiText("Loading…")}
          {providerSetup.error && (
            <button
              className="text-button"
              onClick={() => void providerSetup.refresh()}
            >
              {providerSetup.uiText("Reload")}
            </button>
          )}
        </div>
      )}
      {!query && featured.some((row) => row.accounts.length > 0) && (
        <h4>{providerSetup.uiText("Accounts")}</h4>
      )}
      {featured.filter((row) => row.accounts.length > 0).map(renderProvider)}
      {!query && featured.some((row) => !row.accounts.length) && (
        <h4>{providerSetup.uiText("Available")}</h4>
      )}
      {featured.filter((row) => !row.accounts.length).map(renderProvider)}
      {query && !featured.length && (
        <p>{providerSetup.uiText("No matching providers")}</p>
      )}
      {more.length > 0 && (
        <details>
          <summary>{providerSetup.uiText("Other providers")}</summary>
          {more.map(renderProvider)}
        </details>
      )}
      {matches.length === 0 && root && (
        <p>{providerSetup.uiText("No matching providers")}</p>
      )}
      {!embedded && root && (
        <button
          type="button"
          className="secondary providers-guided-btn"
          disabled={providerSetup.busy || !!signIn}
          onClick={() => providerSetup.setWizardOpen(true)}
        >
          {providerSetup.uiText("Guided setup")}
        </button>
      )}
    </aside>
  );
}
