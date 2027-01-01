package wallets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// MainnetAccess is the effective host and signer decision, never an account grant.
type MainnetAccess struct {
	Enabled   bool   `json:"mainnetLiveEnabled"`
	Source    string `json:"mainnetLiveSource"`
	Forbidden bool   `json:"mainnetLiveForbidden"`
}

func Mainnet(sec custody.SecurityStatus, cli, forbidden bool) MainnetAccess {
	switch {
	case forbidden || sec.MainnetLiveForbidden:
		return MainnetAccess{Source: "forbidden", Forbidden: true}
	case sec.MainnetLiveEnabled:
		return MainnetAccess{Enabled: true, Source: sec.MainnetLiveSource}
	case cli:
		return MainnetAccess{Enabled: true, Source: "cli"}
	default:
		return MainnetAccess{Source: "disabled"}
	}
}

func (s *Service) CheckMainnetCustodyAllowed(ctx context.Context, svc custody.Backend, walletID string) error {
	w, err := Lookup(ctx, svc, walletID)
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

// HasSigner gates local auto-entry. Never initialize a new vault to answer
// a read, and never treat unavailable custody or venue evidence as empty.
func (s *Service) HasSigner(ctx context.Context, configured bool) bool {
	if !configured {
		if s.Dir == "" {
			return false
		}
		_, err := os.Stat(filepath.Join(s.Dir, "signer-vault", "custody.sqlite"))
		if err != nil && !os.IsNotExist(err) {
			return true
		}
		configured = err == nil
	}
	if s.Accounts == nil {
		return true
	}
	venues, err := s.Accounts.List()
	if err != nil {
		return true
	}
	for _, v := range venues {
		if v.HasCredentials || v.CustodyV2Managed || v.RecoveryPending {
			return true
		}
	}
	if !configured {
		return false
	}
	cs, err := s.Backend()
	if err != nil || cs == nil {
		return true
	}
	wallets, err := listWallets(ctx, cs)
	if err != nil {
		return true
	}
	for _, w := range wallets {
		if w.Custody != custody.CustodyWatch && w.Custody != custody.CustodyHardware {
			return true
		}
	}
	evmWallets, eErr := listEVMWallets(ctx, cs)
	if eErr != nil {
		return true
	}
	for _, ew := range evmWallets {
		if ew.Custody != custody.EVMCustodyWatchOnly {
			return true
		}
	}
	return false
}

var networkMismatch = fmt.Errorf("%w: wallet network mismatch", custody.ErrPolicyDenied)

// Manual owner funding may debit a Vault. Selection for a batch, swap or
// trigger cannot use the receiving wallet's authority.
func activeSource(w custody.WalletPublic) bool {
	return permissions.Evaluate(permissions.WalletDebit, permissions.Evidence{
		permissions.Account: permissions.Check(w.ID != "" && w.PublicKey != "" && strings.TrimSpace(w.RPC.Cluster) != ""),
		permissions.Policy:  permissions.Check(!w.Policy.Archived && !w.Policy.Frozen && !w.Policy.Draining),
	}).Effect == permissions.Allow
}
func transferSource(w custody.WalletPublic, manual bool) error {
	if w.Custody != custody.CustodyNativeSigner && w.Custody != custody.CustodyHardware {
		return custody.ErrRoleDenied
	}
	switch w.Role {
	case custody.RoleVault:
		if !manual {
			return custody.ErrRoleDenied
		}
	case custody.RoleMining, custody.RoleAgent, custody.RoleTrading:
	default:
		return custody.ErrRoleDenied
	}
	if !activeSource(w) {
		return custody.ErrPolicyDenied
	}
	return nil
}

// Resolve authority from the debit wallet, independently of the recipient.
func (s *Service) fundingSource(ctx context.Context, svc custody.Backend, id string, manual bool) (custody.WalletPublic, error) {
	w, err := Lookup(ctx, svc, id)
	if err == nil {
		err = transferSource(w, manual)
	}
	if err == nil {
		err = s.checkNetwork(w)
	}
	return w, err
}

func manualSource(w custody.WalletPublic) bool {
	return w.Custody == custody.CustodyNativeSigner && transferSource(w, true) == nil
}

func batchSource(w custody.WalletPublic) bool {
	return w.Custody == custody.CustodyNativeSigner && transferSource(w, false) == nil
}

func destination(raw string, list []custody.WalletPublic) (custody.WalletPublic, error) {
	raw = strings.TrimSpace(raw)
	var match *custody.WalletPublic
	for i, w := range list {
		if raw == "@wallet:"+w.ID || raw != "" && raw == w.PublicKey {
			if match != nil {
				return custody.WalletPublic{}, custody.ErrPolicyConflict
			}
			match = &list[i]
		}
	}
	if match != nil {
		return *match, nil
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

// SelectReadOnly chooses a public view only. Names can be ambiguous, IDs take priority.
func SelectReadOnly(ws []custody.WalletPublic, query string) (custody.WalletPublic, error) {
	query = strings.TrimSpace(query)
	var match, exact *custody.WalletPublic
	ambiguous := false
	for i, w := range ws {
		if query == "" {
			if w.RPC.Host != "" {
				return w, nil
			}
			continue
		}
		if w.ID == strings.TrimPrefix(query, "@wallet:") {
			if exact != nil {
				return custody.WalletPublic{}, custody.ErrPolicyConflict
			}
			exact = &ws[i]
			continue
		}
		if strings.HasPrefix(query, "@wallet:") {
			continue
		}
		if strings.EqualFold(w.Name, query) || strings.EqualFold(w.Handle, query) {
			ambiguous = match != nil
			match = &ws[i]
		}
	}
	if exact != nil {
		return *exact, nil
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
	w, err := Lookup(ctx, svc, strings.TrimSpace(id))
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
	w, err := s.fundingSource(ctx, svc, wid, false)
	if err != nil {
		return nil, w, err
	}
	if w.Role != custody.RoleTrading && w.Role != custody.RoleAgent {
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
	ws, err := listWallets(ctx, cs)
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
	if evmWallets, eErr := listEVMWallets(ctx, cs); eErr == nil {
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

// An ID must identify exactly one public record before discovery, caching or funding.
func inventory[T any](rows []T, err error, id func(T) string) ([]T, error) {
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		k := id(row)
		if k == "" || strings.TrimSpace(k) != k || seen[k] {
			return nil, custody.ErrPolicyConflict
		}
		seen[k] = true
	}
	return rows, nil
}

func listWallets(ctx context.Context, svc custody.Backend) ([]custody.WalletPublic, error) {
	rows, err := svc.ListWallets(ctx)
	return inventory(rows, err, func(w custody.WalletPublic) string { return w.ID })
}
func listEVMWallets(ctx context.Context, svc custody.Backend) ([]custody.EVMWalletPublic, error) {
	rows, err := svc.ListEVMWallets(ctx)
	return inventory(rows, err, func(w custody.EVMWalletPublic) string { return w.ID })
}

func matchesSelector(query, id, handle string) bool {
	query = strings.TrimSpace(query)
	if canonical, ok := strings.CutPrefix(query, "@wallet:"); ok {
		return id != "" && canonical == id
	}
	return id != "" && query != "" && (query == id || query == handle)
}
func Lookup(ctx context.Context, svc custody.Backend, id string) (custody.WalletPublic, error) {
	w, err := svc.GetWallet(ctx, id)
	if err == nil && !matchesSelector(id, w.ID, w.Handle) {
		return custody.WalletPublic{}, custody.ErrWalletNotFound
	}
	return w, err
}
func LookupEVM(ctx context.Context, svc custody.Backend, id string) (custody.EVMWalletPublic, error) {
	w, err := svc.GetEVMWallet(ctx, id)
	if err == nil && !matchesSelector(id, w.ID, w.Handle) {
		return custody.EVMWalletPublic{}, custody.ErrWalletNotFound
	}
	return w, err
}

func TokenReaderID(ctx context.Context, svc custody.Backend) string {
	list, err := listWallets(ctx, svc)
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

// History keeps signer records available even if token metadata is offline.
func (s *Service) History(ctx context.Context, svc custody.Backend, id string, limit int) ([]custody.OnchainTxRecord, error) {
	txs, err := svc.FetchWalletHistory(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	if eng, e := s.Tokens(); e == nil && eng != nil {
		txs = eng.EnrichHistory(ctx, txs, s.AccountReader(svc, id))
	}
	return txs, nil
}

func Discovery(ctx context.Context, svc custody.Backend) (map[string]any, error) {
	list, err := listWallets(ctx, svc)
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
	list, err := listEVMWallets(ctx, svc)
	if err != nil {
		return nil, err
	}

	defRPC, _ := svc.GetDefaultEVMRPC(ctx)
	return map[string]any{
		"wallets":    list,
		"defaultRpc": defRPC,
	}, nil
}

func (s *Service) BackupInventory(ctx context.Context) (count int, available bool, locked bool, passkeyEnabled, complete bool) {
	if s == nil {
		return 0, false, false, false, false
	}
	cs, err := s.Backend()
	if err != nil || cs == nil {
		return 0, false, false, false, false
	}
	st, sErr := cs.SecurityStatus(ctx)
	if sErr != nil {
		return 0, false, false, false, false
	}
	available = true
	locked = st.VaultLocked
	passkeyEnabled = st.PasskeyCount > 0
	// A partial count cannot establish that the last backup is current.
	ws, err := listWallets(ctx, cs)
	if err != nil {
		return 0, available, locked, passkeyEnabled, false
	}
	evms, err := listEVMWallets(ctx, cs)
	if err != nil {
		return 0, available, locked, passkeyEnabled, false
	}
	hls, err := cs.ListHyperliquidAgentKeys(ctx)
	if err != nil {
		return 0, available, locked, passkeyEnabled, false
	}
	lts, err := cs.ListLighterAPIKeys(ctx)
	if err != nil {
		return 0, available, locked, passkeyEnabled, false
	}
	return len(ws) + len(evms) + len(hls) + len(lts), available, locked, passkeyEnabled, true
}

type AggregateScope uint8

const (
	OwnedWallets AggregateScope = iota
	MainnetSigners
	observedWallets
	OwnedHistory // Include archived owners for historical statements only.
)

func watchOnly(w custody.WalletPublic) bool {
	return w.Role == custody.RoleWatch || w.Custody == custody.CustodyWatch
}

// AggregateWallets selects one record per network and exact address.
// A watch alias may supply a read-only observation but never replace an owner.
func AggregateWallets(ws []custody.WalletPublic, scope AggregateScope) []custody.WalletPublic {
	seen := make(map[[2]string]int)
	var out []custody.WalletPublic
	for _, w := range ws {
		if w.ID == "" || w.RPC.Cluster == "" || (w.Policy.Archived && scope != OwnedHistory) || scope != observedWallets && (watchOnly(w) || w.PublicKey == "") {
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

type enrollmentFields struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	RPCURL string `json:"rpcUrl"`
}
type NativeEnrollment struct {
	enrollmentFields
	ReadyDefaults    bool   `json:"readyDefaults"`
	MaxPerTxLamports uint64 `json:"maxPerTxLamports"`
	MaxDailyLamports uint64 `json:"maxDailyLamports"`
}
type ExternalEnrollment struct {
	Custody string `json:"custody"` // hardware_standard | watch_only
	enrollmentFields
	PublicKey string `json:"publicKey"`
}
type Recovery struct {
	Archive    json.RawMessage `json:"archive"`
	Passphrase string          `json:"passphrase"`
	enrollmentFields
}
type EVMEnrollment struct {
	Mode          string          `json:"mode"`
	Name          string          `json:"name"`
	Role          string          `json:"role"`
	Address       string          `json:"address"`
	PrimaryRPCURL string          `json:"primaryRpcUrl"`
	AllowAgents   *bool           `json:"allowAgents,omitempty"`
	Archive       json.RawMessage `json:"archive"`
	Passphrase    string          `json:"passphrase"`
}

func (in enrollmentFields) rpcURL() string { return in.RPCURL }

// Route-specific requests keep attachment and native creation disjoint.
type Enrollment interface {
	rpcURL() string
	enroll(context.Context, custody.Backend) (custody.WalletPublic, error)
}

func (in *NativeEnrollment) enroll(ctx context.Context, svc custody.Backend) (custody.WalletPublic, error) {
	return svc.CreateNativeWalletWithOptions(ctx, custody.NativeWalletCreateOptions{
		Name: in.Name, Role: in.Role, PrimaryRPCURL: in.RPCURL, ReadyDefaults: in.ReadyDefaults,
		MaxPerTxLamports: in.MaxPerTxLamports, MaxDailyLamports: in.MaxDailyLamports})
}
func (in *ExternalEnrollment) enroll(ctx context.Context, svc custody.Backend) (custody.WalletPublic, error) {
	return svc.AttachExternalWallet(ctx, in.Custody, in.Name, in.Role, in.PublicKey, in.RPCURL)
}
func (in *Recovery) enroll(ctx context.Context, svc custody.Backend) (custody.WalletPublic, error) {
	return svc.ImportEncryptedRecovery(ctx, in.Archive, in.Passphrase, in.Name, in.Role, in.RPCURL)
}

func (s *Service) Enroll(ctx context.Context, svc custody.Backend, in Enrollment, syncRPC func(context.Context, string, string)) (map[string]any, error) {
	rec, err := in.enroll(ctx, svc)
	if err != nil {
		return nil, err
	}
	s.Invalidate(rec.ID)
	out := map[string]any{"wallet": rec}
	if _, restore := in.(*Recovery); !restore {
		syncRPC(ctx, rec.RPC.Cluster, in.rpcURL())
		_, attached := in.(*ExternalEnrollment)
		if rec.Role == custody.RoleMining && (attached || !rec.MiningConfigured()) {
			out["miningActivationPending"] = true
		}
	}
	return out, nil
}

func (in EVMEnrollment) Restoring() bool {
	return strings.EqualFold(strings.TrimSpace(in.Mode), "restore")
}
func (in EVMEnrollment) Enroll(ctx context.Context, svc custody.Backend) (custody.EVMWalletPublic, error) {
	switch strings.ToLower(strings.TrimSpace(in.Mode)) {
	case "watch":
		return svc.AttachWatchEVMWallet(ctx, custody.EVMAttachWatchRequest{Name: in.Name, Address: in.Address, PrimaryRPCURL: in.PrimaryRPCURL})
	case "restore":
		return svc.ImportEVMEncryptedRecovery(ctx, in.Archive, in.Passphrase, in.Name, in.Role, in.PrimaryRPCURL)
	case "", "create":
		return svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: in.Name, Role: in.Role, PrimaryRPCURL: in.PrimaryRPCURL, AllowAgents: in.AllowAgents})
	default:
		return custody.EVMWalletPublic{}, errors.New("mode must be create, watch, or restore")
	}
}

// Reactivation must confirm exactly the revision that will be written.
func Reactivation(cur custody.WalletPublic) (PolicyChange, string, bool) {
	change, ok := Reactivate.Change(cur)
	if !ok {
		return PolicyChange{}, "", false
	}
	return change, custody.PolicyProof(cur, change.Policy, nil), true
}
