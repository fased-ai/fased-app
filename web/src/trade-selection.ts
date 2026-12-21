import { useCallback, useMemo, useState } from "react";
const SELECTED_ACCOUNT_STORAGE_KEY = "fased.trade.selectedAccount.v1";

function readSelectedAccountId(): string {
  try {
    const saved =
      typeof window !== "undefined"
        ? window.localStorage.getItem(SELECTED_ACCOUNT_STORAGE_KEY)
        : null;
    return saved && saved.trim() ? saved.trim() : "paper";
  } catch {
    return "paper";
  }
}

// Only explicit account controls change the executing identity. Chart navigation
// carries instruments, never implicit authorization or a persisted vault.
export function useTradeSelection() {
  const [selectedAccountId, setId] = useState(readSelectedAccountId);
  const [activeHlVault, setActiveHlVault] = useState("");
  const selectAccount = useCallback((id: string, vault?: string) => {
    if (!/^(?:paper|(?:venue:|@wallet:)[^\s]+)$/.test(id)) return;
    setId(id);
    setActiveHlVault(id.startsWith("venue:") ? vault?.trim() || "" : "");
    try {
      window.localStorage.setItem(SELECTED_ACCOUNT_STORAGE_KEY, id);
    } catch {
      /* In-memory selection remains usable. */
    }
  }, []);
  return useMemo(
    () => ({
      selectedAccountId,
      activeHlVault,
      selectAccount,
      setActiveHlVault,
    }),
    [selectedAccountId, activeHlVault, selectAccount],
  );
}
