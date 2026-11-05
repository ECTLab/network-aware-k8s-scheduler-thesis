package rescheduler

// PostCheck is a scheduled verification of a completed move (Eq. post-check).
type PostCheck struct {
	OpID          string  `json:"opId"`
	Chain         string  `json:"chain"`
	Service       string  `json:"service"`
	NewPod        string  `json:"newPod"`
	Node          string  `json:"node"`
	DueAt         float64 `json:"dueAt"`
	RBeforeMs     float64 `json:"rBeforeMs"`
	PredictedGain float64 `json:"predictedGainMs"`
	Attempts      int     `json:"attempts"`
}

// State is the persistent controller state: counters kappa_c, previous
// selections s_c, chain locks, window epochs, bans and pending post-checks.
// It is stored in a ConfigMap so that a restarted controller resumes.
type State struct {
	Kappa       map[string]int     `json:"kappa"`
	Selected    map[string]string  `json:"selected"`
	LockedUntil map[string]float64 `json:"lockedUntil"`
	Epoch       map[string]float64 `json:"epoch"`
	Bans        map[string]float64 `json:"bans"`
	PostChecks  []PostCheck        `json:"postChecks"`
	Moves       int                `json:"moves"`
}

// NewState returns an empty state.
func NewState() *State {
	s := &State{}
	s.ensure()
	return s
}

func (s *State) ensure() {
	if s.Kappa == nil {
		s.Kappa = map[string]int{}
	}
	if s.Selected == nil {
		s.Selected = map[string]string{}
	}
	if s.LockedUntil == nil {
		s.LockedUntil = map[string]float64{}
	}
	if s.Epoch == nil {
		s.Epoch = map[string]float64{}
	}
	if s.Bans == nil {
		s.Bans = map[string]float64{}
	}
}

// Ban keys are (microservice, node): after a move the old Pod no longer
// exists, so the ban applies to moving any replica of the microservice to
// that node during T_ban.
func banKey(service, node string) string { return service + "|" + node }

// Banned reports whether (service, node) is banned at time now.
func (s *State) Banned(service, node string, now float64) bool {
	return s.Bans[banKey(service, node)] > now
}

// Ban forbids (service, node) until `until`.
func (s *State) Ban(service, node string, until float64) {
	s.Bans[banKey(service, node)] = until
}

// Locked reports whether the chain is in its post-move lock.
func (s *State) Locked(chain string, now float64) bool {
	return s.LockedUntil[chain] > now
}

// Prune removes expired bans and locks.
func (s *State) Prune(now float64) {
	for k, until := range s.Bans {
		if until <= now {
			delete(s.Bans, k)
		}
	}
	for k, until := range s.LockedUntil {
		if until <= now {
			delete(s.LockedUntil, k)
		}
	}
}

// ResetKappa sets kappa_c = 0 and clears the previous selection.
func (s *State) ResetKappa(chain string) {
	s.Kappa[chain] = 0
	delete(s.Selected, chain)
}

// UpdateKappa applies Eq. persistence-counter and returns the new kappa_c.
func (s *State) UpdateKappa(chain, selection string) int {
	if selection == "" {
		s.ResetKappa(chain)
		return 0
	}
	if s.Selected[chain] == selection {
		s.Kappa[chain]++
	} else {
		s.Kappa[chain] = 1
	}
	s.Selected[chain] = selection
	return s.Kappa[chain]
}
