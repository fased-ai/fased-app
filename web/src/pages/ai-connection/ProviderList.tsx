import { RefreshCw, Plus, Search, LockKeyhole } from "../../icons";
import { ToggleSwitch } from "../../components/shared";
import type { ProviderSetup } from "./useProviderSetup";
export function ProviderList({
  providerSetup,
  embedded,
}: {
  providerSetup: ProviderSetup;
  embedded: boolean;
}) {
  const { root, view, signIn } = providerSetup;
  const query = providerSetup.search.toLowerCase();
  const providers = root?.catalog?.providers ?? [];
  const catalog = new Map(providers.map((p) => [p.id, p]));
  const visibleProviders = providers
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
        provider.servers?.some((s) => s.name.toLowerCase().includes(query)) ||
        accounts.some((a) => a.name?.toLowerCase().includes(query)),
    )
    .sort((a, b) => {
      const local =
        Number(a.provider.id === "local") - Number(b.provider.id === "local");
      if (local) return local;
      return Number(b.accounts.length > 0) - Number(a.accounts.length > 0);
    });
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
      {visibleProviders.map(({ provider: p, accounts }) => (
        <div key={p.id} className="provider-brand" data-provider={p.id}>
          <button
            type="button"
            className="provider-brand-button"
            aria-pressed={providerSetup.providerFamily === p.id && !view?.ref}
            disabled={providerSetup.busy || !!signIn}
            onClick={() => providerSetup.chooseProvider(p.id)}
          >
            <span>{providerSetup.uiText(p.name)}</span>
            <Plus size={14} />
          </button>
          {p.id === "local" &&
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
                    if (
                      providerSetup.selected !== "new" ||
                      !providerSetup.isLocal
                    )
                      providerSetup.chooseProvider("local");
                    else providerSetup.setKey("");
                    providerSetup.setServerPreset(s.endpoint);
                    providerSetup.setEndpoint(s.endpoint);
                  }}
                >
                  <span>{s.name}</span>
                </button>
              ))}
          {accounts.map((a) => {
            const accountLabel = a.name || p.name;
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
                  providerSetup.selectionChosen.current = true;
                  providerSetup.setSelected(a.ref);
                  providerSetup.setKey("");
                  providerSetup.setPassphrase("");
                  providerSetup.setCallback("");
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
                  {accountLabel}
                  <small>
                    {p.family &&
                      `${providerSetup.uiText(catalog.get(a.provider ?? "")?.route || "")} · `}
                    {providerSetup.uiText(
                      a.authMethod === "oauth" || a.authMethod === "sign-in"
                        ? "Sign in"
                        : a.authMethod === "cli"
                          ? "CLI"
                          : a.authMethod === "local"
                            ? "Server"
                            : "API key",
                    )}
                    {a.cliVersion ? ` · v${a.cliVersion}` : ""}
                    {a.disabled ? ` · ${providerSetup.uiText("Disabled")}` : ""}
                  </small>
                </span>
                {a.locked && <LockKeyhole size={14} />}
              </button>
            );
            if (!embedded) return accountButton;
            return (
              <div
                key={a.ref}
                className="settings-provider-row"
                data-active={view?.ref === a.ref}
                data-disabled={a.disabled ? "true" : undefined}
              >
                {accountButton}
                <ToggleSwitch
                  checked={!a.disabled}
                  disabled={providerSetup.busy || !!signIn}
                  hideLabel
                  label={`${providerSetup.uiText("Enabled")} ${accountLabel}`}
                  onChange={(checked) =>
                    void providerSetup.toggleAccountEnabled(a.ref, !checked)
                  }
                />
              </div>
            );
          })}
        </div>
      ))}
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
      {embedded && (root?.hostClis ?? []).some((c) => c.installed) && (
        <div className="settings-runtimes-group">
          <span className="settings-runtimes-label">
            {providerSetup.uiText("Available runtimes")}
          </span>
          {(root?.hostClis ?? [])
            .filter((c) => c.installed)
            .map((c) => (
              <button
                key={`${c.provider}:${c.binary}`}
                type="button"
                className="settings-runtime-chip"
                onClick={() => {
                  providerSetup.chooseProvider(c.provider);
                  providerSetup.setWizardOpen(true);
                }}
              >
                <span>
                  <span
                    className="cli-status-dot"
                    data-state={c.authenticated ? "ready" : "installed"}
                    aria-hidden="true"
                  />
                  <span>{c.label}</span>
                </span>
                <span className="provider-model-pill cli-version-pill">
                  {c.version
                    ? `v${c.version}`
                    : c.authenticated
                      ? providerSetup.uiText("Connected")
                      : providerSetup.uiText("Sign in required")}
                </span>
              </button>
            ))}
        </div>
      )}
    </aside>
  );
}
