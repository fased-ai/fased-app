package wallets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

const solanaTokenAccountRentLamports uint64 = 2_039_280 // ~0.00203928 SOL per SPL / Token-2022 account

// WalletCluster groups HD-indexed Solana wallets under one shared label, role, and batch policy.
type WalletCluster struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Role               string   `json:"role"` // trading | agent | mining | vault
	HDRootID           string   `json:"hdRootId,omitempty"`
	DerivationPathBase string   `json:"derivationPathBase"`
	WalletIDs          []string `json:"walletIds"`
	Frozen             bool     `json:"frozen"`
	MaxPerTxSol        string   `json:"maxPerTxSol,omitempty"`
	MaxDailySol        string   `json:"maxDailySol,omitempty"`
	ApprovalMode       string   `json:"approvalMode,omitempty"`
	CreatedAt          int64    `json:"createdAt"`
	UpdatedAt          int64    `json:"updatedAt"`
}

type CreateWalletClusterRequest struct {
	Name         string `json:"name"`
	Count        int    `json:"count"` // 2..25
	Role         string `json:"role"`  // trading | agent | mining | vault
	RPCURL       string `json:"rpcUrl,omitempty"`
	MaxPerTxSol  string `json:"maxPerTxSol,omitempty"`
	MaxDailySol  string `json:"maxDailySol,omitempty"`
	ApprovalMode string `json:"approvalMode,omitempty"`
}

type BatchDisperseRequest struct {
	SourceWalletID   string            `json:"sourceWalletId"`
	ClusterID        string            `json:"clusterId,omitempty"`
	TargetWalletIDs  []string          `json:"targetWalletIds,omitempty"`
	Mode             string            `json:"mode"` // equal | custom | smart_top_up
	TotalSol         string            `json:"totalSol,omitempty"`
	TargetBalanceSol string            `json:"targetBalanceSol,omitempty"`
	CustomAmountsSol map[string]string `json:"customAmountsSol,omitempty"`
	DryRun           bool              `json:"dryRun"`
}

type BatchTransferItem struct {
	WalletID       string `json:"walletId"`
	WalletName     string `json:"walletName"`
	Address        string `json:"address"`
	CurrentSol     string `json:"currentSol,omitempty"`
	AmountLamports string `json:"amountLamports"`
	AmountSol      string `json:"amountSol"`
	Status         string `json:"status"` // planned | executed | skipped | failed
	TxSignature    string `json:"txSignature,omitempty"`
	Message        string `json:"message,omitempty"`
}

type BatchDisperseResponse struct {
	DryRun            bool                `json:"dryRun"`
	Mode              string              `json:"mode"`
	SourceWalletID    string              `json:"sourceWalletId"`
	SourceBalanceSol  string              `json:"sourceBalanceSol"`
	TotalLamports     string              `json:"totalLamports"`
	TotalSol          string              `json:"totalSol"`
	SufficientBalance bool                `json:"sufficientBalance"`
	ExecutedCount     int                 `json:"executedCount"`
	Items             []BatchTransferItem `json:"items"`
}

type BatchConsolidateRequest struct {
	ClusterID        string   `json:"clusterId,omitempty"`
	SourceWalletIDs  []string `json:"sourceWalletIds,omitempty"`
	DestinationVault string   `json:"destinationVault"` // @wallet:<id> or Solana Base58 address
	KeepReserveSol   string   `json:"keepReserveSol,omitempty"`
	IncludeTokens    bool     `json:"includeTokens,omitempty"`
	TokenMint        string   `json:"tokenMint,omitempty"` // optional single mint filter when IncludeTokens=true
	DryRun           bool     `json:"dryRun"`
}

type BatchConsolidateResponse struct {
	DryRun             bool                `json:"dryRun"`
	DestinationAddress string              `json:"destinationAddress"`
	TotalLamports      string              `json:"totalLamports"`
	TotalSol           string              `json:"totalSol"`
	TokensConsolidated int                 `json:"tokensConsolidated,omitempty"`
	ExecutedCount      int                 `json:"executedCount"`
	Items              []BatchTransferItem `json:"items"`
}

type RentReclaimRequest struct {
	ClusterID        string   `json:"clusterId,omitempty"`
	WalletIDs        []string `json:"walletIds,omitempty"`
	IncludeDust      bool     `json:"includeDust,omitempty"`
	ConfirmBurnMints []string `json:"confirmBurnMints,omitempty"`
	DestinationVault string   `json:"destinationVault,omitempty"`
	Execute          bool     `json:"execute,omitempty"`
}

type RentReclaimAccountItem struct {
	WalletID     string `json:"walletId"`
	WalletName   string `json:"walletName"`
	Mint         string `json:"mint"`
	Symbol       string `json:"symbol"`
	TokenProgram string `json:"tokenProgram"`
	BalanceHuman string `json:"balanceHuman"`
	Kind         string `json:"kind"` // empty_ata | dust_token
	RentLamports string `json:"rentLamports"`
	RentSol      string `json:"rentSol"`
	Status       string `json:"status,omitempty"` // planned | executed | skipped | failed
	TxSignature  string `json:"txSignature,omitempty"`
	Message      string `json:"message,omitempty"`
}

type RentReclaimResponse struct {
	Executed            bool                     `json:"executed"`
	ScannedWallets      int                      `json:"scannedWallets"`
	ReclaimableAccounts int                      `json:"reclaimableAccounts"`
	ClosedCount         int                      `json:"closedCount"`
	TotalRentLamports   string                   `json:"totalRentLamports"`
	TotalRentSol        string                   `json:"totalRentSol"`
	DestinationAddress  string                   `json:"destinationAddress,omitempty"`
	Items               []RentReclaimAccountItem `json:"items"`
}

var walletClustersMu sync.Mutex

func (s *Service) walletClustersPath() string {
	return filepath.Join(s.Dir, "wallet-clusters.json")
}

func (s *Service) loadWalletClustersLocked() ([]WalletCluster, error) {
	raw, err := os.ReadFile(s.walletClustersPath())
	if errors.Is(err, os.ErrNotExist) {
		return []WalletCluster{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []WalletCluster
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode wallet clusters: %w", err)
	}
	if list == nil {
		list = []WalletCluster{}
	}
	return list, nil
}

// Reserve the existing staging file before creating signer wallets. An interrupted
// registration must be reconciled before any writer can replace its evidence.
func (s *Service) stageClusters() (*os.File, error) {
	f, err := os.OpenFile(s.walletClustersPath()+".tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("%w: reconcile pending wallet cluster metadata before retry", custody.ErrPolicyConflict)
	}
	return f, err
}

// A different writer may have replaced the path while the signer was busy.
// Only publish or discard the file opened by this operation.
func finishClusterStage(f *os.File, target string, cause error, preserve bool) error {
	opened, statErr := f.Stat()
	closeErr := f.Close()
	current, err := os.Lstat(f.Name())
	if statErr != nil || err != nil || !os.SameFile(opened, current) {
		return errors.Join(custody.ErrPolicyConflict, cause, statErr, err)
	}
	if err = errors.Join(cause, closeErr); err == nil {
		err = os.Rename(f.Name(), target)
	}
	if err != nil && !preserve {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return err
}

func (s *Service) commitClusters(f *os.File, list, expected []WalletCluster) error {
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err := enc.Encode(list)
	if err == nil {
		err = f.Sync()
	}
	if err == nil && expected != nil {
		var current []WalletCluster
		current, err = s.loadWalletClustersLocked()
		if err == nil && !reflect.DeepEqual(current, expected) {
			err = custody.ErrPolicyConflict
		}
	}
	return finishClusterStage(f, s.walletClustersPath(), err, expected != nil)
}

func (s *Service) saveWalletClustersLocked(list []WalletCluster) error {
	f, err := s.stageClusters()
	if err != nil {
		return err
	}
	return s.commitClusters(f, list, nil)
}

func (s *Service) ListWalletClusters(ctx context.Context) ([]WalletCluster, error) {
	walletClustersMu.Lock()
	list, err := s.loadWalletClustersLocked()
	walletClustersMu.Unlock()
	if err != nil || !s.clusterOps.TryLock() {
		return list, err
	}
	defer s.clusterOps.Unlock()
	return s.reconcileRecovery(ctx, list)
}

func (s *Service) CreateWalletCluster(ctx context.Context, req CreateWalletClusterRequest) (WalletCluster, []custody.WalletPublic, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 48 {
		return WalletCluster{}, nil, errors.New("cluster name must be 1..48 characters")
	}
	if req.Count < 2 || req.Count > 25 {
		return WalletCluster{}, nil, errors.New("cluster count must be between 2 and 25 wallets")
	}
	cluster := WalletCluster{Name: name, Role: nonEmpty(strings.ToLower(strings.TrimSpace(req.Role)), custody.RoleTrading),
		MaxPerTxSol: strings.TrimSpace(req.MaxPerTxSol), MaxDailySol: strings.TrimSpace(req.MaxDailySol), ApprovalMode: strings.TrimSpace(req.ApprovalMode)}
	if !custody.ValidRole(cluster.Role) || cluster.Role == custody.RoleWatch {
		return WalletCluster{}, nil, errors.New("invalid cluster role")
	}
	tmpl, err := cluster.policyTemplate()
	if err != nil {
		return WalletCluster{}, nil, err
	}
	return s.registerCluster(ctx, cluster, func(svc custody.Backend) (string, []custody.WalletPublic, error) {
		return svc.CreateNativeWalletCluster(ctx, name, req.Count, cluster.Role, strings.TrimSpace(req.RPCURL), tmpl...)
	})
}

func (c WalletCluster) policyTemplate() ([]custody.ClusterPolicyTemplate, error) {
	var perTxLamports, dailyLamports uint64
	if strings.TrimSpace(c.MaxPerTxSol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(c.MaxPerTxSol)
		if pErr != nil {
			return nil, fmt.Errorf("invalid maxPerTxSol: %w", pErr)
		}
		perTxLamports = v
	}
	if strings.TrimSpace(c.MaxDailySol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(c.MaxDailySol)
		if pErr != nil {
			return nil, fmt.Errorf("invalid maxDailySol: %w", pErr)
		}
		dailyLamports = v
	}

	var tmpl []custody.ClusterPolicyTemplate
	if perTxLamports > 0 || dailyLamports > 0 || strings.TrimSpace(c.ApprovalMode) != "" {
		tmpl = []custody.ClusterPolicyTemplate{{
			MaxPerTxLamports: perTxLamports,
			MaxDailyLamports: dailyLamports,
			ApprovalMode:     strings.TrimSpace(c.ApprovalMode),
		}}
	}

	return tmpl, nil
}

func (s *Service) ImportWalletClusterHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, name string, count int, role, rpcURL string) (WalletCluster, []custody.WalletPublic, error) {
	name = strings.TrimSpace(name)
	return s.registerClusterOperation(ctx, WalletCluster{Name: nonEmpty(name, "Restored Cluster"), Frozen: true}, func(ctx context.Context, svc custody.Backend) (string, []custody.WalletPublic, error) {
		return svc.ImportEncryptedHDRootRecovery(ctx, archiveRaw, passphrase, name, count, strings.TrimSpace(role), strings.TrimSpace(rpcURL))
	})
}

func (s *Service) registerCluster(ctx context.Context, c WalletCluster, create func(custody.Backend) (string, []custody.WalletPublic, error)) (WalletCluster, []custody.WalletPublic, error) {
	return s.registerClusterOperation(ctx, c, func(_ context.Context, svc custody.Backend) (string, []custody.WalletPublic, error) {
		return create(svc)
	})
}

func (s *Service) registerClusterOperation(ctx context.Context, c WalletCluster, create func(context.Context, custody.Backend) (string, []custody.WalletPublic, error)) (WalletCluster, []custody.WalletPublic, error) {
	s.clusterOps.Lock()
	defer s.clusterOps.Unlock()
	if err := ctx.Err(); err != nil {
		return WalletCluster{}, nil, err
	}
	list, err := s.ListWalletClusters(ctx)
	if err != nil {
		return WalletCluster{}, nil, err
	}
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return WalletCluster{}, nil, errors.New("custody signer unavailable")
	}
	f, err := s.stageClusters()
	if err != nil {
		return WalletCluster{}, nil, err
	}
	evidence, reviewed := ctx.Value(recoveryEvidenceKey{}).(RecoveryEvidence)
	if reviewed {
		c, err = s.stageRecovery(f, evidence, c.Name, list)
		if err != nil {
			return WalletCluster{}, nil, finishClusterStage(f, s.walletClustersPath(), err, false)
		}
		ctx = custody.WithHDOperation(ctx, c.HDRootID)
	}
	published := false
	publish := func(root, role string, ids []string) error {
		if published {
			return custody.ErrPolicyConflict
		}
		published = true
		if reviewed {
			defer f.Close()
			if root != c.HDRootID || len(ids) != evidence.Count {
				return custody.ErrPolicyConflict
			}
			c.Role, c.WalletIDs = role, ids
			walletClustersMu.Lock()
			defer walletClustersMu.Unlock()
			return s.publishRecovery(f, list, c)
		}
		var b [6]byte
		rand.Read(b[:])
		c.ID = "clu_" + hex.EncodeToString(b[:])
		c.Role = role
		c.HDRootID = root
		c.DerivationPathBase = "m/44'/501'/i'/0'"
		c.CreatedAt = time.Now().Unix()
		c.UpdatedAt = c.CreatedAt
		c.WalletIDs = ids
		walletClustersMu.Lock()
		defer walletClustersMu.Unlock()
		if err := s.commitClusters(f, append(list, c), list); err != nil {
			return fmt.Errorf("signer created wallets, reconcile cluster before retry: %w", err)
		}
		return nil
	}
	root, children, err := create(custody.WithHDRecoveryReceipt(ctx, publish), svc)
	if published {
		return c, children, err
	}
	if err != nil {
		var syntax *json.SyntaxError
		var invalid *json.UnmarshalTypeError
		uncertain := root != "" || len(children) != 0 || errors.As(err, &syntax) || errors.As(err, &invalid) ||
			errors.Is(err, custody.ErrAmbiguousState) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
		if uncertain {
			err = fmt.Errorf("reconcile interrupted wallet registration before retry: %w", err)
		}
		return WalletCluster{}, nil, finishClusterStage(f, s.walletClustersPath(), err, uncertain)
	}
	if root == "" || len(children) == 0 {
		return WalletCluster{}, children, finishClusterStage(f, s.walletClustersPath(), custody.ErrPolicyConflict, true)
	}
	ids := make([]string, len(children))
	for i, w := range children {
		ids[i] = w.ID
	}
	err = publish(root, children[0].Role, ids)
	return c, children, err
}

var ErrClusterNotFound = errors.New("wallet cluster not found")

func (s *Service) cluster(ctx context.Context, id string, allowRoot bool) (WalletCluster, error) {
	list, err := s.ListWalletClusters(ctx)
	if err != nil {
		return WalletCluster{}, err
	}
	id = strings.TrimSpace(id)
	for _, c := range list {
		if id != "" && (c.ID == id || allowRoot && c.HDRootID == id) {
			return c, nil
		}
	}
	return WalletCluster{}, ErrClusterNotFound
}

// Compare the signer target again after IPC. Preserve a concurrent rename.
func (s *Service) commitCluster(before WalletCluster, child string, frozen bool) (WalletCluster, error) {
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return before, err
	}
	for i := range list {
		c := &list[i]
		if c.ID != before.ID {
			continue
		}
		if c.HDRootID != before.HDRootID || c.Frozen != before.Frozen || !slices.Equal(c.WalletIDs, before.WalletIDs) {
			return before, custody.ErrPolicyConflict
		}
		if child != "" {
			c.WalletIDs = append(c.WalletIDs, child)
		}
		c.Frozen = frozen
		c.UpdatedAt = time.Now().Unix()
		if err = s.saveWalletClustersLocked(list); err != nil {
			return before, err
		}
		return *c, nil
	}
	return before, ErrClusterNotFound
}

// members reconciles public signer inventory with metadata before any mutation.
// One next child can exist if derivation committed before a failed metadata write.
func (c WalletCluster) members(ctx context.Context, svc custody.Backend) (map[string]custody.WalletPublic, custody.WalletPublic, error) {
	var child custody.WalletPublic
	rows, err := listWallets(ctx, svc)
	if err != nil {
		return nil, child, err
	}
	if c.HDRootID == "" || len(c.WalletIDs) == 0 {
		return nil, child, custody.ErrPolicyConflict
	}
	members := make(map[string]custody.WalletPublic, len(c.WalletIDs))
	for _, id := range c.WalletIDs {
		members[id] = custody.WalletPublic{}
	}
	found := 0
	for _, w := range rows {
		if w.HDRootID != c.HDRootID {
			continue
		}
		if _, ok := members[w.ID]; ok {
			members[w.ID] = w
			found++
			continue
		}
		if child.ID != "" || w.Role != c.Role || w.DerivationPath != custody.FormatSolanaDerivationPath(uint32(len(c.WalletIDs))) {
			return nil, child, custody.ErrPolicyConflict
		}
		child = w
	}
	if found != len(c.WalletIDs) {
		return nil, child, custody.ErrPolicyConflict
	}
	return members, child, nil
}

func (s *Service) DeriveNextWalletInCluster(ctx context.Context, clusterID, name, rpcURL string) (WalletCluster, custody.WalletPublic, error) {
	s.clusterOps.Lock()
	defer s.clusterOps.Unlock()
	var child custody.WalletPublic
	c, err := s.cluster(ctx, clusterID, false)
	if err != nil {
		return c, child, err
	}
	if c.Frozen || c.HDRootID == "" {
		return c, child, custody.ErrPolicyConflict
	}
	tmpl, err := c.policyTemplate()
	if err != nil {
		return c, child, err
	}
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return c, child, errors.New("custody signer unavailable")
	}
	members, child, err := c.members(ctx, svc)
	if err != nil {
		return c, child, err
	}
	for _, w := range members {
		if w.Policy.Frozen {
			return c, child, custody.ErrPolicyConflict
		}
	}
	if child.ID != "" && strings.TrimSpace(name) != "" && strings.TrimSpace(name) != child.Name {
		return c, child, custody.ErrPolicyConflict
	}
	if child.ID == "" {
		child, err = svc.DeriveNextClusterWallet(ctx, c.HDRootID, strings.TrimSpace(name), c.Role, strings.TrimSpace(rpcURL), tmpl...)
		if err != nil {
			return c, child, err
		}
	}
	c, err = s.commitCluster(c, child.ID, false)
	return c, child, err
}

// PrepareClusterExport binds both owner confirmation and export to one resolved root.
func (s *Service) PrepareClusterExport(ctx context.Context, id, passphrase string) (string, func(context.Context) ([]byte, string, error), error) {
	c, err := s.cluster(ctx, id, true)
	if err != nil {
		return "", nil, err
	}
	if c.HDRootID == "" {
		return "", nil, ErrClusterNotFound
	}
	return c.HDRootID, func(auth context.Context) ([]byte, string, error) {
		svc, err := s.Backend()
		if err != nil || svc == nil {
			return nil, "", errors.New("custody signer unavailable")
		}
		return svc.ExportEncryptedHDRootRecovery(auth, c.HDRootID, passphrase, "owner")
	}, nil
}

func (s *Service) SetWalletClusterFreeze(ctx context.Context, clusterID string, frozen bool, reason string) (WalletCluster, int, error) {
	s.clusterOps.Lock()
	defer s.clusterOps.Unlock()
	target, err := s.cluster(ctx, clusterID, false)
	if err != nil {
		return target, 0, err
	}
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return target, 0, errors.New("custody signer unavailable")
	}
	members, extra, err := target.members(ctx, svc)
	if err != nil {
		return target, 0, err
	}
	if extra.ID != "" {
		return target, 0, custody.ErrPolicyConflict
	}
	reason = nonEmpty(reason, "Cluster freeze")
	updated := 0
	var firstErr error
	for _, wid := range target.WalletIDs {
		policy := members[wid].Policy
		if policy.Frozen == frozen && (!frozen || policy.FreezeReason == reason) {
			updated++
			continue
		}
		if _, fErr := svc.SetFreeze(ctx, wid, frozen, reason, "owner-cluster"); fErr != nil {
			if firstErr == nil {
				firstErr = fErr
			}
		} else {
			updated++
		}
	}
	if firstErr != nil {
		return target, updated, fmt.Errorf("cluster freeze update failed (%d/%d wallets updated): %w", updated, len(target.WalletIDs), firstErr)
	}

	target, err = s.commitCluster(target, "", frozen)
	return target, updated, err
}

func (s *Service) RenameWalletCluster(_ context.Context, clusterID, name string) (WalletCluster, error) {
	s.clusterOps.Lock()
	defer s.clusterOps.Unlock()
	cleanID := strings.TrimSpace(clusterID)
	cleanName := strings.TrimSpace(name)
	if cleanID == "" {
		return WalletCluster{}, errors.New("cluster id is required")
	}
	if rc := len([]rune(cleanName)); rc < 1 || rc > 64 {
		return WalletCluster{}, errors.New("cluster name must be 1..64 characters")
	}
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return WalletCluster{}, err
	}
	for i := range list {
		if list[i].ID == cleanID {
			list[i].Name = cleanName
			list[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveWalletClustersLocked(list); err != nil {
				return WalletCluster{}, err
			}
			return list[i], nil
		}
	}
	return WalletCluster{}, ErrClusterNotFound
}

func (s *Service) DeleteWalletCluster(_ context.Context, clusterID string) error {
	clean := strings.TrimSpace(clusterID)
	s.clusterOps.Lock()
	defer s.clusterOps.Unlock()
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return err
	}
	next := make([]WalletCluster, 0, len(list))
	found := false
	for _, c := range list {
		if c.ID == clean {
			found = true
			continue
		}
		next = append(next, c)
	}
	if !found {
		return ErrClusterNotFound
	}
	return s.saveWalletClustersLocked(next)
}

func (s *Service) ResolveTargetWallets(ctx context.Context, clusterID string, explicitIDs []string, allWallets []custody.WalletPublic) ([]custody.WalletPublic, error) {
	wanted := map[string]bool{}
	if strings.TrimSpace(clusterID) != "" {
		cluster, err := s.cluster(ctx, clusterID, false)
		if err != nil {
			return nil, err
		}
		for _, id := range cluster.WalletIDs {
			wanted[id] = true
		}
	}
	for _, id := range explicitIDs {
		if t := strings.TrimSpace(id); t != "" {
			wanted[t] = true
		}
	}
	out := make([]custody.WalletPublic, 0, len(allWallets))
	implicitAll := strings.TrimSpace(clusterID) == "" && len(explicitIDs) == 0
	addresses := make(map[[2]string]bool)
	for _, w := range allWallets {
		if implicitAll && w.Role == custody.RoleVault || !implicitAll && !wanted[w.ID] {
			continue
		}
		key := [2]string{w.RPC.Cluster, w.PublicKey}
		if w.PublicKey != "" && addresses[key] {
			return nil, custody.ErrPolicyConflict
		}
		addresses[key] = true
		delete(wanted, w.ID)
		out = append(out, w)
	}
	if len(wanted) > 0 {
		return nil, custody.ErrWalletNotFound
	}
	return out, nil
}
