// Package clock makes time a dependency so domain logic and tests are
// deterministic.
package clock

import "time"

// Clock returns the current time.
type Clock interface {
	Now() time.Time
}

// System is the production clock.
type System struct{}

func (System) Now() time.Time { return time.Now().UTC() }

// Fixed is a test clock.
type Fixed struct{ T time.Time }

func (f Fixed) Now() time.Time { return f.T }

// More is a test clock that advances by step on each call.
type More struct {
	T    time.Time
	Step time.Duration
}

func (m *More) Now() time.Time {
	cur := m.T
	m.T = m.T.Add(m.Step)
	return cur
}
