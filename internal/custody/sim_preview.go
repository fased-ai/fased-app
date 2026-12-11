package custody

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func humanProgramName(progID string) string {
	switch strings.TrimSpace(progID) {
	case SolanaSystemProgram:
		return "Solana System"
	case SolanaComputeBudget:
		return "Compute Budget"
	case SolanaTokenProgram:
		return "SPL Token"
	case SolanaToken2022:
		return "Token-2022"
	case SolanaATAProgram:
		return "Associated Token"
	case SolanaJupiterV6Program:
		return "Jupiter v6"
	case onchain.JupiterTriggerV1:
		return "Jupiter Trigger V1"
	case onchain.JupiterRecurringV1:
		return "Jupiter Recurring DCA"
	case onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetQAProgramID:
		return "WEN Mining"
	case onchain.FcodStakingDevnetProgramID:
		return "FCOD Staking"
	case SolanaMemoProgram:
		return "SPL Memo v2"
	default:
		if defiName := onchain.DeFiProgramName(progID); defiName != "" {
			return defiName
		}
		if len(progID) > 10 {
			return progID[:4] + "…" + progID[len(progID)-4:]
		}
		return progID
	}
}

func resolveOutputDecimals(outputMint string, outDecimals, fallbackDecimals uint8) uint8 {
	if outDecimals > 0 {
		return outDecimals
	}
	switch strings.TrimSpace(outputMint) {
	case onchain.SOL, "J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn", "mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So", "5oVNBeEEQvYi1cX3ir8Dx5n1P7pdxydbGF2X4TxVusJm", "9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE", onchain.WENMiningDevnetQAMint:
		return 9
	case onchain.USDC, "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB":
		return 6
	case "cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij", "2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9", onchain.WENMiningDevnetQABTCMint:
		return 8
	}
	if fallbackDecimals > 0 {
		return fallbackDecimals
	}
	return 6
}

func buildReviewSimPreview(
	op, symbol, mintAddr, outputMintAddr, amountHuman string,
	quotedOutRaw, minOutRaw uint64,
	decimals, outputDecimals uint8,
	estimatedUSD float64,
	estFeeLamports uint64,
	programs []string,
	simOK bool,
	simErr string,
	outputFreezeAuthority bool,
	allowBridgeDeposit bool,
	jupQuote *onchain.Quote,
) *SimPreview {
	if estFeeLamports == 0 {
		estFeeLamports = 5_000
	}
	feeSOL := FormatLamportsToSOL(estFeeLamports)
	seenProg := map[string]bool{}
	humanProgs := make([]string, 0, len(programs))
	for _, p := range programs {
		lbl := humanProgramName(p)
		if lbl != "" && !seenProg[lbl] {
			seenProg[lbl] = true
			humanProgs = append(humanProgs, lbl)
		}
	}

	deltas := make([]SimBalanceDelta, 0, 3)
	warnings := make([]string, 0, 2)
	summary := op

	switch op {
	case "solana.nativeTransfer":
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "out",
			Symbol:      "SOL",
			Mint:        onchain.SOL,
			AmountHuman: amountHuman,
			USD:         estimatedUSD,
		})
		summary = fmt.Sprintf("Send %s SOL", amountHuman)
	case "solana.splTransferChecked":
		sym := firstStr(symbol, "TOKEN")
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "out",
			Symbol:      sym,
			Mint:        mintAddr,
			AmountHuman: amountHuman,
			USD:         estimatedUSD,
		})
		summary = fmt.Sprintf("Send %s %s", amountHuman, sym)
	case "solana.batchNativeTransfer":
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "out",
			Symbol:      "SOL",
			Mint:        onchain.SOL,
			AmountHuman: amountHuman,
			USD:         estimatedUSD,
		})
		summary = fmt.Sprintf("Batch disperse %s SOL", amountHuman)
	case "solana.closeTokenAccount":
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "in",
			Symbol:      "SOL",
			Mint:        onchain.SOL,
			AmountHuman: "0.00203928",
		})
		summary = fmt.Sprintf("Close empty %s account & reclaim ~0.00204 SOL rent", firstStr(symbol, shortMintLabel(mintAddr)))
	case "solana.batchCloseTokenAccount":
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "in",
			Symbol:      "SOL",
			Mint:        onchain.SOL,
			AmountHuman: amountHuman,
		})
		summary = fmt.Sprintf("Batch close %s empty accounts & reclaim ~%s SOL rent", firstStr(symbol, "token"), amountHuman)
	case "solana.burnAndCloseTokenAccount":
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "in",
			Symbol:      "SOL",
			Mint:        onchain.SOL,
			AmountHuman: amountHuman,
		})
		warnings = append(warnings, "Irreversibly burns dust token balance(s) and closes account(s) to reclaim SOL rent")
		summary = fmt.Sprintf("Burn dust & close %s account(s) to reclaim ~%s SOL rent", firstStr(symbol, "1"), amountHuman)
	case "jupiter.swap":
		inSym := firstStr(symbol, "IN")
		deltas = append(deltas, SimBalanceDelta{
			Direction:   "out",
			Symbol:      inSym,
			Mint:        mintAddr,
			AmountHuman: amountHuman,
			USD:         estimatedUSD,
		})
		if quotedOutRaw > 0 || minOutRaw > 0 {
			outRaw := quotedOutRaw
			if outRaw == 0 {
				outRaw = minOutRaw
			}
			outSym := shortMintLabel(outputMintAddr)
			outDec := resolveOutputDecimals(outputMintAddr, outputDecimals, decimals)
			deltas = append(deltas, SimBalanceDelta{
				Direction:   "in",
				Symbol:      outSym,
				Mint:        outputMintAddr,
				AmountHuman: FormatRawAmount(outRaw, outDec),
				USD:         estimatedUSD,
			})
		}
		summary = fmt.Sprintf("Swap %s %s via Jupiter", amountHuman, inSym)
		if jupQuote != nil && jupQuote.PlatformFeeBPS > 0 {
			summary = fmt.Sprintf("%s (%.2f%% Fased fee)", summary, float64(jupQuote.PlatformFeeBPS)/100.0)
		}
	case "jupiter.triggerV1":
		summary = fmt.Sprintf("On-chain Jupiter Trigger V1 order (%s %s)", amountHuman, firstStr(symbol, "TOKEN"))
	case "jupiter.recurringV1":
		summary = fmt.Sprintf("On-chain Jupiter Recurring DCA order (%s %s)", amountHuman, firstStr(symbol, "TOKEN"))
	case DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		sym := firstStr(symbol, shortMintLabel(mintAddr))
		if amountHuman != "" && amountHuman != "0" {
			deltas = append(deltas, SimBalanceDelta{
				Direction:   "out",
				Symbol:      sym,
				Mint:        mintAddr,
				AmountHuman: amountHuman,
				USD:         estimatedUSD,
			})
		}
		if slices.Contains(programs, SolanaMemoProgram) && !slices.Contains(programs, SolanaTokenProgram) && !slices.Contains(programs, SolanaToken2022) {
			warnings = append(warnings, "Devnet/Fixture rehearsal memo — no protocol funds moved")
		}
		switch op {
		case DeFiOpStake:
			summary = fmt.Sprintf("Stake %s %s via DeFi protocol", amountHuman, sym)
		case DeFiOpSupply:
			summary = fmt.Sprintf("Supply %s %s collateral", amountHuman, sym)
		default:
			summary = fmt.Sprintf("Deposit %s %s into LP", amountHuman, sym)
		}
	case DeFiOpWithdraw, DeFiOpClaim:
		sym := firstStr(symbol, shortMintLabel(firstStr(outputMintAddr, mintAddr)))
		if amountHuman != "" && amountHuman != "0" {
			deltas = append(deltas, SimBalanceDelta{
				Direction:   "in",
				Symbol:      sym,
				Mint:        firstStr(outputMintAddr, mintAddr),
				AmountHuman: amountHuman,
				USD:         estimatedUSD,
			})
		}
		if slices.Contains(programs, SolanaMemoProgram) && !slices.Contains(programs, SolanaTokenProgram) && !slices.Contains(programs, SolanaToken2022) {
			warnings = append(warnings, "Devnet/Fixture rehearsal memo — no protocol funds moved")
		}
		if op == DeFiOpClaim {
			summary = fmt.Sprintf("Claim accrued DeFi yield (%s)", sym)
		} else {
			summary = fmt.Sprintf("Withdraw %s %s from DeFi position", amountHuman, sym)
		}
	default:
		if strings.HasPrefix(op, "mining.") {
			if amountHuman != "" && amountHuman != "0" {
				deltas = append(deltas, SimBalanceDelta{
					Direction:   "out",
					Symbol:      firstStr(symbol, "SOL"),
					Mint:        firstStr(mintAddr, onchain.SOL),
					AmountHuman: amountHuman,
					USD:         estimatedUSD,
				})
			}
			summary = fmt.Sprintf("WEN Mining %s", strings.TrimPrefix(op, "mining.wen."))
		}
	}

	deltas = append(deltas, SimBalanceDelta{
		Direction:   "fee",
		Symbol:      "SOL",
		Mint:        onchain.SOL,
		AmountHuman: feeSOL,
	})

	if !simOK && strings.TrimSpace(simErr) != "" {
		warnings = append(warnings, simErr)
	}
	if outputFreezeAuthority {
		warnings = append(warnings, "Output token has active freeze authority")
	}
	if allowBridgeDeposit {
		warnings = append(warnings, "Destination bypasses wallet allowlist (ephemeral bridge or private-send deposit address)")
	}

	var cu uint64
	if jupQuote != nil && jupQuote.ComputeUnits > 0 {
		cu = uint64(jupQuote.ComputeUnits)
	}
	return &SimPreview{
		Summary:      summary,
		FeeLamports:  estFeeLamports,
		FeeSOL:       feeSOL,
		ComputeUnits: cu,
		Programs:     humanProgs,
		Deltas:       deltas,
		Warnings:     warnings,
	}
}

func shortMintLabel(mint string) string {
	switch strings.TrimSpace(mint) {
	case onchain.SOL:
		return "SOL"
	case onchain.USDC:
		return "USDC"
	case "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB":
		return "USDT"
	case "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN":
		return "JUP"
	default:
		m := strings.TrimSpace(mint)
		if len(m) > 8 {
			return m[:4] + "…" + m[len(m)-4:]
		}
		return firstStr(m, "OUT")
	}
}
