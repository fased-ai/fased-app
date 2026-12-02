package onchain

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	// Canonical Mainnet Solana DeFi pool / state / sysvar addresses.
	JitoMainnetStakePool      = "Jito4APyf642JPZPx3hGc6WWJ8zPKtRbRs4P815Awbb"
	JitoSOLMainnetMint        = "J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn"
	MarinadeMainnetState      = "8szGkuLTAux9XMgZ2vtY39jVSowEcpBfFfD8hXSEqdGC"
	MarinadeMSOLMainnetMint   = "mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So"
	MarinadeLiqPoolMSolLeg    = "7GgPYjS5Dza89wV6FpZ23kUJRG5vbQ1GM25ezspYFSoE"
	MarinadeTreasuryMSolAcct  = "B1aLzaNMeFVAyQ6f3XbbUyKcH2YPHu2fqiEagmiF23VR"
	MeteoraMainnetSOLUSDCDLMM = "BGm1tav58oGcsQJehL9WXBFXF7D27vZsKefj4xJKD5Y"
	RaydiumMainnetSOLUSDCCLMM = "3ucNos4NbumPLZNWztqGHNFFgkHeRMBQAVemeeomsUxv"
	OrcaMainnetSOLUSDCWhirl   = "Czfq3xZZDmsdGdUyrNLtRhGc47cXcZtLG4crryfu44zE"
	KaminoMainnetMarket       = "7u3HeHxYDLhnCoErrtycNokbQYbWGzLs6JSDqGAv5PfF"
	KaminoMainnetUSDCReserve  = "D6q6wuQSrifJKZYpR1M8R4YawnLDtDsMmWM1NbBmgJ59"
	SolanaSysvarClock         = "SysvarC1ock11111111111111111111111111111111"
	SolanaSysvarRent          = "SysvarRent111111111111111111111111111111111"
	SolanaSysvarInstructions  = "Sysvar1nstructions1111111111111111111111111"
	SolanaSysvarStakeHistory  = "SysvarStakeHistory1111111111111111111111111"
	SolanaStakeProgramID      = "Stake11111111111111111111111111111111111111"
)

// WrapUnsignedLegacyMessagePacket wraps a legacy Solana message into a base64 unsigned transaction
// packet with numSigners zeroed 64-byte signature slots ready for strict signer validation.
func WrapUnsignedLegacyMessagePacket(msg []byte, numSigners int) (string, error) {
	if len(msg) == 0 || numSigners < 1 || numSigners > 3 {
		return "", errors.New("invalid message or signer count")
	}
	pkt := make([]byte, 0, 1+numSigners*64+len(msg))
	pkt = append(pkt, short(numSigners)...)
	pkt = append(pkt, make([]byte, numSigners*64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt), nil
}

// ---------------------------------------------------------------------------
// 1. Jito SPL Stake Pool (SPoo1Ku8WFXoNDMHPsrGSTSG1Y47rzgn41SLUNakuHy)
// ---------------------------------------------------------------------------

// JitoStakePoolAccount holds the decoded canonical SPL StakePool fields needed
// to quote and build DepositSolWithSlippage(25) / WithdrawSolWithSlippage(26).
type JitoStakePoolAccount struct {
	StakePool         string
	ReserveStake      string
	PoolMint          string
	ManagerFeeAccount string
	TokenProgramID    string
	TotalLamports     uint64
	PoolTokenSupply   uint64
}

// DecodeJitoStakePoolAccount decodes a raw SPL StakePool account (at least 274 bytes).
func DecodeJitoStakePoolAccount(stakePoolAddr string, raw []byte) (JitoStakePoolAccount, error) {
	if len(raw) < 274 {
		return JitoStakePoolAccount{}, fmt.Errorf("Jito stake pool account too short (%d < 274)", len(raw))
	}
	if raw[0] != 1 {
		return JitoStakePoolAccount{}, fmt.Errorf("unexpected SPL StakePool account type %d", raw[0])
	}
	return JitoStakePoolAccount{
		StakePool:         strings.TrimSpace(stakePoolAddr),
		ReserveStake:      Base58(raw[130:162]),
		PoolMint:          Base58(raw[162:194]),
		ManagerFeeAccount: Base58(raw[194:226]),
		TokenProgramID:    Base58(raw[226:258]),
		TotalLamports:     binary.LittleEndian.Uint64(raw[258:266]),
		PoolTokenSupply:   binary.LittleEndian.Uint64(raw[266:274]),
	}, nil
}

// QuoteJitoDepositOut computes expected JitoSOL atoms out for lamportsIn using exact big.Int math.
func QuoteJitoDepositOut(pool JitoStakePoolAccount, lamportsIn uint64, slippageBps uint32) (expectedOut, minOut uint64) {
	if lamportsIn == 0 {
		return 0, 0
	}
	if pool.TotalLamports == 0 || pool.PoolTokenSupply == 0 {
		expectedOut = lamportsIn
	} else {
		num := new(big.Int).Mul(new(big.Int).SetUint64(lamportsIn), new(big.Int).SetUint64(pool.PoolTokenSupply))
		q := num.Div(num, new(big.Int).SetUint64(pool.TotalLamports))
		if q.IsUint64() {
			expectedOut = q.Uint64()
		}
	}
	if slippageBps > 5000 {
		slippageBps = 5000
	}
	minOut = expectedOut * uint64(10_000-slippageBps) / 10_000
	if minOut == 0 && expectedOut > 0 {
		minOut = 1
	}
	return expectedOut, minOut
}

// QuoteJitoWithdrawOut computes expected SOL lamports out for poolTokensIn using exact big.Int math.
func QuoteJitoWithdrawOut(pool JitoStakePoolAccount, poolTokensIn uint64, slippageBps uint32) (expectedOut, minOut uint64) {
	if poolTokensIn == 0 {
		return 0, 0
	}
	if pool.TotalLamports == 0 || pool.PoolTokenSupply == 0 {
		expectedOut = poolTokensIn
	} else {
		num := new(big.Int).Mul(new(big.Int).SetUint64(poolTokensIn), new(big.Int).SetUint64(pool.TotalLamports))
		q := num.Div(num, new(big.Int).SetUint64(pool.PoolTokenSupply))
		if q.IsUint64() {
			expectedOut = q.Uint64()
		}
	}
	if slippageBps > 5000 {
		slippageBps = 5000
	}
	minOut = expectedOut * uint64(10_000-slippageBps) / 10_000
	if minOut == 0 && expectedOut > 0 {
		minOut = 1
	}
	return expectedOut, minOut
}

// JitoStakeParams parameterizes a real SPL Stake Pool DepositSolWithSlippage / WithdrawSolWithSlippage tx.
type JitoStakeParams struct {
	Owner        [32]byte
	Blockhash    [32]byte
	Pool         JitoStakePoolAccount
	AmountIn     uint64
	MinAmountOut uint64
	CreateATA    bool
	ComputeCU    uint32
	MicroLam     uint64
}

// BuildJitoDepositSolWithSlippageMessage builds a real 1-signer SPL Stake Pool DepositSolWithSlippage(25) message.
func BuildJitoDepositSolWithSlippageMessage(p JitoStakeParams) ([]byte, error) {
	if p.AmountIn == 0 {
		return nil, errors.New("Jito deposit amount must be > 0")
	}
	poolPK, err := mustKey32(p.Pool.StakePool)
	if err != nil {
		return nil, err
	}
	reservePK, err := mustKey32(p.Pool.ReserveStake)
	if err != nil {
		return nil, err
	}
	poolMintPK, err := mustKey32(p.Pool.PoolMint)
	if err != nil {
		return nil, err
	}
	mgrFeePK, err := mustKey32(p.Pool.ManagerFeeAccount)
	if err != nil {
		return nil, err
	}
	withdrawAuthAddr, _, err := FindProgramAddress(JitoStakePoolProgram, poolPK[:], []byte("withdraw"))
	if err != nil {
		return nil, err
	}
	withdrawAuthPK, err := mustKey32(withdrawAuthAddr)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	ownerATAB58, err := WENMiningAssociatedTokenAddress(ownerB58, p.Pool.PoolMint)
	if err != nil {
		return nil, err
	}
	ownerATA, err := mustKey32(ownerATAB58)
	if err != nil {
		return nil, err
	}
	sysPK, err := mustKey32(System)
	if err != nil {
		return nil, err
	}
	tokPK, err := mustKey32(Token)
	if err != nil {
		return nil, err
	}
	progPK, err := mustKey32(JitoStakePoolProgram)
	if err != nil {
		return nil, err
	}

	cu := p.ComputeCU
	if cu == 0 {
		cu = 120_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	if p.CreateATA {
		if err := b.appendCreateATAIdempotent(iPayer, ownerATA, p.Owner, poolMintPK); err != nil {
			return nil, err
		}
	}
	iPool := b.addKey(poolPK, false, true)
	iWithdrawAuth := b.addKey(withdrawAuthPK, false, false)
	iReserve := b.addKey(reservePK, false, true)
	iOwnerATA := b.addKey(ownerATA, false, true)
	iMgrFee := b.addKey(mgrFeePK, false, true)
	iPoolMint := b.addKey(poolMintPK, false, true)
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data [17]byte
	data[0] = 25 // DepositSolWithSlippage
	binary.LittleEndian.PutUint64(data[1:9], p.AmountIn)
	binary.LittleEndian.PutUint64(data[9:17], p.MinAmountOut)

	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPool, iWithdrawAuth, iReserve, iPayer, iOwnerATA,
			iMgrFee, iOwnerATA, iPoolMint, iSys, iTok,
		},
		data: data[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildJitoWithdrawSolWithSlippageMessage builds a real 1-signer SPL Stake Pool WithdrawSolWithSlippage(26) message.
func BuildJitoWithdrawSolWithSlippageMessage(p JitoStakeParams) ([]byte, error) {
	if p.AmountIn == 0 {
		return nil, errors.New("Jito withdraw amount must be > 0")
	}
	poolPK, err := mustKey32(p.Pool.StakePool)
	if err != nil {
		return nil, err
	}
	reservePK, err := mustKey32(p.Pool.ReserveStake)
	if err != nil {
		return nil, err
	}
	poolMintPK, err := mustKey32(p.Pool.PoolMint)
	if err != nil {
		return nil, err
	}
	mgrFeePK, err := mustKey32(p.Pool.ManagerFeeAccount)
	if err != nil {
		return nil, err
	}
	withdrawAuthAddr, _, err := FindProgramAddress(JitoStakePoolProgram, poolPK[:], []byte("withdraw"))
	if err != nil {
		return nil, err
	}
	withdrawAuthPK, err := mustKey32(withdrawAuthAddr)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	ownerATAB58, err := WENMiningAssociatedTokenAddress(ownerB58, p.Pool.PoolMint)
	if err != nil {
		return nil, err
	}
	ownerATA, err := mustKey32(ownerATAB58)
	if err != nil {
		return nil, err
	}
	clockPK, _ := mustKey32(SolanaSysvarClock)
	stakeHistPK, _ := mustKey32(SolanaSysvarStakeHistory)
	stakeProgPK, _ := mustKey32(SolanaStakeProgramID)
	tokPK, _ := mustKey32(Token)
	progPK, _ := mustKey32(JitoStakePoolProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 140_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	iPool := b.addKey(poolPK, false, true)
	iWithdrawAuth := b.addKey(withdrawAuthPK, false, false)
	iOwnerATA := b.addKey(ownerATA, false, true)
	iReserve := b.addKey(reservePK, false, true)
	iMgrFee := b.addKey(mgrFeePK, false, true)
	iPoolMint := b.addKey(poolMintPK, false, true)
	iClock := b.addKey(clockPK, false, false)
	iStakeHist := b.addKey(stakeHistPK, false, false)
	iStakeProg := b.addKey(stakeProgPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data [17]byte
	data[0] = 26 // WithdrawSolWithSlippage
	binary.LittleEndian.PutUint64(data[1:9], p.AmountIn)
	binary.LittleEndian.PutUint64(data[9:17], p.MinAmountOut)

	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPool, iWithdrawAuth, iPayer, iOwnerATA, iReserve, iPayer,
			iMgrFee, iPoolMint, iClock, iStakeHist, iStakeProg, iTok,
		},
		data: data[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// ---------------------------------------------------------------------------
// 2. Marinade Finance (MarBmsSgKXdrN1egZf5sqe1TMai9K1rChYNDJgjq7aD)
// ---------------------------------------------------------------------------

// MarinadeStateConfig holds Marinade state accounts (defaulting to canonical Mainnet addresses).
type MarinadeStateConfig struct {
	StateAddress        string
	MSolMint            string
	LiqPoolMSolLeg      string
	TreasuryMSolAccount string
}

// DefaultMainnetMarinadeState returns canonical Marinade Mainnet state accounts.
func DefaultMainnetMarinadeState() MarinadeStateConfig {
	return MarinadeStateConfig{
		StateAddress:        MarinadeMainnetState,
		MSolMint:            MarinadeMSOLMainnetMint,
		LiqPoolMSolLeg:      MarinadeLiqPoolMSolLeg,
		TreasuryMSolAccount: MarinadeTreasuryMSolAcct,
	}
}

// DecodeMarinadeStateAccount extracts msol_mint and treasury_msol_account from a live Marinade State account.
func DecodeMarinadeStateAccount(stateAddr string, raw []byte) (MarinadeStateConfig, error) {
	if len(raw) < 136 {
		return MarinadeStateConfig{}, fmt.Errorf("Marinade state account too short (%d < 136)", len(raw))
	}
	cfg := DefaultMainnetMarinadeState()
	cfg.StateAddress = strings.TrimSpace(stateAddr)
	cfg.MSolMint = Base58(raw[8:40])
	cfg.TreasuryMSolAccount = Base58(raw[104:136])
	return cfg, nil
}

// MarinadeTxParams parameterizes Marinade deposit or liquid_unstake transactions.
type MarinadeTxParams struct {
	Owner     [32]byte
	Blockhash [32]byte
	State     MarinadeStateConfig
	AmountIn  uint64
	CreateATA bool
	ComputeCU uint32
	MicroLam  uint64
}

// BuildMarinadeDepositMessage builds a real 1-signer Marinade deposit (SOL -> mSOL) message.
func BuildMarinadeDepositMessage(p MarinadeTxParams) ([]byte, error) {
	if p.AmountIn == 0 {
		return nil, errors.New("Marinade deposit amount must be > 0")
	}
	st := p.State
	if st.StateAddress == "" {
		st = DefaultMainnetMarinadeState()
	}
	statePK, err := mustKey32(st.StateAddress)
	if err != nil {
		return nil, err
	}
	msolMintPK, err := mustKey32(st.MSolMint)
	if err != nil {
		return nil, err
	}
	liqMSolLegPK, err := mustKey32(st.LiqPoolMSolLeg)
	if err != nil {
		return nil, err
	}
	liqSolAddr, _, err := FindProgramAddress(MarinadeFinanceProgram, statePK[:], []byte("liq_sol"))
	if err != nil {
		return nil, err
	}
	liqSolPK, _ := mustKey32(liqSolAddr)
	liqMSolAuthAddr, _, err := FindProgramAddress(MarinadeFinanceProgram, statePK[:], []byte("liq_st_sol_authority"))
	if err != nil {
		return nil, err
	}
	liqMSolAuthPK, _ := mustKey32(liqMSolAuthAddr)
	reserveAddr, _, err := FindProgramAddress(MarinadeFinanceProgram, statePK[:], []byte("reserve"))
	if err != nil {
		return nil, err
	}
	reservePK, _ := mustKey32(reserveAddr)
	mintAuthAddr, _, err := FindProgramAddress(MarinadeFinanceProgram, statePK[:], []byte("st_mint"))
	if err != nil {
		return nil, err
	}
	mintAuthPK, _ := mustKey32(mintAuthAddr)

	ownerATAB58, err := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), st.MSolMint)
	if err != nil {
		return nil, err
	}
	ownerATA, err := mustKey32(ownerATAB58)
	if err != nil {
		return nil, err
	}
	sysPK, _ := mustKey32(System)
	tokPK, _ := mustKey32(Token)
	progPK, _ := mustKey32(MarinadeFinanceProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 120_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	if p.CreateATA {
		if err := b.appendCreateATAIdempotent(iPayer, ownerATA, p.Owner, msolMintPK); err != nil {
			return nil, err
		}
	}
	iState := b.addKey(statePK, false, true)
	iMSolMint := b.addKey(msolMintPK, false, true)
	iLiqSol := b.addKey(liqSolPK, false, true)
	iLiqMSol := b.addKey(liqMSolLegPK, false, true)
	iLiqMSolAuth := b.addKey(liqMSolAuthPK, false, false)
	iReserve := b.addKey(reservePK, false, true)
	iOwnerATA := b.addKey(ownerATA, false, true)
	iMintAuth := b.addKey(mintAuthPK, false, false)
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data [16]byte
	copy(data[:8], discMarinadeDeposit[:])
	binary.LittleEndian.PutUint64(data[8:16], p.AmountIn)

	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iState, iMSolMint, iLiqSol, iLiqMSol, iLiqMSolAuth,
			iReserve, iPayer, iOwnerATA, iMintAuth, iSys, iTok,
		},
		data: data[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildMarinadeLiquidUnstakeMessage builds a real 1-signer Marinade liquid_unstake (mSOL -> SOL) message.
func BuildMarinadeLiquidUnstakeMessage(p MarinadeTxParams) ([]byte, error) {
	if p.AmountIn == 0 {
		return nil, errors.New("Marinade liquid_unstake amount must be > 0")
	}
	st := p.State
	if st.StateAddress == "" {
		st = DefaultMainnetMarinadeState()
	}
	statePK, err := mustKey32(st.StateAddress)
	if err != nil {
		return nil, err
	}
	msolMintPK, err := mustKey32(st.MSolMint)
	if err != nil {
		return nil, err
	}
	liqMSolLegPK, err := mustKey32(st.LiqPoolMSolLeg)
	if err != nil {
		return nil, err
	}
	treasuryPK, err := mustKey32(st.TreasuryMSolAccount)
	if err != nil {
		return nil, err
	}
	liqSolAddr, _, err := FindProgramAddress(MarinadeFinanceProgram, statePK[:], []byte("liq_sol"))
	if err != nil {
		return nil, err
	}
	liqSolPK, _ := mustKey32(liqSolAddr)
	ownerATAB58, err := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), st.MSolMint)
	if err != nil {
		return nil, err
	}
	ownerATA, err := mustKey32(ownerATAB58)
	if err != nil {
		return nil, err
	}
	sysPK, _ := mustKey32(System)
	tokPK, _ := mustKey32(Token)
	progPK, _ := mustKey32(MarinadeFinanceProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 120_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	iState := b.addKey(statePK, false, true)
	iMSolMint := b.addKey(msolMintPK, false, true)
	iLiqSol := b.addKey(liqSolPK, false, true)
	iLiqMSol := b.addKey(liqMSolLegPK, false, true)
	iTreasury := b.addKey(treasuryPK, false, true)
	iOwnerATA := b.addKey(ownerATA, false, true)
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data [16]byte
	copy(data[:8], discMarinadeLiquidUnstake[:])
	binary.LittleEndian.PutUint64(data[8:16], p.AmountIn)

	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iState, iMSolMint, iLiqSol, iLiqMSol, iTreasury,
			iOwnerATA, iPayer, iPayer, iSys, iTok,
		},
		data: data[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// ---------------------------------------------------------------------------
// 3. Meteora DLMM (LBUZKhRxPF3XUpBCjp4YzTKgLccjZhTSDM9YuVaPwxo)
// ---------------------------------------------------------------------------

// MeteoraDLMMPoolMeta carries live LbPair state needed for 1-signer PDA LP instructions.
type MeteoraDLMMPoolMeta struct {
	LbPair   string
	MintX    string
	MintY    string
	ReserveX string
	ReserveY string
	ActiveID int32
	BinStep  uint16
}

// MeteoraBinArrayIndex returns the bin array index covering binID (70 bins per array in Meteora DLMM).
func MeteoraBinArrayIndex(binID int32) int64 {
	const binsPerArray = int32(70)
	q := binID / binsPerArray
	if binID < 0 && binID%binsPerArray != 0 {
		q--
	}
	return int64(q)
}

// DeriveMeteoraDLMMPositionPDA derives the deterministic 1-signer PDA position address.
func DeriveMeteoraDLMMPositionPDA(lbPair string, owner [32]byte, lowerBinID, width int32) (string, error) {
	lbPK, err := mustKey32(lbPair)
	if err != nil {
		return "", err
	}
	var lo, w [4]byte
	binary.LittleEndian.PutUint32(lo[:], uint32(lowerBinID))
	binary.LittleEndian.PutUint32(w[:], uint32(width))
	addr, _, err := FindProgramAddress(MeteoraDLMMProgram, []byte("position"), lbPK[:], owner[:], lo[:], w[:])
	return addr, err
}

// MeteoraDLMMAddLiquidityParams parameterizes a 1-signer PDA initialize + add_liquidity_by_strategy2 tx.
type MeteoraDLMMAddLiquidityParams struct {
	Owner                [32]byte
	Blockhash            [32]byte
	Pool                 MeteoraDLMMPoolMeta
	AmountX              uint64
	AmountY              uint64
	LowerBinID           int32
	Width                int32
	MaxActiveBinSlippage int32
	StrategyType         uint8 // 0=Spot, 1=Curve, 2=BidAsk
	SkipInitPosition     bool  // true when adding liquidity to an already-initialized position PDA
	ComputeCU            uint32
	MicroLam             uint64
}

// BuildMeteoraDLMMAddLiquidityPDAMessage builds a real 1-signer Meteora DLMM PDA position
// deposit (ATA creation + WSOL wrap if SOL + initialize_position_pda + add_liquidity_by_strategy2 + WSOL close).
func BuildMeteoraDLMMAddLiquidityPDAMessage(p MeteoraDLMMAddLiquidityParams) ([]byte, error) {
	if p.AmountX == 0 && p.AmountY == 0 {
		return nil, errors.New("Meteora DLMM deposit requires positive amountX or amountY")
	}
	width := p.Width
	if width <= 0 || width > 69 {
		width = 20
	}
	lbPK, err := mustKey32(p.Pool.LbPair)
	if err != nil {
		return nil, err
	}
	mintXPK, err := mustKey32(p.Pool.MintX)
	if err != nil {
		return nil, err
	}
	mintYPK, err := mustKey32(p.Pool.MintY)
	if err != nil {
		return nil, err
	}
	resXPK, err := mustKey32(p.Pool.ReserveX)
	if err != nil {
		return nil, err
	}
	resYPK, err := mustKey32(p.Pool.ReserveY)
	if err != nil {
		return nil, err
	}
	posAddr, err := DeriveMeteoraDLMMPositionPDA(p.Pool.LbPair, p.Owner, p.LowerBinID, width)
	if err != nil {
		return nil, err
	}
	posPK, _ := mustKey32(posAddr)
	upperBinID := p.LowerBinID + width - 1
	var loIdxBytes, hiIdxBytes [8]byte
	binary.LittleEndian.PutUint64(loIdxBytes[:], uint64(MeteoraBinArrayIndex(p.LowerBinID)))
	binary.LittleEndian.PutUint64(hiIdxBytes[:], uint64(MeteoraBinArrayIndex(upperBinID)))
	loArrAddr, _, err := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], loIdxBytes[:])
	if err != nil {
		return nil, err
	}
	hiArrAddr, _, err := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], hiIdxBytes[:])
	if err != nil {
		return nil, err
	}
	evAuthAddr, _, err := FindProgramAddress(MeteoraDLMMProgram, []byte("__event_authority"))
	if err != nil {
		return nil, err
	}
	loArrPK, _ := mustKey32(loArrAddr)
	hiArrPK, _ := mustKey32(hiArrAddr)
	evAuthPK, _ := mustKey32(evAuthAddr)

	ownerB58 := Base58(p.Owner[:])
	ataXAddr, err := WENMiningAssociatedTokenAddress(ownerB58, p.Pool.MintX)
	if err != nil {
		return nil, err
	}
	ataYAddr, err := WENMiningAssociatedTokenAddress(ownerB58, p.Pool.MintY)
	if err != nil {
		return nil, err
	}
	ataXPK, _ := mustKey32(ataXAddr)
	ataYPK, _ := mustKey32(ataYAddr)
	sysPK, _ := mustKey32(System)
	tokPK, _ := mustKey32(Token)
	rentPK, _ := mustKey32(SolanaSysvarRent)
	progPK, _ := mustKey32(MeteoraDLMMProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 350_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	if err := b.appendCreateATAIdempotent(iPayer, ataXPK, p.Owner, mintXPK); err != nil {
		return nil, err
	}
	if err := b.appendCreateATAIdempotent(iPayer, ataYPK, p.Owner, mintYPK); err != nil {
		return nil, err
	}
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iAtaX := b.addKey(ataXPK, false, true)
	iAtaY := b.addKey(ataYPK, false, true)

	// Wrap native SOL into owner WSOL ATA when SOL is leg X or Y.
	wrappedSOLIdx := -1
	if p.Pool.MintX == SOL && p.AmountX > 0 {
		var xfer [12]byte
		binary.LittleEndian.PutUint32(xfer[:4], 2)
		binary.LittleEndian.PutUint64(xfer[4:12], p.AmountX)
		b.ixs = append(b.ixs, legacyIxSpec{program: sysPK, accounts: []int{iPayer, iAtaX}, data: xfer[:]})
		b.ixs = append(b.ixs, legacyIxSpec{program: tokPK, accounts: []int{iAtaX}, data: []byte{17}}) // SyncNative
		wrappedSOLIdx = iAtaX
	} else if p.Pool.MintY == SOL && p.AmountY > 0 {
		var xfer [12]byte
		binary.LittleEndian.PutUint32(xfer[:4], 2)
		binary.LittleEndian.PutUint64(xfer[4:12], p.AmountY)
		b.ixs = append(b.ixs, legacyIxSpec{program: sysPK, accounts: []int{iPayer, iAtaY}, data: xfer[:]})
		b.ixs = append(b.ixs, legacyIxSpec{program: tokPK, accounts: []int{iAtaY}, data: []byte{17}}) // SyncNative
		wrappedSOLIdx = iAtaY
	}

	iPos := b.addKey(posPK, false, true)
	iLbPair := b.addKey(lbPK, false, true)
	iResX := b.addKey(resXPK, false, true)
	iResY := b.addKey(resYPK, false, true)
	iMintX := b.addKey(mintXPK, false, false)
	iMintY := b.addKey(mintYPK, false, false)
	iLoArr := b.addKey(loArrPK, false, true)
	iHiArr := b.addKey(hiArrPK, false, true)
	iEvAuth := b.addKey(evAuthPK, false, false)
	iRent := b.addKey(rentPK, false, false)
	iProg := b.addKey(progPK, false, false)

	// Ix A: initialize_position_pda (1-signer PDA) — skip when position already exists on-chain.
	if !p.SkipInitPosition {
		var initData [16]byte
		copy(initData[:8], discMeteoraInitPosPDA[:])
		binary.LittleEndian.PutUint32(initData[8:12], uint32(p.LowerBinID))
		binary.LittleEndian.PutUint32(initData[12:16], uint32(width))
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iPayer, iPayer, iPos, iLbPair, iPayer, iSys, iRent, iEvAuth, iProg},
			data:     initData[:],
		})
	}

	// Ix B: add_liquidity_by_strategy2 (exact Meteora DLMM Anchor IDL order; deduplicate bin_array when lo == hi)
	slippage := p.MaxActiveBinSlippage
	if slippage <= 0 || slippage > 50 {
		slippage = 10
	}
	addData := make([]byte, 8+8+8+4+4+4+4+1+64+4)
	copy(addData[:8], discMeteoraAddLiqStrategy2[:])
	binary.LittleEndian.PutUint64(addData[8:16], p.AmountX)
	binary.LittleEndian.PutUint64(addData[16:24], p.AmountY)
	binary.LittleEndian.PutUint32(addData[24:28], uint32(p.Pool.ActiveID))
	binary.LittleEndian.PutUint32(addData[28:32], uint32(slippage))
	binary.LittleEndian.PutUint32(addData[32:36], uint32(p.LowerBinID))
	binary.LittleEndian.PutUint32(addData[36:40], uint32(upperBinID))
	addData[40] = p.StrategyType
	addAccts := []int{
		iPos, iLbPair, iProg,
		iAtaX, iAtaY, iResX, iResY, iMintX, iMintY,
		iPayer, iTok, iTok, iEvAuth, iProg, iLoArr,
	}
	if hiArrPK != loArrPK {
		addAccts = append(addAccts, iHiArr)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: addAccts,
		data:     addData,
	})

	if wrappedSOLIdx >= 0 {
		// Reclaim unused WSOL back to owner's native SOL balance.
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  tokPK,
			accounts: []int{wrappedSOLIdx, iPayer, iPayer},
			data:     []byte{9}, // Token::CloseAccount
		})
	}
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildMeteoraDLMMRemoveLiquidityMessage builds a real 1-signer Meteora DLMM remove_liquidity_by_range2 tx.
func BuildMeteoraDLMMRemoveLiquidityMessage(owner, blockhash [32]byte, pool MeteoraDLMMPoolMeta, positionAddr string, fromBinID, toBinID int32, bpsToRemove uint16, cu uint32, microLam uint64) ([]byte, error) {
	if bpsToRemove == 0 || bpsToRemove > 10_000 {
		bpsToRemove = 10_000
	}
	lbPK, err := mustKey32(pool.LbPair)
	if err != nil {
		return nil, err
	}
	posPK, err := mustKey32(positionAddr)
	if err != nil {
		return nil, err
	}
	mintXPK, err := mustKey32(pool.MintX)
	if err != nil {
		return nil, err
	}
	mintYPK, err := mustKey32(pool.MintY)
	if err != nil {
		return nil, err
	}
	resXPK, err := mustKey32(pool.ReserveX)
	if err != nil {
		return nil, err
	}
	resYPK, err := mustKey32(pool.ReserveY)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(owner[:])
	ataXAddr, err := WENMiningAssociatedTokenAddress(ownerB58, pool.MintX)
	if err != nil {
		return nil, err
	}
	ataYAddr, err := WENMiningAssociatedTokenAddress(ownerB58, pool.MintY)
	if err != nil {
		return nil, err
	}
	ataXPK, _ := mustKey32(ataXAddr)
	ataYPK, _ := mustKey32(ataYAddr)
	evAuthAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("__event_authority"))
	evAuthPK, _ := mustKey32(evAuthAddr)
	var loIdxBytes, hiIdxBytes [8]byte
	binary.LittleEndian.PutUint64(loIdxBytes[:], uint64(MeteoraBinArrayIndex(fromBinID)))
	binary.LittleEndian.PutUint64(hiIdxBytes[:], uint64(MeteoraBinArrayIndex(toBinID)))
	loArrAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], loIdxBytes[:])
	hiArrAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], hiIdxBytes[:])
	loArrPK, _ := mustKey32(loArrAddr)
	hiArrPK, _ := mustKey32(hiArrAddr)
	tokPK, _ := mustKey32(Token)
	memoPK, _ := mustKey32(MemoProgram)
	progPK, _ := mustKey32(MeteoraDLMMProgram)
	if cu == 0 {
		cu = 260_000
	}
	b, iPayer := newWENMiningMsgBuilder(owner, cu, microLam)
	_ = b.appendCreateATAIdempotent(iPayer, ataXPK, owner, mintXPK)
	_ = b.appendCreateATAIdempotent(iPayer, ataYPK, owner, mintYPK)

	iPos := b.addKey(posPK, false, true)
	iLbPair := b.addKey(lbPK, false, true)
	iAtaX := b.addKey(ataXPK, false, true)
	iAtaY := b.addKey(ataYPK, false, true)
	iResX := b.addKey(resXPK, false, true)
	iResY := b.addKey(resYPK, false, true)
	iMintX := b.addKey(mintXPK, false, false)
	iMintY := b.addKey(mintYPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iMemo := b.addKey(memoPK, false, false)
	iEvAuth := b.addKey(evAuthPK, false, false)
	iProg := b.addKey(progPK, false, false)
	iLoArr := b.addKey(loArrPK, false, true)
	iHiArr := b.addKey(hiArrPK, false, true)

	var data [8 + 4 + 4 + 2 + 4]byte
	copy(data[:8], discMeteoraRemoveLiqRange2[:])
	binary.LittleEndian.PutUint32(data[8:12], uint32(fromBinID))
	binary.LittleEndian.PutUint32(data[12:16], uint32(toBinID))
	binary.LittleEndian.PutUint16(data[16:18], bpsToRemove)
	rmAccts := []int{
		iPos, iLbPair, iProg, iAtaX, iAtaY, iResX, iResY,
		iMintX, iMintY, iPayer, iTok, iTok, iMemo, iEvAuth, iProg, iLoArr,
	}
	if hiArrPK != loArrPK {
		rmAccts = append(rmAccts, iHiArr)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: rmAccts,
		data:     data[:],
	})
	return encodeLegacyMessage(owner, blockhash, b.specs, b.ixs)
}

// BuildMeteoraDLMMClaimFeeMessage builds a real 1-signer Meteora DLMM claim_fee2 tx.
func BuildMeteoraDLMMClaimFeeMessage(owner, blockhash [32]byte, pool MeteoraDLMMPoolMeta, positionAddr string, minBinID, maxBinID int32, cu uint32, microLam uint64) ([]byte, error) {
	lbPK, err := mustKey32(pool.LbPair)
	if err != nil {
		return nil, err
	}
	posPK, err := mustKey32(positionAddr)
	if err != nil {
		return nil, err
	}
	mintXPK, err := mustKey32(pool.MintX)
	if err != nil {
		return nil, err
	}
	mintYPK, err := mustKey32(pool.MintY)
	if err != nil {
		return nil, err
	}
	resXPK, err := mustKey32(pool.ReserveX)
	if err != nil {
		return nil, err
	}
	resYPK, err := mustKey32(pool.ReserveY)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(owner[:])
	ataXAddr, err := WENMiningAssociatedTokenAddress(ownerB58, pool.MintX)
	if err != nil {
		return nil, err
	}
	ataYAddr, err := WENMiningAssociatedTokenAddress(ownerB58, pool.MintY)
	if err != nil {
		return nil, err
	}
	ataXPK, _ := mustKey32(ataXAddr)
	ataYPK, _ := mustKey32(ataYAddr)
	evAuthAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("__event_authority"))
	evAuthPK, _ := mustKey32(evAuthAddr)
	var loIdxBytes, hiIdxBytes [8]byte
	binary.LittleEndian.PutUint64(loIdxBytes[:], uint64(MeteoraBinArrayIndex(minBinID)))
	binary.LittleEndian.PutUint64(hiIdxBytes[:], uint64(MeteoraBinArrayIndex(maxBinID)))
	loArrAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], loIdxBytes[:])
	hiArrAddr, _, _ := FindProgramAddress(MeteoraDLMMProgram, []byte("bin_array"), lbPK[:], hiIdxBytes[:])
	loArrPK, _ := mustKey32(loArrAddr)
	hiArrPK, _ := mustKey32(hiArrAddr)
	tokPK, _ := mustKey32(Token)
	memoPK, _ := mustKey32(MemoProgram)
	progPK, _ := mustKey32(MeteoraDLMMProgram)
	if cu == 0 {
		cu = 180_000
	}
	b, iPayer := newWENMiningMsgBuilder(owner, cu, microLam)
	_ = b.appendCreateATAIdempotent(iPayer, ataXPK, owner, mintXPK)
	_ = b.appendCreateATAIdempotent(iPayer, ataYPK, owner, mintYPK)

	iLbPair := b.addKey(lbPK, false, true)
	iPos := b.addKey(posPK, false, true)
	iResX := b.addKey(resXPK, false, true)
	iResY := b.addKey(resYPK, false, true)
	iAtaX := b.addKey(ataXPK, false, true)
	iAtaY := b.addKey(ataYPK, false, true)
	iMintX := b.addKey(mintXPK, false, false)
	iMintY := b.addKey(mintYPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iMemo := b.addKey(memoPK, false, false)
	iEvAuth := b.addKey(evAuthPK, false, false)
	iProg := b.addKey(progPK, false, false)
	iLoArr := b.addKey(loArrPK, false, true)
	iHiArr := b.addKey(hiArrPK, false, true)

	var data [8 + 4 + 4 + 4]byte
	copy(data[:8], discMeteoraClaimFee2[:])
	binary.LittleEndian.PutUint32(data[8:12], uint32(minBinID))
	binary.LittleEndian.PutUint32(data[12:16], uint32(maxBinID))
	claimAccts := []int{
		iLbPair, iPos, iPayer, iResX, iResY, iAtaX, iAtaY,
		iMintX, iMintY, iTok, iTok, iMemo, iEvAuth, iProg, iLoArr,
	}
	if hiArrPK != loArrPK {
		claimAccts = append(claimAccts, iHiArr)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: claimAccts,
		data:     data[:],
	})
	return encodeLegacyMessage(owner, blockhash, b.specs, b.ixs)
}

// ---------------------------------------------------------------------------
// 4. Kamino Lend (KLend2g3cP87fffoy8q1mQqGKjrxjC8boSyAYavgmjD)
// ---------------------------------------------------------------------------

// KaminoReserveParams carries live Kamino Lend reserve & market accounts for supply/withdraw_v2.
type KaminoReserveParams struct {
	Owner                  [32]byte
	Blockhash              [32]byte
	LendingMarket          string
	Reserve                string
	LiquidityMint          string
	ReserveLiquiditySupply string
	ReserveCollateralMint  string
	ReserveCollateralVault string
	PythOracle             string
	SwitchboardOracle      string
	ScopeOracle            string
	Amount                 uint64
	InitObligation         bool
	ComputeCU              uint32
	MicroLam               uint64
}

// DeriveKaminoVanillaObligationPDA derives the deterministic vanilla Kamino Lend Obligation PDA.
func DeriveKaminoVanillaObligationPDA(owner [32]byte, lendingMarket string) (string, error) {
	mktPK, err := mustKey32(firstNonEmptyStr(lendingMarket, KaminoMainnetMarket))
	if err != nil {
		return "", err
	}
	var zeroSeed [32]byte
	addr, _, err := FindProgramAddress(KaminoLendProgram, []byte{0}, []byte{0}, owner[:], mktPK[:], zeroSeed[:], zeroSeed[:])
	return addr, err
}

// DecodeKaminoReserveAccount decodes live Kamino Lend Reserve fields (market, vaults, collateral mint,
// and Scope/Switchboard/Pyth oracle addresses) from a raw on-chain Kamino Reserve account (>= 5256 bytes).
func DecodeKaminoReserveAccount(reserveAddr string, raw []byte) (KaminoReserveParams, error) {
	if len(raw) < 5256 {
		return KaminoReserveParams{}, fmt.Errorf("Kamino reserve account too short (%d < 5256)", len(raw))
	}
	optKey := func(slice []byte) string {
		allZero := true
		for _, b := range slice {
			if b != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return ""
		}
		addr := Base58(slice)
		if addr == System {
			return ""
		}
		return addr
	}
	return KaminoReserveParams{
		LendingMarket:          Base58(raw[32:64]),
		Reserve:                strings.TrimSpace(reserveAddr),
		LiquidityMint:          Base58(raw[128:160]),
		ReserveLiquiditySupply: Base58(raw[160:192]),
		ReserveCollateralMint:  Base58(raw[2560:2592]),
		ReserveCollateralVault: Base58(raw[2600:2632]),
		ScopeOracle:            optKey(raw[5112:5144]),
		SwitchboardOracle:      optKey(raw[5160:5192]),
		PythOracle:             optKey(raw[5224:5256]),
	}, nil
}

// BuildKaminoSupplyV2Message builds a real 1-signer Kamino Lend refresh_reserve + deposit_v2 message.
func BuildKaminoSupplyV2Message(p KaminoReserveParams) ([]byte, error) {
	if p.Amount == 0 {
		return nil, errors.New("Kamino supply amount must be > 0")
	}
	mktPK, err := mustKey32(firstNonEmptyStr(p.LendingMarket, KaminoMainnetMarket))
	if err != nil {
		return nil, err
	}
	resPK, err := mustKey32(p.Reserve)
	if err != nil {
		return nil, err
	}
	mintPK, err := mustKey32(p.LiquidityMint)
	if err != nil {
		return nil, err
	}
	liqSupplyPK, err := mustKey32(p.ReserveLiquiditySupply)
	if err != nil {
		return nil, err
	}
	collatMintPK, err := mustKey32(p.ReserveCollateralMint)
	if err != nil {
		return nil, err
	}
	collatVaultPK, err := mustKey32(p.ReserveCollateralVault)
	if err != nil {
		return nil, err
	}
	mktAuthAddr, _, err := FindProgramAddress(KaminoLendProgram, []byte("lma"), mktPK[:])
	if err != nil {
		return nil, err
	}
	mktAuthPK, _ := mustKey32(mktAuthAddr)
	var zeroSeed [32]byte
	obligAddr, _, err := FindProgramAddress(KaminoLendProgram, []byte{0}, []byte{0}, p.Owner[:], mktPK[:], zeroSeed[:], zeroSeed[:])
	if err != nil {
		return nil, err
	}
	obligPK, _ := mustKey32(obligAddr)
	userLiqATAB58, err := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), p.LiquidityMint)
	if err != nil {
		return nil, err
	}
	userLiqATA, _ := mustKey32(userLiqATAB58)
	progPK, _ := mustKey32(KaminoLendProgram)
	tokPK, _ := mustKey32(Token)
	sysPK, _ := mustKey32(System)
	rentPK, _ := mustKey32(SolanaSysvarRent)
	sysInstrPK, _ := mustKey32(SolanaSysvarInstructions)
	oraclePK, sbOraclePK, scopeOraclePK := progPK, progPK, progPK
	if strings.TrimSpace(p.PythOracle) != "" {
		if pk, oErr := mustKey32(p.PythOracle); oErr == nil {
			oraclePK = pk
		}
	}
	if strings.TrimSpace(p.SwitchboardOracle) != "" {
		if pk, oErr := mustKey32(p.SwitchboardOracle); oErr == nil {
			sbOraclePK = pk
		}
	}
	if strings.TrimSpace(p.ScopeOracle) != "" {
		if pk, oErr := mustKey32(p.ScopeOracle); oErr == nil {
			scopeOraclePK = pk
		}
	}

	cu := p.ComputeCU
	if cu == 0 {
		cu = 320_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	iOblig := b.addKey(obligPK, false, true)
	iMkt := b.addKey(mktPK, false, false)
	iMktAuth := b.addKey(mktAuthPK, false, false)
	iRes := b.addKey(resPK, false, true)
	iMint := b.addKey(mintPK, false, false)
	iLiqSupply := b.addKey(liqSupplyPK, false, true)
	iCollatMint := b.addKey(collatMintPK, false, true)
	iCollatVault := b.addKey(collatVaultPK, false, true)
	iUserLiq := b.addKey(userLiqATA, false, true)
	iOracle := b.addKey(oraclePK, false, false)
	iSBOracle := b.addKey(sbOraclePK, false, false)
	iScopeOracle := b.addKey(scopeOraclePK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iSys := b.addKey(sysPK, false, false)
	iRent := b.addKey(rentPK, false, false)
	iSysInstr := b.addKey(sysInstrPK, false, false)
	iProg := b.addKey(progPK, false, false)

	// Ix 1: refresh_reserve (pyth, switchboard_price, switchboard_twap=None, scope)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRes, iMkt, iOracle, iSBOracle, iProg, iScopeOracle},
		data:     discKaminoRefreshReserve[:],
	})
	if p.InitObligation {
		var initData [10]byte
		copy(initData[:8], discKaminoInitObligation[:])
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iPayer, iPayer, iOblig, iMkt, iProg, iProg, iRent, iSys},
			data:     initData[:],
		})
	} else {
		// Existing obligation must be refreshed in the same slot before deposit_v2.
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iMkt, iOblig, iRes},
			data:     discKaminoRefreshOblig[:],
		})
	}
	// Ix 2: deposit_reserve_liquidity_and_obligation_collateral_v2 (slot 13 = instruction_sysvar_account)
	var depData [16]byte
	copy(depData[:8], discKaminoDepositCollatV2[:])
	binary.LittleEndian.PutUint64(depData[8:16], p.Amount)
	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPayer, iOblig, iMkt, iMktAuth, iRes, iMint,
			iLiqSupply, iCollatMint, iCollatVault, iUserLiq,
			iProg, iTok, iTok, iSysInstr, iProg, iProg,
		},
		data: depData[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildKaminoWithdrawV2Message builds a real 1-signer Kamino Lend refresh + withdraw_v2 message.
func BuildKaminoWithdrawV2Message(p KaminoReserveParams) ([]byte, error) {
	if p.Amount == 0 {
		return nil, errors.New("Kamino withdraw amount must be > 0")
	}
	mktPK, err := mustKey32(firstNonEmptyStr(p.LendingMarket, KaminoMainnetMarket))
	if err != nil {
		return nil, err
	}
	resPK, err := mustKey32(p.Reserve)
	if err != nil {
		return nil, err
	}
	mintPK, err := mustKey32(p.LiquidityMint)
	if err != nil {
		return nil, err
	}
	liqSupplyPK, err := mustKey32(p.ReserveLiquiditySupply)
	if err != nil {
		return nil, err
	}
	collatMintPK, err := mustKey32(p.ReserveCollateralMint)
	if err != nil {
		return nil, err
	}
	collatVaultPK, err := mustKey32(p.ReserveCollateralVault)
	if err != nil {
		return nil, err
	}
	mktAuthAddr, _, _ := FindProgramAddress(KaminoLendProgram, []byte("lma"), mktPK[:])
	mktAuthPK, _ := mustKey32(mktAuthAddr)
	var zeroSeed [32]byte
	obligAddr, _, _ := FindProgramAddress(KaminoLendProgram, []byte{0}, []byte{0}, p.Owner[:], mktPK[:], zeroSeed[:], zeroSeed[:])
	obligPK, _ := mustKey32(obligAddr)
	userLiqATAB58, err := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), p.LiquidityMint)
	if err != nil {
		return nil, err
	}
	userLiqATA, _ := mustKey32(userLiqATAB58)
	progPK, _ := mustKey32(KaminoLendProgram)
	tokPK, _ := mustKey32(Token)
	sysInstrPK, _ := mustKey32(SolanaSysvarInstructions)
	oraclePK, sbOraclePK, scopeOraclePK := progPK, progPK, progPK
	if strings.TrimSpace(p.PythOracle) != "" {
		if pk, oErr := mustKey32(p.PythOracle); oErr == nil {
			oraclePK = pk
		}
	}
	if strings.TrimSpace(p.SwitchboardOracle) != "" {
		if pk, oErr := mustKey32(p.SwitchboardOracle); oErr == nil {
			sbOraclePK = pk
		}
	}
	if strings.TrimSpace(p.ScopeOracle) != "" {
		if pk, oErr := mustKey32(p.ScopeOracle); oErr == nil {
			scopeOraclePK = pk
		}
	}

	cu := p.ComputeCU
	if cu == 0 {
		cu = 320_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	_ = b.appendCreateATAIdempotent(iPayer, userLiqATA, p.Owner, mintPK)
	iOblig := b.addKey(obligPK, false, true)
	iMkt := b.addKey(mktPK, false, false)
	iMktAuth := b.addKey(mktAuthPK, false, false)
	iRes := b.addKey(resPK, false, true)
	iMint := b.addKey(mintPK, false, false)
	iLiqSupply := b.addKey(liqSupplyPK, false, true)
	iCollatMint := b.addKey(collatMintPK, false, true)
	iCollatVault := b.addKey(collatVaultPK, false, true)
	iUserLiq := b.addKey(userLiqATA, false, true)
	iOracle := b.addKey(oraclePK, false, false)
	iSBOracle := b.addKey(sbOraclePK, false, false)
	iScopeOracle := b.addKey(scopeOraclePK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iSysInstr := b.addKey(sysInstrPK, false, false)
	iProg := b.addKey(progPK, false, false)

	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRes, iMkt, iOracle, iSBOracle, iProg, iScopeOracle},
		data:     discKaminoRefreshReserve[:],
	})
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iMkt, iOblig, iRes},
		data:     discKaminoRefreshOblig[:],
	})
	var wdData [16]byte
	copy(wdData[:8], discKaminoWithdrawCollatV2[:])
	binary.LittleEndian.PutUint64(wdData[8:16], p.Amount)
	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPayer, iOblig, iMkt, iMktAuth, iRes, iMint,
			iCollatVault, iCollatMint, iLiqSupply, iUserLiq,
			iProg, iTok, iTok, iSysInstr, iProg, iProg,
		},
		data: wdData[:],
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// ---------------------------------------------------------------------------
// 5. Raydium CLMM & Orca Whirlpools (including ephemeral co-signed NFT open)
// ---------------------------------------------------------------------------

// CLMMLiquidityParams parameterizes Raydium CLMM / Orca Whirlpool increase/decrease/collect/open instructions.
type CLMMLiquidityParams struct {
	Owner        [32]byte
	Blockhash    [32]byte
	PoolAddress  string
	PositionAddr string
	PositionMint string
	TokenVault0  string
	TokenVault1  string
	Mint0        string
	Mint1        string
	TickLower    int32
	TickUpper    int32
	TickSpacing  int32  // default 10 for Raydium, 64 for Orca
	Liquidity    uint64 // lower 64 bits of u128 liquidity delta
	Amount0Bound uint64 // max for increase/open, min for decrease
	Amount1Bound uint64
	ComputeCU    uint32
	MicroLam     uint64
}

func clmmTickArrayStartIndex(tick, ticksInArray, spacing int32) int32 {
	if spacing <= 0 {
		spacing = 1
	}
	span := ticksInArray * spacing
	q := tick / span
	if tick < 0 && tick%span != 0 {
		q--
	}
	return q * span
}

// BuildRaydiumCLMMOpenPositionNFTPacket generates an ephemeral Token-2022 NFT mint keypair, builds
// open_position_with_token22_nft with all 20 Anchor IDL accounts (incl. protocol_position & tick arrays),
// creates ATAs + wraps native SOL when needed, pre-signs with the ephemeral NFT mint co-signer, zeroes
// the ephemeral private key immediately, and returns a base64 packet preserving the co-signature.
func BuildRaydiumCLMMOpenPositionNFTPacket(p CLMMLiquidityParams) (txBase64 string, nftMintPub string, err error) {
	nftPub, nftPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	defer clear(nftPriv)
	var nftPK [32]byte
	copy(nftPK[:], nftPub)
	poolPK, err := mustKey32(p.PoolAddress)
	if err != nil {
		return "", "", err
	}
	mint0PK, err := mustKey32(p.Mint0)
	if err != nil {
		return "", "", err
	}
	mint1PK, err := mustKey32(p.Mint1)
	if err != nil {
		return "", "", err
	}
	v0PK, err := mustKey32(p.TokenVault0)
	if err != nil {
		return "", "", err
	}
	v1PK, err := mustKey32(p.TokenVault1)
	if err != nil {
		return "", "", err
	}
	spacing := p.TickSpacing
	if spacing <= 0 {
		spacing = 10
	}
	startLo := clmmTickArrayStartIndex(p.TickLower, 60, spacing)
	startHi := clmmTickArrayStartIndex(p.TickUpper, 60, spacing)
	var loTickBE, hiTickBE, startLoBE, startHiBE [4]byte
	binary.BigEndian.PutUint32(loTickBE[:], uint32(p.TickLower))
	binary.BigEndian.PutUint32(hiTickBE[:], uint32(p.TickUpper))
	binary.BigEndian.PutUint32(startLoBE[:], uint32(startLo))
	binary.BigEndian.PutUint32(startHiBE[:], uint32(startHi))

	protoPosAddr, _, err := FindProgramAddress(RaydiumCLMMProgram, []byte("position"), poolPK[:], loTickBE[:], hiTickBE[:])
	if err != nil {
		return "", "", err
	}
	protoPosPK, _ := mustKey32(protoPosAddr)
	taLoAddr, _, err := FindProgramAddress(RaydiumCLMMProgram, []byte("tick_array"), poolPK[:], startLoBE[:])
	if err != nil {
		return "", "", err
	}
	taHiAddr, _, err := FindProgramAddress(RaydiumCLMMProgram, []byte("tick_array"), poolPK[:], startHiBE[:])
	if err != nil {
		return "", "", err
	}
	taLoPK, _ := mustKey32(taLoAddr)
	taHiPK, _ := mustKey32(taHiAddr)

	personalPosAddr, _, err := FindProgramAddress(RaydiumCLMMProgram, []byte("position"), nftPK[:])
	if err != nil {
		return "", "", err
	}
	personalPosPK, _ := mustKey32(personalPosAddr)
	ownerB58 := Base58(p.Owner[:])
	ata0Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint0)
	ata1Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint1)
	ata0PK, _ := mustKey32(ata0Addr)
	ata1PK, _ := mustKey32(ata1Addr)
	tok22PK, _ := mustKey32(Token2022)
	ataProgPK, _ := mustKey32(AssociatedToken)
	nftATAAddr, _, _ := FindProgramAddress(AssociatedToken, p.Owner[:], tok22PK[:], nftPK[:])
	nftATAPK, _ := mustKey32(nftATAAddr)
	sysPK, _ := mustKey32(System)
	tokPK, _ := mustKey32(Token)
	rentPK, _ := mustKey32(SolanaSysvarRent)
	progPK, _ := mustKey32(RaydiumCLMMProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 420_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	_ = b.appendCreateATAIdempotent(iPayer, ata0PK, p.Owner, mint0PK)
	_ = b.appendCreateATAIdempotent(iPayer, ata1PK, p.Owner, mint1PK)
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	iAta0 := b.addKey(ata0PK, false, true)
	iAta1 := b.addKey(ata1PK, false, true)

	wrappedSOLIdx := -1
	if p.Mint0 == SOL && p.Amount0Bound > 0 {
		var xfer [12]byte
		binary.LittleEndian.PutUint32(xfer[:4], 2)
		binary.LittleEndian.PutUint64(xfer[4:12], p.Amount0Bound)
		b.ixs = append(b.ixs, legacyIxSpec{program: sysPK, accounts: []int{iPayer, iAta0}, data: xfer[:]})
		b.ixs = append(b.ixs, legacyIxSpec{program: tokPK, accounts: []int{iAta0}, data: []byte{17}})
		wrappedSOLIdx = iAta0
	} else if p.Mint1 == SOL && p.Amount1Bound > 0 {
		var xfer [12]byte
		binary.LittleEndian.PutUint32(xfer[:4], 2)
		binary.LittleEndian.PutUint64(xfer[4:12], p.Amount1Bound)
		b.ixs = append(b.ixs, legacyIxSpec{program: sysPK, accounts: []int{iPayer, iAta1}, data: xfer[:]})
		b.ixs = append(b.ixs, legacyIxSpec{program: tokPK, accounts: []int{iAta1}, data: []byte{17}})
		wrappedSOLIdx = iAta1
	}

	iNftMint := b.addKey(nftPK, true, true) // 2nd signer (ephemeral NFT mint)
	iNftATA := b.addKey(nftATAPK, false, true)
	iPool := b.addKey(poolPK, false, true)
	iProtoPos := b.addKey(protoPosPK, false, true)
	iTaLo := b.addKey(taLoPK, false, true)
	iTaHi := b.addKey(taHiPK, false, true)
	iPersonal := b.addKey(personalPosPK, false, true)
	iV0 := b.addKey(v0PK, false, true)
	iV1 := b.addKey(v1PK, false, true)
	iRent := b.addKey(rentPK, false, false)
	iATAProg := b.addKey(ataProgPK, false, false)
	iTok22 := b.addKey(tok22PK, false, false)
	iM0 := b.addKey(mint0PK, false, false)
	iM1 := b.addKey(mint1PK, false, false)
	_ = b.addKey(progPK, false, false)

	// open_position_with_token22_nft data: disc(8) | tick_lower(i32) | tick_upper(i32) | start_lo(i32) | start_hi(i32) | liq(u128) | amt0_max(u64) | amt1_max(u64) | with_metadata(bool) | base_flag(Option<bool>)
	data := make([]byte, 8+4+4+4+4+16+8+8+1+1)
	copy(data[:8], discRaydiumOpenPosT22NFT[:])
	binary.LittleEndian.PutUint32(data[8:12], uint32(p.TickLower))
	binary.LittleEndian.PutUint32(data[12:16], uint32(p.TickUpper))
	binary.LittleEndian.PutUint32(data[16:20], uint32(startLo))
	binary.LittleEndian.PutUint32(data[20:24], uint32(startHi))
	binary.LittleEndian.PutUint64(data[24:32], p.Liquidity)
	binary.LittleEndian.PutUint64(data[40:48], p.Amount0Bound)
	binary.LittleEndian.PutUint64(data[48:56], p.Amount1Bound)
	data[56] = 0 // with_metadata = false
	data[57] = 0 // Option::None

	// Exact 20-account Raydium CLMM open_position_with_token22_nft Anchor IDL order:
	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPayer, iPayer, iNftMint, iNftATA, iPool, iProtoPos, iTaLo, iTaHi, iPersonal,
			iAta0, iAta1, iV0, iV1, iRent, iSys, iTok, iATAProg, iTok22, iM0, iM1,
		},
		data: data,
	})
	if wrappedSOLIdx >= 0 {
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  tokPK,
			accounts: []int{wrappedSOLIdx, iPayer, iPayer},
			data:     []byte{9}, // Token::CloseAccount
		})
	}
	msg, err := encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
	if err != nil {
		return "", "", err
	}
	coSig := ed25519.Sign(nftPriv, msg)
	pkt := make([]byte, 0, 1+128+len(msg))
	pkt = append(pkt, 2) // 2 signatures: [0]=owner (blank), [1]=ephemeral NFT mint (signed)
	pkt = append(pkt, make([]byte, 64)...)
	pkt = append(pkt, coSig...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt), Base58(nftPK[:]), nil
}

// BuildRaydiumCLMMDecreaseLiquidityV2Message builds a 1-signer Raydium CLMM decrease_liquidity_v2 message
// (pass Liquidity=0 to collect accrued LP fees cleanly without closing the position).
func BuildRaydiumCLMMDecreaseLiquidityV2Message(p CLMMLiquidityParams) ([]byte, error) {
	poolPK, err := mustKey32(p.PoolAddress)
	if err != nil {
		return nil, err
	}
	nftMintPK, err := mustKey32(p.PositionMint)
	if err != nil {
		return nil, err
	}
	mint0PK, err := mustKey32(p.Mint0)
	if err != nil {
		return nil, err
	}
	mint1PK, err := mustKey32(p.Mint1)
	if err != nil {
		return nil, err
	}
	v0PK, err := mustKey32(p.TokenVault0)
	if err != nil {
		return nil, err
	}
	v1PK, err := mustKey32(p.TokenVault1)
	if err != nil {
		return nil, err
	}
	spacing := p.TickSpacing
	if spacing <= 0 {
		spacing = 10
	}
	startLo := clmmTickArrayStartIndex(p.TickLower, 60, spacing)
	startHi := clmmTickArrayStartIndex(p.TickUpper, 60, spacing)
	var loTickBE, hiTickBE, startLoBE, startHiBE [4]byte
	binary.BigEndian.PutUint32(loTickBE[:], uint32(p.TickLower))
	binary.BigEndian.PutUint32(hiTickBE[:], uint32(p.TickUpper))
	binary.BigEndian.PutUint32(startLoBE[:], uint32(startLo))
	binary.BigEndian.PutUint32(startHiBE[:], uint32(startHi))
	protoPosAddr, _, _ := FindProgramAddress(RaydiumCLMMProgram, []byte("position"), poolPK[:], loTickBE[:], hiTickBE[:])
	protoPosPK, _ := mustKey32(protoPosAddr)
	taLoAddr, _, _ := FindProgramAddress(RaydiumCLMMProgram, []byte("tick_array"), poolPK[:], startLoBE[:])
	taHiAddr, _, _ := FindProgramAddress(RaydiumCLMMProgram, []byte("tick_array"), poolPK[:], startHiBE[:])
	taLoPK, _ := mustKey32(taLoAddr)
	taHiPK, _ := mustKey32(taHiAddr)
	personalPosAddr := strings.TrimSpace(p.PositionAddr)
	if personalPosAddr == "" {
		personalPosAddr, _, _ = FindProgramAddress(RaydiumCLMMProgram, []byte("position"), nftMintPK[:])
	}
	personalPosPK, err := mustKey32(personalPosAddr)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	ata0Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint0)
	ata1Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint1)
	ata0PK, _ := mustKey32(ata0Addr)
	ata1PK, _ := mustKey32(ata1Addr)
	tok22PK, _ := mustKey32(Token2022)
	nftATAAddr, _, _ := FindProgramAddress(AssociatedToken, p.Owner[:], tok22PK[:], nftMintPK[:])
	nftATAPK, _ := mustKey32(nftATAAddr)
	tokPK, _ := mustKey32(Token)
	memoPK, _ := mustKey32(MemoProgram)
	progPK, _ := mustKey32(RaydiumCLMMProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 300_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	_ = b.appendCreateATAIdempotent(iPayer, ata0PK, p.Owner, mint0PK)
	_ = b.appendCreateATAIdempotent(iPayer, ata1PK, p.Owner, mint1PK)
	iNftATA := b.addKey(nftATAPK, false, false)
	iPersonal := b.addKey(personalPosPK, false, true)
	iPool := b.addKey(poolPK, false, true)
	iProtoPos := b.addKey(protoPosPK, false, true)
	iV0 := b.addKey(v0PK, false, true)
	iV1 := b.addKey(v1PK, false, true)
	iTaLo := b.addKey(taLoPK, false, true)
	iTaHi := b.addKey(taHiPK, false, true)
	iAta0 := b.addKey(ata0PK, false, true)
	iAta1 := b.addKey(ata1PK, false, true)
	iTok := b.addKey(tokPK, false, false)
	iTok22 := b.addKey(tok22PK, false, false)
	iMemo := b.addKey(memoPK, false, false)
	iM0 := b.addKey(mint0PK, false, false)
	iM1 := b.addKey(mint1PK, false, false)
	_ = b.addKey(progPK, false, false)

	// decrease_liquidity_v2 data: disc(8) | liquidity(u128) | amount_0_min(u64) | amount_1_min(u64)
	data := make([]byte, 8+16+8+8)
	copy(data[:8], discCLMMDecreaseLiqV2[:])
	binary.LittleEndian.PutUint64(data[8:16], p.Liquidity)
	binary.LittleEndian.PutUint64(data[24:32], p.Amount0Bound)
	binary.LittleEndian.PutUint64(data[32:40], p.Amount1Bound)

	b.ixs = append(b.ixs, legacyIxSpec{
		program: progPK,
		accounts: []int{
			iPayer, iNftATA, iPersonal, iPool, iProtoPos, iV0, iV1,
			iTaLo, iTaHi, iAta0, iAta1, iTok, iTok22, iMemo, iM0, iM1,
		},
		data: data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildOrcaWhirlpoolCollectFeesV2Message builds a real 1-signer Orca Whirlpool
// update_fees_and_rewards + collect_fees_v2 tx with exact 13-account IDL order.
func BuildOrcaWhirlpoolCollectFeesV2Message(p CLMMLiquidityParams) ([]byte, error) {
	poolPK, err := mustKey32(p.PoolAddress)
	if err != nil {
		return nil, err
	}
	posPK, err := mustKey32(p.PositionAddr)
	if err != nil {
		return nil, err
	}
	posMint := strings.TrimSpace(p.PositionMint)
	if posMint == "" {
		return nil, errors.New("Orca collect_fees_v2 requires PositionMint to derive position_token_account")
	}
	posMintPK, err := mustKey32(posMint)
	if err != nil {
		return nil, err
	}
	mint0PK, err := mustKey32(p.Mint0)
	if err != nil {
		return nil, err
	}
	mint1PK, err := mustKey32(p.Mint1)
	if err != nil {
		return nil, err
	}
	v0PK, err := mustKey32(p.TokenVault0)
	if err != nil {
		return nil, err
	}
	v1PK, err := mustKey32(p.TokenVault1)
	if err != nil {
		return nil, err
	}
	spacing := p.TickSpacing
	if spacing <= 0 {
		spacing = 64
	}
	startLo := clmmTickArrayStartIndex(p.TickLower, 88, spacing)
	startHi := clmmTickArrayStartIndex(p.TickUpper, 88, spacing)
	taLoAddr, _, _ := FindProgramAddress(OrcaWhirlpoolProgram, []byte("tick_array"), poolPK[:], []byte(fmt.Sprintf("%d", startLo)))
	taHiAddr, _, _ := FindProgramAddress(OrcaWhirlpoolProgram, []byte("tick_array"), poolPK[:], []byte(fmt.Sprintf("%d", startHi)))
	taLoPK, _ := mustKey32(taLoAddr)
	taHiPK, _ := mustKey32(taHiAddr)

	ownerB58 := Base58(p.Owner[:])
	posATAAddr, err := WENMiningAssociatedTokenAddress(ownerB58, Base58(posMintPK[:]))
	if err != nil {
		return nil, err
	}
	posATAPK, _ := mustKey32(posATAAddr)
	ata0Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint0)
	ata1Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint1)
	ata0PK, _ := mustKey32(ata0Addr)
	ata1PK, _ := mustKey32(ata1Addr)
	tokPK, _ := mustKey32(Token)
	memoPK, _ := mustKey32(MemoProgram)
	progPK, _ := mustKey32(OrcaWhirlpoolProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 240_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	_ = b.appendCreateATAIdempotent(iPayer, ata0PK, p.Owner, mint0PK)
	_ = b.appendCreateATAIdempotent(iPayer, ata1PK, p.Owner, mint1PK)
	iPool := b.addKey(poolPK, false, true)
	iPos := b.addKey(posPK, false, true)
	iPosATA := b.addKey(posATAPK, false, false)
	iTaLo := b.addKey(taLoPK, false, false)
	iTaHi := b.addKey(taHiPK, false, false)
	iM0 := b.addKey(mint0PK, false, false)
	iM1 := b.addKey(mint1PK, false, false)
	iAta0 := b.addKey(ata0PK, false, true)
	iAta1 := b.addKey(ata1PK, false, true)
	iV0 := b.addKey(v0PK, false, true)
	iV1 := b.addKey(v1PK, false, true)
	iTok := b.addKey(tokPK, false, false)
	iMemo := b.addKey(memoPK, false, false)
	_ = b.addKey(progPK, false, false)

	// Ix 1: update_fees_and_rewards (must precede collect_fees_v2 so accrued fees aren't stale 0)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iPool, iPos, iTaLo, iTaHi},
		data:     append([]byte{}, discOrcaUpdateFees[:]...),
	})
	// Ix 2: collect_fees_v2 — exact 13-account Orca Whirlpool IDL order:
	// [0] whirlpool, [1] position_authority, [2] position, [3] position_token_account,
	// [4] token_mint_a, [5] token_mint_b, [6] token_owner_account_a, [7] token_vault_a,
	// [8] token_owner_account_b, [9] token_vault_b, [10] token_program_a, [11] token_program_b, [12] memo_program
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iPool, iPayer, iPos, iPosATA, iM0, iM1, iAta0, iV0, iAta1, iV1, iTok, iTok, iMemo},
		data:     append(append([]byte{}, discOrcaCollectFeesV2[:]...), 0), // Option::None remaining_accounts_info
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildOrcaWhirlpoolDecreaseLiquidityV2Message builds a real 1-signer Orca Whirlpool
// update_fees_and_rewards + decrease_liquidity_v2 message.
func BuildOrcaWhirlpoolDecreaseLiquidityV2Message(p CLMMLiquidityParams) ([]byte, error) {
	if p.Liquidity == 0 {
		return nil, errors.New("Orca decrease_liquidity_v2 requires liquidity > 0")
	}
	poolPK, err := mustKey32(p.PoolAddress)
	if err != nil {
		return nil, err
	}
	posPK, err := mustKey32(p.PositionAddr)
	if err != nil {
		return nil, err
	}
	posMint := strings.TrimSpace(p.PositionMint)
	if posMint == "" {
		return nil, errors.New("Orca decrease_liquidity_v2 requires PositionMint")
	}
	posMintPK, err := mustKey32(posMint)
	if err != nil {
		return nil, err
	}
	mint0PK, err := mustKey32(p.Mint0)
	if err != nil {
		return nil, err
	}
	mint1PK, err := mustKey32(p.Mint1)
	if err != nil {
		return nil, err
	}
	v0PK, err := mustKey32(p.TokenVault0)
	if err != nil {
		return nil, err
	}
	v1PK, err := mustKey32(p.TokenVault1)
	if err != nil {
		return nil, err
	}
	spacing := p.TickSpacing
	if spacing <= 0 {
		spacing = 64
	}
	startLo := clmmTickArrayStartIndex(p.TickLower, 88, spacing)
	startHi := clmmTickArrayStartIndex(p.TickUpper, 88, spacing)
	taLoAddr, _, _ := FindProgramAddress(OrcaWhirlpoolProgram, []byte("tick_array"), poolPK[:], []byte(fmt.Sprintf("%d", startLo)))
	taHiAddr, _, _ := FindProgramAddress(OrcaWhirlpoolProgram, []byte("tick_array"), poolPK[:], []byte(fmt.Sprintf("%d", startHi)))
	taLoPK, _ := mustKey32(taLoAddr)
	taHiPK, _ := mustKey32(taHiAddr)
	ownerB58 := Base58(p.Owner[:])
	posATAAddr, _ := WENMiningAssociatedTokenAddress(ownerB58, Base58(posMintPK[:]))
	posATAPK, _ := mustKey32(posATAAddr)
	ata0Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint0)
	ata1Addr, _ := WENMiningAssociatedTokenAddress(ownerB58, p.Mint1)
	ata0PK, _ := mustKey32(ata0Addr)
	ata1PK, _ := mustKey32(ata1Addr)
	tokPK, _ := mustKey32(Token)
	memoPK, _ := mustKey32(MemoProgram)
	progPK, _ := mustKey32(OrcaWhirlpoolProgram)

	cu := p.ComputeCU
	if cu == 0 {
		cu = 300_000
	}
	b, iPayer := newWENMiningMsgBuilder(p.Owner, cu, p.MicroLam)
	_ = b.appendCreateATAIdempotent(iPayer, ata0PK, p.Owner, mint0PK)
	_ = b.appendCreateATAIdempotent(iPayer, ata1PK, p.Owner, mint1PK)
	iPool := b.addKey(poolPK, false, true)
	iPos := b.addKey(posPK, false, true)
	iPosATA := b.addKey(posATAPK, false, false)
	iTaLo := b.addKey(taLoPK, false, true)
	iTaHi := b.addKey(taHiPK, false, true)
	iM0 := b.addKey(mint0PK, false, false)
	iM1 := b.addKey(mint1PK, false, false)
	iAta0 := b.addKey(ata0PK, false, true)
	iAta1 := b.addKey(ata1PK, false, true)
	iV0 := b.addKey(v0PK, false, true)
	iV1 := b.addKey(v1PK, false, true)
	iTok := b.addKey(tokPK, false, false)
	iMemo := b.addKey(memoPK, false, false)
	_ = b.addKey(progPK, false, false)

	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iPool, iPos, iTaLo, iTaHi},
		data:     append([]byte{}, discOrcaUpdateFees[:]...),
	})
	// decrease_liquidity_v2: disc(8) | liquidity_amount(u128) | token_min_a(u64) | token_min_b(u64) | Option<RemainingAccountsInfo>(1)
	data := make([]byte, 8+16+8+8+1)
	copy(data[:8], discCLMMDecreaseLiqV2[:])
	binary.LittleEndian.PutUint64(data[8:16], p.Liquidity)
	binary.LittleEndian.PutUint64(data[24:32], p.Amount0Bound)
	binary.LittleEndian.PutUint64(data[32:40], p.Amount1Bound)
	data[40] = 0
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iPool, iTok, iTok, iMemo, iPayer, iPos, iPosATA, iM0, iM1, iAta0, iAta1, iV0, iV1, iTaLo, iTaHi},
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}
