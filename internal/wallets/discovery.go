package wallets

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Service) CheckMainnetCustodyAllowed(ctx context.Context, svc custody.Backend, walletID string) error {
	w, err := lookupWallet(ctx, svc, walletID)
	if err != nil {
		return err
	}
	return s.checkNetwork(w)
}
func (s *Service) checkNetwork(w custody.WalletPublic) error {
	if (s.Fixture != nil && s.Fixture()) || (s.Live != nil && s.Live()) {
		return nil
	}
	cl := strings.ToLower(strings.TrimSpace(w.RPC.Cluster))
	if (w.Custody == custody.CustodyNativeSigner || w.Custody == custody.CustodyHardware) && cl != "devnet" && cl != "testnet" {
		return fmt.Errorf("%w: mainnet/custom-cluster custody execution is locked (enable Live Trading on this wallet in Wallets or start with --allow-live-custody)", custody.ErrPolicyDenied)
	}
	return nil
}

func (s *Service) HasSigner(ctx context.Context, cs custody.Backend) bool {
	wallets, err := cs.ListWallets(ctx)
	if err != nil {
		return true
	}
	for _, w := range wallets {
		if w.Custody == custody.CustodyNativeSigner {
			return true
		}
	}
	evmWallets, eErr := cs.ListEVMWallets(ctx)
	if eErr != nil {
		return true
	}
	for _, ew := range evmWallets {
		if ew.Custody == custody.EVMCustodyNativeSigner {
			return true
		}
	}
	return false
}

var networkMismatch = fmt.Errorf("%w: wallet network mismatch", custody.ErrPolicyDenied)

// Manual owner funding may debit a Vault. Selection for a batch, swap or
// trigger cannot use the receiving wallet's authority.
func activeSource(w custody.WalletPublic) bool {
	return w.ID != "" && w.PublicKey != "" && strings.TrimSpace(w.RPC.Cluster) != "" && !w.Policy.Archived && !w.Policy.Frozen && !w.Policy.Draining
}
func manualSource(w custody.WalletPublic) bool {
	return activeSource(w) && w.Custody == custody.CustodyNativeSigner && (w.Role == custody.RoleTrading || w.Role == custody.RoleAgent || w.Role == custody.RoleMining || w.Role == custody.RoleVault)
}

func batchSource(w custody.WalletPublic) bool { return manualSource(w) && w.Role != custody.RoleVault }

func destination(raw string, list []custody.WalletPublic) (custody.WalletPublic, error) {
	raw = strings.TrimSpace(raw)
	for _, w := range list {
		if raw == "@wallet:"+w.ID || raw != "" && raw == w.PublicKey {
			return w, nil
		}
	}
	addr, _, err := custody.ValidateSolanaPublicAddress(raw)
	if err != nil {
		return custody.WalletPublic{}, fmt.Errorf("invalid destinationVault: %w", err)
	}
	return custody.WalletPublic{PublicKey: addr}, nil
}

func VerifiedBalance(ctx context.Context, svc custody.Backend, w custody.WalletPublic) (custody.BalanceResult, error) {
	bal, err := svc.FetchBalance(ctx, w.ID)
	if err == nil && !matches(w, bal) {
		return custody.BalanceResult{}, networkMismatch
	}
	return bal, err
}

func spendable(balance, reserve, fee uint64) uint64 {
	if balance <= reserve || balance-reserve <= fee {
		return 0
	}
	return balance - reserve - fee
}

func Funded(lamports uint64, tokens int) bool { return lamports > 50_000 || tokens > 0 }

// SelectReadOnly chooses a public view only. Names can be ambiguous, IDs take priority.
func SelectReadOnly(ws []custody.WalletPublic, query string) (custody.WalletPublic, error) {
	query = strings.TrimSpace(query)
	var match *custody.WalletPublic
	ambiguous := false
	for i, w := range ws {
		if query == "" {
			if w.RPC.Host != "" {
				return w, nil
			}
			continue
		}
		if w.ID == query {
			return w, nil
		}
		if strings.EqualFold(w.Name, query) || strings.EqualFold(w.Handle, query) {
			ambiguous = match != nil
			match = &ws[i]
		}
	}
	if ambiguous {
		return custody.WalletPublic{}, fmt.Errorf("ambiguous wallet name %q, use wallet ID", query)
	}
	if match != nil {
		return *match, nil
	}
	if query == "" && len(ws) > 0 {
		return ws[0], nil
	}
	return custody.WalletPublic{}, fmt.Errorf("wallet account %q not found", query)
}

func TriggerWallet(ctx context.Context, svc custody.Backend, id string) (custody.WalletPublic, error) {
	w, err := lookupWallet(ctx, svc, strings.TrimSpace(id))
	if err != nil {
		return w, err
	}
	if !tradeaccounts.TradingSolanaWallet(w) {
		return w, fmt.Errorf("%w: wallet cannot arm triggers", custody.ErrRoleDenied)
	}
	return w, nil
}

func (s *Service) bridgeSource(ctx context.Context, id string) (custody.Backend, custody.WalletPublic, error) {
	if s.Stopped(ctx) {
		return nil, custody.WalletPublic{}, tradeexec.ErrGlobalKillSwitchActive
	}
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return nil, custody.WalletPublic{}, errors.New("custody signer unavailable")
	}
	wid := strings.TrimSpace(id)
	if wid == "" {
		return nil, custody.WalletPublic{}, errors.New("sourceWalletId required")
	}
	w, err := lookupWallet(ctx, svc, wid)
	if err != nil {
		return nil, custody.WalletPublic{}, err
	}

	if err = s.checkNetwork(w); err != nil {
		return nil, w, err
	}
	if !activeSource(w) || (w.Custody != custody.CustodyNativeSigner && w.Custody != custody.CustodyHardware) || (w.Role != custody.RoleTrading && w.Role != custody.RoleAgent) {
		return nil, w, fmt.Errorf("%w: wallet cannot initiate bridge deposits", custody.ErrRoleDenied)
	}
	return svc, w, nil
}

// AgentAccounts projects public metadata only. A visible wallet grants no authority.
func (s *Service) AgentAccounts(ctx context.Context) (map[string]any, error) {
	cs, err := s.Backend()
	if err != nil || cs == nil {
		return map[string]any{
			"accounts":       []any{},
			"proposalCount":  0,
			"signingEnabled": false,
			"financialExec":  false,
		}, nil
	}
	ws, err := cs.ListWallets(ctx)
	if err != nil {
		return nil, err
	}
	accounts := make([]map[string]any, 0, len(ws))
	for _, w := range ws {
		state := "ready"
		switch {
		case w.Policy.Archived:
			state = "archived"
		case w.Policy.Frozen:
			state = "frozen"
		case w.Policy.Draining:
			state = "draining"
		case watchOnly(w):
			state = "watch"
		}
		row := map[string]any{
			"id":        w.ID,
			"handle":    w.Handle,
			"name":      w.Name,
			"mode":      w.Custody,
			"role":      w.Role,
			"network":   w.RPC.Cluster,
			"publicKey": w.PublicKey,
			"state":     state,
		}
		if w.RPC.Host != "" {
			row["rpcEndpoint"] = w.RPC.Host
		}
		accounts = append(accounts, row)
	}
	evmAccounts := make([]map[string]any, 0)
	if evmWallets, eErr := cs.ListEVMWallets(ctx); eErr == nil {
		for _, w := range evmWallets {
			row := map[string]any{
				"walletId":      w.ID,
				"handle":        w.Handle,
				"name":          w.Name,
				"role":          w.Role,
				"custody":       w.Custody,
				"address":       w.Address,
				"allowAgents":   w.Policy.AllowAgents,
				"frozen":        w.Policy.Frozen,
				"chainId":       w.RPC.ChainID,
				"networkName":   w.RPC.NetworkName,
				"rpcConfigured": w.RPC.Configured,
				"maxTxWei":      w.Policy.MaxPerTxWei,
				"dailyLimitWei": w.Policy.MaxDailyWei,
				"dailySpentWei": w.DailySpentWei,
			}
			evmAccounts = append(evmAccounts, row)
		}
	}
	return map[string]any{
		"accounts":       accounts,
		"evmAccounts":    evmAccounts,
		"proposalCount":  0,
		"signingEnabled": s.Live(),
		"financialExec":  s.Live(),
	}, nil
}

func matchesSelector(query, id, handle string) bool {
	query = strings.TrimSpace(query)
	return id != "" && query != "" && (strings.TrimPrefix(query, "@wallet:") == id || query == handle)
}
func lookupWallet(ctx context.Context, svc custody.Backend, id string) (custody.WalletPublic, error) {
	w, err := svc.GetWallet(ctx, id)
	if err == nil && !matchesSelector(id, w.ID, w.Handle) {
		return custody.WalletPublic{}, custody.ErrWalletNotFound
	}
	return w, err
}
func lookupEVM(ctx context.Context, svc custody.Backend, id string) (custody.EVMWalletPublic, error) {
	w, err := svc.GetEVMWallet(ctx, id)
	if err == nil && !matchesSelector(id, w.ID, w.Handle) {
		return custody.EVMWalletPublic{}, custody.ErrWalletNotFound
	}
	return w, err
}

func TokenReaderID(ctx context.Context, svc custody.Backend) string {
	list, err := svc.ListWallets(ctx)
	if err != nil {
		return ""
	}
	fallback := ""
	for _, w := range list {
		if w.Policy.Archived {
			continue
		}
		if strings.EqualFold(w.RPC.Cluster, "mainnet-beta") {
			return w.ID
		}
		if fallback == "" {
			fallback = w.ID
		}
	}
	return fallback
}

func Discovery(ctx context.Context, svc custody.Backend) (map[string]any, error) {
	list, err := svc.ListWallets(ctx)
	if err != nil {
		return nil, err
	}

	sec, secErr := svc.SecurityStatus(ctx)
	defRPC, _ := svc.GetDefaultRPC(ctx)

	sockReady := secErr == nil && (sec.ProcessIsolated || sec.SocketPath != "")
	auditCount := 0
	auditVerified := false
	if secErr == nil {
		auditCount = sec.AuditCount
		auditVerified = sec.AuditAnchorValid
	}
	return map[string]any{
		"wallets":                list,
		"count":                  len(list),
		"defaultRpc":             defRPC,
		"socketReady":            sockReady,
		"signerPresent":          true,
		"miningSignerCompatible": secErr == nil && sec.MiningCompatibility.Check() == nil,
		"security":               sec,
		"auditChainCount":        auditCount,
		"auditChainVerified":     auditVerified,
	}, nil
}

func EVMDiscovery(ctx context.Context, svc custody.Backend) (map[string]any, error) {
	list, err := svc.ListEVMWallets(ctx)
	if err != nil {
		return nil, err
	}

	defRPC, _ := svc.GetDefaultEVMRPC(ctx)
	return map[string]any{
		"wallets":    list,
		"defaultRpc": defRPC,
	}, nil
}

func (s *Service) BackupInventory(ctx context.Context) (count int, available bool, locked bool, passkeyEnabled bool) {
	if s == nil {
		return 0, false, false, false
	}
	cs, err := s.Backend()
	if err != nil || cs == nil {
		return 0, false, false, false
	}
	st, sErr := cs.SecurityStatus(ctx)
	if sErr != nil {
		return 0, false, false, false
	}
	available = true
	locked = st.VaultLocked
	passkeyEnabled = st.PasskeyCount > 0
	if ws, wErr := cs.ListWallets(ctx); wErr == nil {
		count += len(ws)
	}
	if evms, eErr := cs.ListEVMWallets(ctx); eErr == nil {
		count += len(evms)
	}
	if hls, hErr := cs.ListHyperliquidAgentKeys(ctx); hErr == nil {
		count += len(hls)
	}
	if lts, lErr := cs.ListLighterAPIKeys(ctx); lErr == nil {
		count += len(lts)
	}
	return count, available, locked, passkeyEnabled
}

type AggregateScope uint8

const (
	OwnedWallets AggregateScope = iota
	MainnetSigners
	observedWallets
)

func watchOnly(w custody.WalletPublic) bool {
	return w.Role == custody.RoleWatch || w.Custody == custody.CustodyWatch
}

// AggregateWallets selects one active record per network and exact address.
// A watch alias may supply a read-only observation but never replace an owner.
func AggregateWallets(ws []custody.WalletPublic, scope AggregateScope) []custody.WalletPublic {
	seen := make(map[[2]string]int)
	var out []custody.WalletPublic
	for _, w := range ws {
		if w.ID == "" || w.RPC.Cluster == "" || w.Policy.Archived || scope != observedWallets && (watchOnly(w) || w.PublicKey == "") {
			continue
		}
		if scope == MainnetSigners && (w.RPC.Cluster != "mainnet-beta" || w.Custody != custody.CustodyNativeSigner) {
			continue
		}
		// An unresolved observation counts towards coverage, never as a holding.
		if w.PublicKey == "" {
			out = append(out, w)
			continue
		}
		key := [2]string{w.RPC.Cluster, w.PublicKey}
		if i, ok := seen[key]; ok {
			if watchOnly(out[i]) && !watchOnly(w) {
				out[i] = w
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, w)
	}
	return out
}
