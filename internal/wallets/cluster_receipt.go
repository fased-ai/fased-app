package wallets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

// Only public membership evidence crosses the preview/restore boundary.
type RecoveryEvidence struct {
	Count  int
	Digest [32]byte
}

func RecoveryMembers(rows []custody.HDRecoveryAddress) RecoveryEvidence {
	raw, _ := json.Marshal(rows)
	return RecoveryEvidence{len(rows), sha256.Sum256(raw)}
}

type recoveryEvidenceKey struct{}

func WithRecoveryEvidence(ctx context.Context, evidence RecoveryEvidence) context.Context {
	return context.WithValue(ctx, recoveryEvidenceKey{}, evidence)
}

// The existing exclusive .tmp reservation stays intact until the final
// metadata rename is durable. Never persist the archive, proof or password.
type pendingRecovery struct {
	Nonce   [16]byte
	Members RecoveryEvidence
	Name    string
	Created int64
	Prior   [32]byte
}

func clusterDigest(list []WalletCluster) [32]byte {
	raw, _ := json.Marshal(list)
	return sha256.Sum256(raw)
}

func (p pendingRecovery) cluster() WalletCluster {
	raw, _ := json.Marshal(p)
	key := sha256.Sum256(raw)
	return WalletCluster{ID: "clu_" + hex.EncodeToString(p.Members.Digest[:16]), Name: p.Name, HDRootID: "hdroot-" + hex.EncodeToString(key[:16]), Frozen: true, DerivationPathBase: "m/44'/501'/i'/0'", CreatedAt: p.Created, UpdatedAt: p.Created}
}

func (s *Service) syncClusterDir() error {
	dir, err := os.Open(s.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Service) stageRecovery(f *os.File, evidence RecoveryEvidence, name string, list []WalletCluster) (WalletCluster, error) {
	p := pendingRecovery{Members: evidence, Name: name, Created: time.Now().Unix(), Prior: clusterDigest(list)}
	rand.Read(p.Nonce[:])
	c := p.cluster()
	if evidence.Count < 1 || evidence.Count > 10000 || evidence.Digest == [32]byte{} {
		return c, custody.ErrPolicyConflict
	}
	for _, old := range list {
		if old.ID == c.ID || old.HDRootID == c.HDRootID {
			return c, custody.ErrPolicyConflict
		}
	}
	if err := json.NewEncoder(f).Encode(p); err != nil {
		return c, err
	}
	if err := f.Sync(); err != nil {
		return c, err
	}
	return c, s.syncClusterDir()
}

// Caller holds walletClustersMu. Never truncate the only copy of the
// operation identity, including if publication itself is interrupted.
func (s *Service) publishRecovery(f *os.File, list []WalletCluster, c WalletCluster) error {
	valid := func() bool {
		a, e := f.Stat()
		b, e2 := os.Lstat(f.Name())
		return e == nil && e2 == nil && os.SameFile(a, b)
	}
	if !valid() {
		return custody.ErrPolicyConflict
	}
	next := append(slices.Clone(list), c)
	current, err := s.loadWalletClustersLocked()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(next, current) {
		if !reflect.DeepEqual(list, current) {
			return custody.ErrPolicyConflict
		}
		tmp, err := os.CreateTemp(s.Dir, ".cluster-publish-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if err = s.commitClusters(tmp, next, list); err != nil {
			return err
		}
	}
	if err = s.syncClusterDir(); err != nil {
		return err
	}
	if !valid() {
		return custody.ErrPolicyConflict
	}
	if err = os.Remove(f.Name()); err != nil {
		return err
	}
	return s.syncClusterDir()
}

func (p pendingRecovery) match(rows []custody.WalletPublic) (WalletCluster, error) {
	c := p.cluster()
	members := make([]custody.HDRecoveryAddress, p.Members.Count)
	c.WalletIDs = make([]string, len(members))
	seen := map[string]bool{}
	paths := make(map[string]int, len(members))
	for i := range members {
		paths[custody.FormatSolanaDerivationPath(uint32(i))] = i
	}
	for _, w := range rows {
		if w.HDRootID != c.HDRootID {
			continue
		}
		i, ok := paths[w.DerivationPath]
		if !ok || w.ID == "" || seen[w.ID] || w.PublicKey == "" || !w.Policy.Frozen || w.Custody != custody.CustodyNativeSigner {
			return c, custody.ErrPolicyConflict
		}
		delete(paths, w.DerivationPath)
		seen[w.ID] = true
		c.WalletIDs[i] = w.ID
		members[i] = custody.HDRecoveryAddress{Address: w.PublicKey, Role: w.Role}
	}
	if len(paths) != 0 || RecoveryMembers(members) != p.Members {
		return c, custody.ErrPolicyConflict
	}
	c.Role = members[0].Role
	return c, nil
}

// Recovery is inventory-only. A missing root is never permission to rerun
// the import. Unrecognized legacy reservations remain untouched.
func (s *Service) reconcileRecovery(ctx context.Context, list []WalletCluster) ([]WalletCluster, error) {
	path := s.walletClustersPath() + ".tmp"
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return list, nil
	}
	if err != nil {
		return list, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 128<<10 {
		return list, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return list, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 128<<10+1))
	if err != nil {
		return list, err
	}
	var p pendingRecovery
	if len(data) > 128<<10 || json.Unmarshal(data, &p) != nil || p.Nonce == [16]byte{} || p.Members.Count < 1 || p.Members.Count > 10000 {
		return list, nil
	}
	c := p.cluster()
	prior := list
	if len(list) > 0 && list[len(list)-1].ID == c.ID {
		prior = list[:len(list)-1]
	}
	if clusterDigest(prior) != p.Prior {
		return list, custody.ErrPolicyConflict
	}
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return list, custody.ErrAmbiguousState
	}
	if count, err := svc.VerifyAuditChain(ctx); err != nil || count < p.Members.Count {
		return list, custody.ErrPolicyConflict
	}
	rows, err := svc.ListWallets(ctx)
	if err != nil {
		return list, err
	}
	c, err = p.match(rows)
	if err != nil {
		return list, err
	}
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	if err = s.publishRecovery(f, prior, c); err != nil {
		return list, err
	}
	return append(slices.Clone(prior), c), nil
}
