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
	FcodVaultMagic            = "FCODVLT!"
	FcodVaultSpace            = 320
	FcodIxInitialize    uint8 = 0
	FcodIxDeposit       uint8 = 1
	FcodIxRedeemInstant uint8 = 2
	FcodIxFundRewards   uint8 = 3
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
}

// DecodeFcodVaultState parses the 320-byte FCODVLT! account state.
func DecodeFcodVaultState(raw []byte) (FcodVaultState, error) {
	if len(raw) != FcodVaultSpace {
		return FcodVaultState{}, fmt.Errorf("invalid fcod vault length: %d", len(raw))
	}
	if string(raw[:8]) != FcodVaultMagic {
		return FcodVaultState{}, fmt.Errorf("invalid fcod vault magic: %q", string(raw[:8]))
	}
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
	}, nil
}

// FcodVaultProjection holds exact stream-projected share math at nowSec.
type FcodVaultProjection struct {
	TotalPooledFcod     uint64
	StreamRemainingFcod uint64
	EffectiveAssetsFcod uint64
	XfcodSupply         uint64
	ExchangeRateE9      uint64
	ExchangeRate        float64
	AnnualizedApyPct    float64
}

// ProjectFcodVaultAt linearly releases streamed FCOD rewards up to nowSec and
// calculates exact exchange rate and annualized APY over remaining stream time
// (guarding against zero effective assets and avoiding full-epoch inflation).
func ProjectFcodVaultAt(state FcodVaultState, xfcodSupply uint64, nowSec int64) FcodVaultProjection {
	totalPooled := state.TotalPooledFcod
	streamRem := state.StreamRemainingFcod
	if streamRem > 0 && xfcodSupply > 0 && (nowSec > state.StreamLastTs || nowSec >= state.StreamEndTs) {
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
	if xfcodSupply > 0 {
		num := new(big.Int).Mul(new(big.Int).SetUint64(effectiveAssets), big.NewInt(1_000_000_000))
		q := new(big.Int).Div(num, new(big.Int).SetUint64(xfcodSupply))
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
		XfcodSupply:         xfcodSupply,
		ExchangeRateE9:      exchangeRateE9,
		ExchangeRate:        float64(exchangeRateE9) / 1e9,
		AnnualizedApyPct:    apyPct,
	}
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
