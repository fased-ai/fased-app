package custody

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Keep each six-place amount exact across JSON, JavaScript and SQLite.
// Reject excess policy precision. Round outgoing estimates up, never down.
func usdMicros(value float64, estimate bool) (uint64, error) {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) || value >= 1<<32 {
		return 0, fmt.Errorf("%w: USD amount out of range", ErrPolicyDenied)
	}
	raw := strconv.FormatFloat(value, 'f', -1, 64)
	whole, fraction, _ := strings.Cut(raw, ".")
	var extra uint64
	if len(fraction) > 6 {
		if !estimate {
			return 0, fmt.Errorf("%w: USD limit exceeds six decimal places", ErrPolicyDenied)
		}
		fraction = fraction[:6]
		extra = 1
	}
	atoms, err := strconv.ParseUint(whole+fraction+strings.Repeat("0", 6-len(fraction)), 10, 64)
	if err != nil {
		return 0, err
	}
	return atoms + extra, nil
}

type usdLimits struct{ daily, weekly, loss uint64 }

func policyMicros(p WalletPolicy) (usdLimits, error) {
	var caps usdLimits
	var err error
	if caps.daily, err = usdMicros(p.MaxDailyUSD, false); err != nil {
		return caps, err
	}
	if caps.weekly, err = usdMicros(p.MaxWeeklyUSD, false); err != nil {
		return caps, err
	}
	caps.loss, err = usdMicros(p.DailyLossCapUSD, false)
	return caps, err
}

// Check the original decimal before a JSON conversion could round it to a different cap.
type ApprovalUSD float64

func (v *ApprovalUSD) UnmarshalJSON(raw []byte) error {
	amount, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return err
	}
	a := ApprovalUSD(amount)
	units, err := a.Atoms()
	exact, parseErr := ParseDecimalToBaseUnits(string(raw), 6)
	if err != nil || parseErr != nil || !exact.IsUint64() || exact.Uint64() != units {
		return errors.New("invalid maxApprovalUsd")
	}
	*v = a
	return nil
}
func (v ApprovalUSD) Atoms() (uint64, error) {
	units, err := usdMicros(float64(v), false)
	if err != nil || units == 0 {
		return 0, errors.New("a positive maxApprovalUsd with at most six decimal places is required")
	}
	return units, nil
}
