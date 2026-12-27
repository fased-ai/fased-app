package permissions

// DataAccess describes disclosure, never permission to execute a tool.
type DataAccess string

const (
	Off    DataAccess = "off"
	Masked DataAccess = "masked"
	Full   DataAccess = "full"
	Ask    DataAccess = "ask"
)

type Recipient uint8

const (
	Local Recipient = iota + 1
	Private
	External
)

// DataRules covers only the selected context. Ask requires a separate,
// specific selection. A general route approval cannot satisfy it.
type DataRules struct {
	Public     DataAccess `json:"public"`
	Identity   DataAccess `json:"identity"`
	Financial  DataAccess `json:"financial"`
	Orders     DataAccess `json:"orders"`
	Journal    DataAccess `json:"journal"`
	Strategies DataAccess `json:"strategies"`
	Files      DataAccess `json:"files"`
	Context    DataAccess `json:"context"`
	Secrets    DataAccess `json:"secrets"`
}

func Classify(to Recipient, exact bool) DataRules {
	r := DataRules{Public: Off, Identity: Off, Financial: Off, Orders: Off, Journal: Off, Strategies: Off, Files: Off, Context: Off, Secrets: Off}
	switch to {
	case Local:
		r.Identity, r.Financial, r.Orders, r.Context = Full, Full, Full, Full
	case Private, External:
		r.Identity, r.Financial, r.Orders, r.Context = Masked, Masked, Masked, Masked
		if to == External && exact {
			r.Financial = Full
		}
	default:
		return r
	}
	r.Public, r.Journal, r.Strategies, r.Files = Full, Ask, Ask, Ask
	return r
}

// Exclusions can only narrow a destination's rules. Secrets have no override.
type Exclusions struct {
	Public     bool `json:"public"`
	Identity   bool `json:"identity"`
	Financial  bool `json:"financial"`
	Orders     bool `json:"orders"`
	Journal    bool `json:"journal"`
	Strategies bool `json:"strategies"`
	Files      bool `json:"files"`
	Context    bool `json:"context"`
}

func (x Exclusions) Apply(r DataRules) DataRules {
	if x.Public {
		r.Public = Off
	}
	if x.Identity {
		r.Identity = Off
	}
	if x.Financial {
		r.Financial = Off
	}
	if x.Orders {
		r.Orders = Off
	}
	if x.Journal {
		r.Journal = Off
	}
	if x.Strategies {
		r.Strategies = Off
	}
	if x.Files {
		r.Files = Off
	}
	if x.Context {
		r.Context = Off
	}
	r.Secrets = Off
	return r
}

// ModelAccess distinguishes a route's capabilities from temporary consent to
// share Task inputs. It never confers execution or billing authority.
type ModelAccess struct {
	Account     string `json:"account,omitempty"`
	Interactive bool   `json:"interactive"`
	Scheduled   bool   `json:"scheduled"`
	Research    bool   `json:"research"`
	Shared      bool   `json:"shared"`
	Until       int64  `json:"until,omitempty"`
}
