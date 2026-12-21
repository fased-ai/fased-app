package wenmining

import (
	"sync"

	"github.com/fased-ai/fased-app/internal/custody"
)

// MiningTraffic is engine-wide since startup. It includes idle work. No host
// names, wallet IDs, payloads or credentials are retained. Bytes count complete
// application messages, excluding TLS, framing, compression and control frames.
type MiningTraffic struct {
	Since          int64 `json:"since"`
	Attempts       int64 `json:"attempts"`
	HeliusAttempts int64 `json:"heliusAttempts"`
	Unattributed   int64 `json:"unattributed"`
	Retries        int64 `json:"retries"`
	Credits        int64 `json:"credits"`
	HeliusCredits  int64 `json:"heliusCredits"`
	WSIn           int64 `json:"wsIn"`
	WSOut          int64 `json:"wsOut"`
	WSBytesIn      int64 `json:"wsBytesIn"`
	WSBytesOut     int64 `json:"wsBytesOut"`
}

type trafficMeter struct {
	mu     sync.Mutex
	counts MiningTraffic
}

func (m *trafficMeter) snapshot() MiningTraffic {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counts
}

func (m *trafficMeter) message(in bool, size int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if in {
		m.counts.WSIn++
		m.counts.WSBytesIn += int64(size)
	} else {
		m.counts.WSOut++
		m.counts.WSBytesOut += int64(size)
	}
}

func (m *trafficMeter) record(u custody.MiningRPCUsage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts.Credits += u.Credits
	m.counts.HeliusCredits += u.HeliusCredits
	m.counts.Attempts += u.Attempts
	if u.BreakdownKnown {
		m.counts.HeliusAttempts += u.HeliusAttempts
		m.counts.Retries += u.Retries
	} else {
		m.counts.Unattributed += u.Attempts
	}
}

// The admission probe and reservation do not consume traffic. Direct attempts
// are counted at dispatch, signer work only when the socket returns its meter.
func (m *trafficMeter) observeSigner(gate custody.MiningRPCGate) custody.MiningRPCGate {
	if gate == nil {
		return nil
	}
	return func(host string, cost int64) (custody.MiningRPCBudget, func(custody.MiningRPCUsage), error) {
		limit, finish, err := gate(host, cost)
		if err != nil || cost != 0 || finish == nil {
			return limit, finish, err
		}
		return limit, func(u custody.MiningRPCUsage) {
			finish(u)
			m.record(u)
		}, nil
	}
}
