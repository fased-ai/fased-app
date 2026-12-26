// Package permissions combines current domain checks for a single operation.
// A decision is neither a stored grant nor authority for a subsequent operation.
package permissions

type Operation uint8

const (
	Disclosure Operation = iota + 1
	TaskRun
	ToolAccess
	AccountBinding
	OwnerAccess
	WorkflowOrder
	WalletAutomation
	NotificationDelivery
	WalletDebit
	Exposure
)

type Layer uint8

const (
	Invalid Layer = iota
	Account
	Policy
	Consent
	Destination
	Grant
	Activity
	Session
	Tools
	Risk
	layerCount
)

type Effect uint8

const (
	Deny Effect = iota + 1
	Confirm
	Allow
)

type Evidence [layerCount]Effect
type Decision struct {
	Effect Effect
	Reason Layer
}

func Check(ok bool) Effect {
	if ok {
		return Allow
	}
	return Deny
}

func (op Operation) required() []Layer {
	switch op {
	case OwnerAccess:
		return []Layer{Session, Activity}
	case WorkflowOrder:
		return []Layer{Grant, Policy, Account, Activity}
	case WalletAutomation:
		return []Layer{Account, Policy, Grant}
	case NotificationDelivery:
		return []Layer{Activity, Policy, Destination}
	case Disclosure:
		return []Layer{Consent, Destination}
	case Exposure:
		return []Layer{Activity, Policy, Risk}
	case WalletDebit:
		return []Layer{Account, Policy}
	case TaskRun:
		return []Layer{Activity, Grant, Policy}
	case ToolAccess:
		return []Layer{Session, Tools, Activity}
	case AccountBinding:
		return []Layer{Account, Policy}
	}
	return nil
}

// Evaluate cannot authorize a partial set of checks. Only an explicit Allow
// permits the caller to proceed. Confirm requires another evaluation.
func Evaluate(op Operation, e Evidence) Decision {
	layers := op.required()
	if len(layers) == 0 || e[Invalid] != 0 {
		return Decision{Deny, Invalid}
	}
	for _, layer := range layers {
		if e[layer] == 0 {
			return Decision{Deny, layer}
		}
	}
	result := Decision{Allow, Invalid}
	for layer := Layer(1); layer < layerCount; layer++ {
		switch e[layer] {
		case 0:
			continue
		case Allow:
		case Confirm:
			if result.Effect == Allow {
				result = Decision{Confirm, layer}
			}
		default:
			return Decision{Deny, layer}
		}
	}
	return result
}
