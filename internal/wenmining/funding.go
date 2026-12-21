package wenmining

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const sysvarOwner = "Sysvar1111111111111111111111111111111111111"

type FundingQuote struct {
	WalletID string `json:"walletId"`
	Cluster  string `json:"cluster"`
	Slot     uint64 `json:"roundSlot"`
	Balance  uint64 `json:"balanceLamports,string"`
	Rent     uint64 `json:"rentLamports,string"`
	Fees     uint64 `json:"feeLamports,string"`
	Reserve  uint64 `json:"reserveLamports,string"`
}

var errFunding = errors.New("mining funding check")

// FundingShortfall means the signer has not prepared or sent a commit.
// A missing quote or an RPC failure must never be treated as a balance.
type FundingShortfall struct {
	Required uint64
	Short    uint64
}

func (s *FundingShortfall) Error() string {
	return fmt.Sprintf("%s: need %d.%09d SOL including rent, estimated fees and reserve (short %d.%09d SOL)", errFunding, s.Required/1e9, s.Required%1e9, s.Short/1e9, s.Short%1e9)
}

func (*FundingShortfall) Unwrap() error { return errFunding }

func (q FundingQuote) check(amount uint64) error {
	total := amount
	for _, v := range []uint64{q.Reserve, q.Rent, q.Fees} {
		if v > math.MaxUint64-total || amount == 0 {
			return fmt.Errorf("%w: invalid minimum", errFunding)
		}
		total += v
	}
	if q.Balance < total {
		return &FundingShortfall{Required: total, Short: total - q.Balance}
	}
	return nil
}

type fundingPlan struct {
	slot, nonce                       uint64
	index                             uint32
	shard                             uint8
	legs, rounds                      int
	open, autoClaim, btc, boundedTask bool
}
type fundingAccount struct {
	address, owner string
	space          int
}

func (p fundingPlan) accounts(b clusterBinding, pub string) ([]fundingAccount, error) {
	if p.slot == 0 || p.legs < 1 || p.legs > 5 || p.rounds < 1 || p.rounds > 144 || p.nonce > math.MaxUint64-uint64(p.legs-1) || p.index > math.MaxUint32-uint32(p.legs-1) {
		return nil, errors.New("invalid mining funding plan")
	}
	rk, err := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, p.slot)
	if err != nil {
		return nil, err
	}
	var ac []fundingAccount
	if p.autoClaim {
		mints := []string{b.Mint}
		if p.btc {
			mints = append(mints, b.BTCMint)
		}
		for _, mint := range mints {
			addr, err := onchain.WENMiningAssociatedTokenAddress(pub, mint)
			if err != nil {
				return nil, err
			}
			ac = append(ac, fundingAccount{addr, custody.SolanaTokenProgram, 165})
		}
	}
	if p.open {
		ac = append(ac, fundingAccount{rk, b.ProgramID, onchain.WENMiningSpaceRound})
	}
	if p.shard != onchain.WENMiningUnshardedShardID {
		addr, err := onchain.WENMiningShardPDA(b.ProgramID, rk, p.shard)
		if err != nil {
			return nil, err
		}
		ac = append(ac, fundingAccount{addr, b.ProgramID, onchain.WENMiningSpaceRoundShard})
	}
	for page := p.index / onchain.WENMiningPageEntries; page <= (p.index+uint32(p.legs-1))/onchain.WENMiningPageEntries; page++ {
		var addr string
		if p.shard == onchain.WENMiningUnshardedShardID {
			addr, err = onchain.WENMiningPagePDA(b.ProgramID, rk, page)
		} else {
			addr, err = onchain.WENMiningShardPagePDA(b.ProgramID, rk, p.shard, page)
		}
		if err != nil {
			return nil, err
		}
		ac = append(ac, fundingAccount{addr, b.ProgramID, onchain.WENMiningSpacePage})
	}
	for group := p.nonce / 64; group <= (p.nonce+uint64(p.legs-1))/64; group++ {
		addr, err := onchain.WENMiningNoncePDA(b.ProgramID, rk, pub, group)
		if err != nil {
			return nil, err
		}
		ac = append(ac, fundingAccount{addr, b.ProgramID, onchain.WENMiningSpaceNonce})
	}
	return ac, nil
}

func (p fundingPlan) quote(ac []fundingAccount, data [][]byte, owners []string, balances []uint64, reserve uint64) (FundingQuote, error) {
	n := len(ac) + 2
	if len(data) != n || len(owners) != n || len(balances) != n || owners[1] != sysvarOwner || len(data[1]) != 17 || (owners[0] != custody.SolanaSystemProgram && !(owners[0] == "" && balances[0] == 0)) || len(data[0]) != 0 {
		return FundingQuote{}, errors.New("wallet or rent data unavailable")
	}
	// Solana Rent sysvar: lamports per byte-year, exemption threshold, burn percent.
	rate := binary.LittleEndian.Uint64(data[1])
	threshold := math.Float64frombits(binary.LittleEndian.Uint64(data[1][8:]))
	if rate == 0 || rate > math.MaxUint32 || (threshold != 1 && threshold != 2) || data[1][16] > 100 {
		return FundingQuote{}, errors.New("unsupported rent parameters")
	}
	perByte := rate * uint64(threshold)
	q := FundingQuote{Slot: p.slot, Balance: balances[0], Reserve: reserve}
	// One commit per round, one reveal per page and one close per nonce group.
	// Budget separate principal, token and possible BTC payouts when auto-claiming.
	perPage := uint64(1)
	if p.autoClaim {
		perPage += 2
		if p.btc {
			perPage++
		}
	}
	ops := uint64(1)
	for i, a := range ac {
		j := i + 2
		if owners[j] == "" && len(data[j]) == 0 && balances[j] == 0 {
			q.Rent += uint64(a.space+128) * perByte
		} else if owners[j] != a.owner || len(data[j]) != a.space || balances[j] == 0 {
			return FundingQuote{}, errors.New("unexpected mining account data")
		}
		switch a.space {
		case onchain.WENMiningSpacePage:
			ops += perPage
		case onchain.WENMiningSpaceNonce:
			ops++
		}
	}
	// Later rounds have no known occupancy. Assume a new shard, page and nonce
	// each time, with no rent refunds or winnings available to fund the schedule.
	later := uint64(p.rounds - 1)
	q.Rent += later * (onchain.WENMiningSpaceRoundShard + onchain.WENMiningSpacePage + onchain.WENMiningSpaceNonce + 3*128) * perByte
	perTx := custody.MiningFeeEstimateLamports
	if p.boundedTask {
		perTx = custody.MiningTaskFeeReserveLamports
	}
	q.Fees = (ops + later*(2+perPage)) * perTx
	return q, nil
}

func (e *Engine) nextMiningNonce(ctx context.Context, wid, c string, slot uint64) (uint64, error) {
	var nonce uint64
	err := e.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(nonce),0)+1 FROM mining_entries WHERE wallet_id=? AND cluster=? AND round_slot=? AND kind='commit'`, wid, c, slot).Scan(&nonce)
	return nonce, err
}

func (e *Engine) Funding(ctx context.Context, c, wid string, slot uint64, legs, rounds int) (FundingQuote, error) {
	return e.fundingQuote(ctx, c, wid, fundingPlan{slot: slot, legs: legs, rounds: rounds}, false)
}

var ErrTaskCostLimit = errors.New("mining fee or rent allowance exceeded")

func (e *Engine) checkCommitFunding(ctx context.Context, c, wid string, p fundingPlan, amount uint64, limits ...*TaskLimit) error {
	var q FundingQuote
	if e.fixture {
		if e.fixtureFunding == nil {
			return nil
		}
		q = e.fixtureFunding(wid)
	} else {
		p.rounds = 1
		p.boundedTask = len(limits) > 0 && limits[0] != nil && limits[0].FeeLimit != 0
		var err error
		q, err = e.fundingQuote(ctx, c, wid, p, true)
		if err != nil {
			return fmt.Errorf("%w: %w", errFunding, err)
		}
	}
	if len(limits) > 0 && limits[0] != nil {
		l := limits[0]
		if l.FeeLimit != 0 && q.Fees > l.FeeLimit || l.RentLimit != 0 && q.Rent > l.RentLimit {
			return ErrTaskCostLimit
		}
	}
	return q.check(amount)
}

func (e *Engine) fundingQuote(ctx context.Context, c, wid string, p fundingPlan, exact bool) (FundingQuote, error) {
	if strings.TrimSpace(wid) == "" || (c != "devnet" && c != "mainnet-beta") || p.legs < 1 || p.legs > 5 || p.rounds < 1 || p.rounds > 144 {
		return FundingQuote{}, errors.New("invalid funding request")
	}
	w := e.resolveMiningWallet(ctx, c, wid)
	if w == nil || w.ID != wid || w.Policy.Mining == nil {
		return FundingQuote{}, errors.New("mining wallet unavailable")
	}
	b := e.resolveClusterBinding(ctx, c)
	if !b.Enabled {
		return FundingQuote{}, errors.New("mining cluster unavailable")
	}
	snap := e.readGlobalOnlySnapshot(ctx, c)
	current := e.roundTelemetryFromSnapshot(ctx, c, snap).RoundSlot
	if current == 0 || snap.Runtime == nil || p.slot < current || (exact && p.slot != current) {
		return FundingQuote{}, errors.New("refresh the mining round to check funding")
	}
	p.btc = snap.Runtime.Phase != 0
	p.autoClaim = w.Policy.Mining.AutoClaim
	if !exact {
		var err error
		if p.slot == current {
			if snap.Round == nil {
				p.open = true
				p.shard = onchain.WENMiningUnshardedShardID
			} else {
				p.shard, p.index, err = selectBestCommitShard(snap.Round, snap.Shards, 0, false, p.legs)
				if err != nil {
					return FundingQuote{}, err
				}
			}
		}
		p.nonce, err = e.nextMiningNonce(ctx, wid, c, p.slot)
		if err != nil {
			return FundingQuote{}, err
		}
	}
	ac, err := p.accounts(b, w.PublicKey)
	if err != nil {
		return FundingQuote{}, err
	}
	addrs := []string{w.PublicKey, onchain.SolanaSysvarRent}
	for _, a := range ac {
		addrs = append(addrs, a.address)
	}
	data, owners, balances, _, err := e.fetchAccountsWithOwners(ctx, c, wid, addrs)
	if err != nil {
		return FundingQuote{}, fmt.Errorf("cannot read mining funding accounts: %w", err)
	}
	q, err := p.quote(ac, data, owners, balances, w.Policy.MinReserveLamports)
	q.WalletID = wid
	q.Cluster = c
	return q, err
}
