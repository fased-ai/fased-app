package onchain

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
)

const (
	FcodVaultMagic                    = "FCODVLT!"
	FcodVaultSpace                    = 320
	FcodVirtualShares          uint64 = 1_000
	FcodVirtualAssets          uint64 = 1_000
	FcodTimelockSecs           int64  = 86_400
	FcodStakingDevnetProgramID        = "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG"
	FcodStakingDevnetMint             = "DEWEH6Z8ft6oJ4nyD9HXXo8Ld7TkJVKyKGEY9HJ5H8hc"
	FcodIxInitialize           uint8  = 0
	FcodIxDeposit              uint8  = 1
	FcodIxRedeemInstant        uint8  = 2
	FcodIxFundRewards          uint8  = 3
	FcodIxSetPause             uint8  = 4
	FcodIxSetConfig            uint8  = 5
	FcodIxSyncStream           uint8  = 6
	FcodIxRotateAdmins         uint8  = 7
)

// FcodVaultPDAs holds the canonical PDAs for the Fcode Lab Liquid xFCOD SPL Share Vault.
type FcodVaultPDAs struct {
	VaultState    string
	VaultBump     uint8
	XfcodMint     string
	XfcodMintBump uint8
	FcodVault     string
	FcodVaultBump uint8
}

// DeriveFcodVaultPDAs derives ["fcod-vault", mint], ["xfcod-mint", mint], and ["fcod-vault-ata", mint].
func DeriveFcodVaultPDAs(programID, fcodMint string) (FcodVaultPDAs, error) {
	mintBytes, err := Key(fcodMint)
	if err != nil {
		return FcodVaultPDAs{}, fmt.Errorf("invalid fcod mint: %w", err)
	}
	vaultAddr, vaultBump, err := FindProgramAddress(programID, []byte("fcod-vault"), mintBytes)
	if err != nil {
		return FcodVaultPDAs{}, err
	}
	xfcodAddr, xfcodBump, err := FindProgramAddress(programID, []byte("xfcod-mint"), mintBytes)
	if err != nil {
		return FcodVaultPDAs{}, err
	}
	ataAddr, ataBump, err := FindProgramAddress(programID, []byte("fcod-vault-ata"), mintBytes)
	if err != nil {
		return FcodVaultPDAs{}, err
	}
	return FcodVaultPDAs{
		VaultState:    vaultAddr,
		VaultBump:     vaultBump,
		XfcodMint:     xfcodAddr,
		XfcodMintBump: xfcodBump,
		FcodVault:     ataAddr,
		FcodVaultBump: ataBump,
	}, nil
}

// FcodVaultState is the 320-byte on-chain account layout for the FCOD/xFCOD SPL Share Vault.
type FcodVaultState struct {
	Version               uint8
	Paused                bool
	ExitFeeBps            uint16
	VaultBump             uint8
	XfcodMintBump         uint8
	FcodVaultBump         uint8
	Decimals              uint8
	Admins                [3]string
	FcodMint              string
	XfcodMint             string
	FcodVault             string
	TotalPooledFcod       uint64
	StreamRemainingFcod   uint64
	StreamLastTs          int64
	StreamEndTs           int64
	StreamDurationSecs    int64
	TotalRewardsFunded    uint64
	TotalExitFeesRetained uint64
	EpochCount            uint64
	TotalShares           uint64
	PendingActionHash     [32]byte
	PendingActionEta      int64
}

// DecodeFcodVaultState parses the 320-byte FCODVLT! account state (including Wave 3 total_shares & timelock fields).
func DecodeFcodVaultState(raw []byte) (FcodVaultState, error) {
	if len(raw) != FcodVaultSpace {
		return FcodVaultState{}, fmt.Errorf("invalid fcod vault length: %d", len(raw))
	}
	if string(raw[:8]) != FcodVaultMagic {
		return FcodVaultState{}, fmt.Errorf("invalid fcod vault magic: %q", string(raw[:8]))
	}
	var pendingHash [32]byte
	copy(pendingHash[:], raw[280:312])
	return FcodVaultState{
		Version:               raw[8],
		Paused:                raw[9] == 1,
		ExitFeeBps:            binary.LittleEndian.Uint16(raw[10:12]),
		VaultBump:             raw[12],
		XfcodMintBump:         raw[13],
		FcodVaultBump:         raw[14],
		Decimals:              raw[15],
		Admins:                [3]string{Base58(raw[16:48]), Base58(raw[48:80]), Base58(raw[80:112])},
		FcodMint:              Base58(raw[112:144]),
		XfcodMint:             Base58(raw[144:176]),
		FcodVault:             Base58(raw[176:208]),
		TotalPooledFcod:       binary.LittleEndian.Uint64(raw[208:216]),
		StreamRemainingFcod:   binary.LittleEndian.Uint64(raw[216:224]),
		StreamLastTs:          int64(binary.LittleEndian.Uint64(raw[224:232])),
		StreamEndTs:           int64(binary.LittleEndian.Uint64(raw[232:240])),
		StreamDurationSecs:    int64(binary.LittleEndian.Uint64(raw[240:248])),
		TotalRewardsFunded:    binary.LittleEndian.Uint64(raw[248:256]),
		TotalExitFeesRetained: binary.LittleEndian.Uint64(raw[256:264]),
		EpochCount:            binary.LittleEndian.Uint64(raw[264:272]),
		TotalShares:           binary.LittleEndian.Uint64(raw[272:280]),
		PendingActionHash:     pendingHash,
		PendingActionEta:      int64(binary.LittleEndian.Uint64(raw[312:320])),
	}, nil
}

// FcodVaultProjection holds exact stream-projected share math at nowSec.
type FcodVaultProjection struct {
	TotalPooledFcod     uint64
	StreamRemainingFcod uint64
	EffectiveAssetsFcod uint64
	TotalShares         uint64
	XfcodSupply         uint64
	ExchangeRateE9      uint64
	ExchangeRate        float64
	AnnualizedApyPct    float64
}

// ProjectFcodVaultAt linearly releases streamed FCOD rewards up to nowSec and
// calculates exact exchange rate (with ERC-4626 virtual offsets) and annualized APY
// over remaining stream time, preferring internally tracked state.TotalShares with
// one-time legacy fallback to xfcodSupply on pre-upgrade vaults.
func ProjectFcodVaultAt(state FcodVaultState, xfcodSupply uint64, nowSec int64) FcodVaultProjection {
	totalPooled := state.TotalPooledFcod
	streamRem := state.StreamRemainingFcod
	totalShares := state.TotalShares
	if totalShares == 0 && totalPooled > 0 && xfcodSupply > 0 {
		totalShares = xfcodSupply
	}
	if streamRem > 0 && totalShares > 0 && (nowSec > state.StreamLastTs || nowSec >= state.StreamEndTs) {
		var release uint64
		if nowSec >= state.StreamEndTs || state.StreamEndTs <= state.StreamLastTs {
			release = streamRem
		} else {
			elapsed := big.NewInt(nowSec - state.StreamLastTs)
			span := big.NewInt(state.StreamEndTs - state.StreamLastTs)
			num := new(big.Int).Mul(new(big.Int).SetUint64(streamRem), elapsed)
			q := new(big.Int).Div(num, span)
			if q.IsUint64() {
				release = q.Uint64()
			} else {
				release = streamRem
			}
			if release > streamRem {
				release = streamRem
			}
		}
		streamRem -= release
	}
	var effectiveAssets uint64
	if totalPooled >= streamRem {
		effectiveAssets = totalPooled - streamRem
	}
	exchangeRateE9 := uint64(1_000_000_000)
	if totalShares > 0 {
		numAssets := new(big.Int).Add(new(big.Int).SetUint64(effectiveAssets), new(big.Int).SetUint64(FcodVirtualAssets))
		denShares := new(big.Int).Add(new(big.Int).SetUint64(totalShares), new(big.Int).SetUint64(FcodVirtualShares))
		num := new(big.Int).Mul(numAssets, big.NewInt(1_000_000_000))
		q := new(big.Int).Div(num, denShares)
		if q.IsUint64() {
			exchangeRateE9 = q.Uint64()
		}
	}
	var apyPct float64
	if streamRem > 0 && effectiveAssets > 0 && state.StreamEndTs > nowSec {
		remSec := float64(state.StreamEndTs - nowSec)
		if remSec < 60 {
			remSec = 60
		}
		// Remaining stream rate annualized cleanly over remaining stream duration (exact linear stream rate).
		apyPct = (float64(streamRem) / float64(effectiveAssets)) * (31_536_000.0 / remSec) * 100.0
		if math.IsNaN(apyPct) || math.IsInf(apyPct, 0) || apyPct < 0 {
			apyPct = 0
		} else if apyPct > 5000 {
			apyPct = 5000
		}
		apyPct = math.Round(apyPct*100) / 100
	}
	return FcodVaultProjection{
		TotalPooledFcod:     totalPooled,
		StreamRemainingFcod: streamRem,
		EffectiveAssetsFcod: effectiveAssets,
		TotalShares:         totalShares,
		XfcodSupply:         xfcodSupply,
		ExchangeRateE9:      exchangeRateE9,
		ExchangeRate:        float64(exchangeRateE9) / 1e9,
		AnnualizedApyPct:    apyPct,
	}
}

// QuoteFcodDepositShares mirrors on-chain fcode-staking quote_deposit_shares with ERC-4626 virtual offsets.
func QuoteFcodDepositShares(amount, effectiveAssets, totalShares uint64) uint64 {
	if amount == 0 {
		return 0
	}
	numShares := new(big.Int).Add(new(big.Int).SetUint64(totalShares), new(big.Int).SetUint64(FcodVirtualShares))
	denAssets := new(big.Int).Add(new(big.Int).SetUint64(effectiveAssets), new(big.Int).SetUint64(FcodVirtualAssets))
	num := new(big.Int).Mul(new(big.Int).SetUint64(amount), numShares)
	q := new(big.Int).Div(num, denAssets)
	if !q.IsUint64() {
		return math.MaxUint64
	}
	return q.Uint64()
}

// QuoteFcodRedeemInstant mirrors on-chain fcode-staking quote_redeem_instant (ERC-4626 virtual offsets,
// ceiling exit fee, 0% exit fee when redeeming all remaining shares, and zero dust floor).
func QuoteFcodRedeemInstant(shares, effectiveAssets, totalShares uint64, exitFeeBps uint16) (gross, fee, net uint64) {
	if shares == 0 || totalShares == 0 || shares > totalShares {
		return 0, 0, 0
	}
	remaining := totalShares - shares
	if remaining == 0 {
		return effectiveAssets, 0, effectiveAssets
	}
	numAssets := new(big.Int).Add(new(big.Int).SetUint64(effectiveAssets), new(big.Int).SetUint64(FcodVirtualAssets))
	denShares := new(big.Int).Add(new(big.Int).SetUint64(totalShares), new(big.Int).SetUint64(FcodVirtualShares))
	gBig := new(big.Int).Div(new(big.Int).Mul(new(big.Int).SetUint64(shares), numAssets), denShares)
	if gBig.IsUint64() {
		gross = gBig.Uint64()
	} else {
		gross = effectiveAssets
	}
	if gross > effectiveAssets {
		gross = effectiveAssets
	}
	if exitFeeBps > 0 && gross > 0 {
		fBig := new(big.Int).Mul(new(big.Int).SetUint64(gross), new(big.Int).SetUint64(uint64(exitFeeBps)))
		fBig.Add(fBig, big.NewInt(9_999))
		fBig.Div(fBig, big.NewInt(10_000))
		if fBig.IsUint64() {
			fee = fBig.Uint64()
		}
		if fee > gross {
			fee = gross
		}
	}
	net = gross - fee
	return gross, fee, net
}

// FcodBuybackMemo is the decoded SPL-Memo JSON receipt attached to FundRewards transactions.
type FcodBuybackMemo struct {
	Epoch        uint64
	Period       string
	GrossSol     *float64
	InfraSol     *float64
	NetSol       *float64
	ShareBps     uint16
	BuybackSol   *float64
	FcodStreamed *float64
}

var fcodMemoPrefixRe = regexp.MustCompile(`^\[[0-9]+\]\s*`)

// ParseFcodBuybackMemo decodes `[len] {"v":1,"ep":...}` memo logs from FundRewards txs.
func ParseFcodBuybackMemo(raw string) (*FcodBuybackMemo, bool) {
	if len(raw) == 0 || len(raw) > 512 {
		return nil, false
	}
	cleaned := strings.TrimSpace(fcodMemoPrefixRe.ReplaceAllString(raw, ""))
	if !strings.HasPrefix(cleaned, "{") || !strings.HasSuffix(cleaned, "}") {
		return nil, false
	}
	var obj struct {
		V        int      `json:"v"`
		Ep       int64    `json:"ep"`
		P        string   `json:"p"`
		GrossSol *float64 `json:"grossSol"`
		InfraSol *float64 `json:"infraSol"`
		NetSol   *float64 `json:"netSol"`
		Bps      *int     `json:"bps"`
		BuySol   *float64 `json:"buySol"`
		Fcod     *float64 `json:"fcod"`
	}
	if err := json.Unmarshal([]byte(cleaned), &obj); err != nil {
		return nil, false
	}
	if obj.V != 1 || obj.Ep < 1 {
		return nil, false
	}
	cleanNum := func(v *float64) *float64 {
		if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
			return nil
		}
		cp := *v
		return &cp
	}
	shareBps := uint16(500)
	if obj.Bps != nil && *obj.Bps >= 0 && *obj.Bps <= 10000 {
		shareBps = uint16(*obj.Bps)
	}
	period := obj.P
	if len(period) > 32 {
		period = period[:32]
	}
	return &FcodBuybackMemo{
		Epoch:        uint64(obj.Ep),
		Period:       period,
		GrossSol:     cleanNum(obj.GrossSol),
		InfraSol:     cleanNum(obj.InfraSol),
		NetSol:       cleanNum(obj.NetSol),
		ShareBps:     shareBps,
		BuybackSol:   cleanNum(obj.BuySol),
		FcodStreamed: cleanNum(obj.Fcod),
	}, true
}

// FcodStakeTxParams parameterizes an FCOD Deposit (Tag 1) or RedeemInstant (Tag 2) transaction.
type FcodStakeTxParams struct {
	ProgramID string
	FcodMint  string
	Owner     [32]byte
	Blockhash [32]byte
	Amount    uint64
	MinOut    uint64
	CreateATA bool
	ComputeCU uint32
	MicroLam  uint64
}

func buildFcodVaultMessage(tag uint8, p FcodStakeTxParams) ([]byte, error) {
	if p.Amount == 0 {
		return nil, errors.New("amount must be > 0")
	}
	minOut := p.MinOut
	if minOut == 0 {
		minOut = 1
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	fcodMintPK, err := mustKey32(p.FcodMint)
	if err != nil {
		return nil, err
	}
	pdas, err := DeriveFcodVaultPDAs(p.ProgramID, p.FcodMint)
	if err != nil {
		return nil, err
	}
	vaultPK, err := mustKey32(pdas.VaultState)
	if err != nil {
		return nil, err
	}
	xfcodMintPK, err := mustKey32(pdas.XfcodMint)
	if err != nil {
		return nil, err
	}
	fcodVaultPK, err := mustKey32(pdas.FcodVault)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	userFcodATAB58, err := WENMiningAssociatedTokenAddress(ownerB58, p.FcodMint)
	if err != nil {
		return nil, err
	}
	userXfcodATAB58, err := WENMiningAssociatedTokenAddress(ownerB58, pdas.XfcodMint)
	if err != nil {
		return nil, err
	}
	userFcodATA, err := mustKey32(userFcodATAB58)
	if err != nil {
		return nil, err
	}
	userXfcodATA, err := mustKey32(userXfcodATAB58)
	if err != nil {
		return nil, err
	}
	tokPK, err := mustKey32(Token)
	if err != nil {
		return nil, err
	}

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	if p.CreateATA {
		if tag == FcodIxDeposit {
			if err := b.appendCreateATAIdempotent(iPayer, userXfcodATA, p.Owner, xfcodMintPK); err != nil {
				return nil, err
			}
		} else {
			if err := b.appendCreateATAIdempotent(iPayer, userFcodATA, p.Owner, fcodMintPK); err != nil {
				return nil, err
			}
		}
	}
	iVault := b.addKey(vaultPK, false, true)
	iXfcodMint := b.addKey(xfcodMintPK, false, true)
	iFcodVault := b.addKey(fcodVaultPK, false, true)
	iUserFcod := b.addKey(userFcodATA, false, true)
	iUserXfcod := b.addKey(userXfcodATA, false, true)
	iUser := b.addKey(p.Owner, true, true)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data [17]byte
	data[0] = tag
	binary.LittleEndian.PutUint64(data[1:9], p.Amount)
	binary.LittleEndian.PutUint64(data[9:17], minOut)

	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iVault, iXfcodMint, iFcodVault, iUserFcod, iUserXfcod, iUser, iTok},
		data:     data[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildFcodDepositMessage builds a Deposit (Tag 1) transaction exchanging FCOD for xFCOD shares.
func BuildFcodDepositMessage(p FcodStakeTxParams) ([]byte, error) {
	return buildFcodVaultMessage(FcodIxDeposit, p)
}

// BuildFcodRedeemInstantMessage builds a RedeemInstant (Tag 2) transaction burning xFCOD for FCOD.
func BuildFcodRedeemInstantMessage(p FcodStakeTxParams) ([]byte, error) {
	return buildFcodVaultMessage(FcodIxRedeemInstant, p)
}
