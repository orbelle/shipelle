package server

import "time"

type waits struct {
	provisionPoll     time.Duration
	provisionWait     time.Duration
	opEvery           time.Duration
	opTries           int
	sandboxStep       time.Duration
	sandboxEvery      time.Duration
	sandboxPowerLimit time.Duration
	sandboxExecLimit  time.Duration
	secretEvery       time.Duration
	secretRead        time.Duration
	secretListed      time.Duration
	keyEvery          time.Duration
	keyWait           time.Duration
	proofWrite        time.Duration
	proofSettle       time.Duration
}

var normalWaits = waits{
	provisionPoll:     2 * time.Second,
	provisionWait:     3 * time.Minute,
	opEvery:           3 * time.Second,
	opTries:           20,
	sandboxStep:       150 * time.Second,
	sandboxEvery:      3 * time.Second,
	sandboxPowerLimit: 90 * time.Second,
	sandboxExecLimit:  200 * time.Second,
	secretEvery:       2 * time.Second,
	secretRead:        20 * time.Second,
	secretListed:      60 * time.Second,
	keyEvery:          2 * time.Second,
	keyWait:           90 * time.Second,
	proofWrite:        20 * time.Second,
	proofSettle:       30 * time.Second,
}

func (s *Server) waiting() *waits {
	if s.waits == nil {
		return &normalWaits
	}
	return s.waits
}
