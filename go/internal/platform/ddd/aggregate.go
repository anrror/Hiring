// Package ddd provides the small amount of building-block plumbing shared by
// all bounded contexts (domain event collection and optimistic-lock versions).
// It carries no business behaviour.
package ddd

import "time"

// Event is a domain event emitted by an aggregate.
type Event struct {
	Name       string
	OccurredAt time.Time
	Payload    any
	// Metadata is optional per-event context (actor, request id, correlation).
	Metadata map[string]string
}

// Aggregate is embedded by aggregate roots. Version starts at 1 for a persisted
// aggregate; Raise increments it. BaseVersion records the version the aggregate
// was loaded at (or 1 for a new aggregate) so a repository can implement an
// optimistic lock: UPDATE ... WHERE version = BaseVersion.
type Aggregate struct {
	version     int
	baseVersion int
	events      []Event
}

// NewAggregate returns an aggregate at version 1 (the initial persisted state).
func NewAggregate() Aggregate { return Aggregate{version: 1, baseVersion: 1} }

// Version returns the current aggregate version (incremented by Raise).
func (a *Aggregate) Version() int { return a.version }

// BaseVersion returns the version the aggregate had when it was loaded/created.
// Repositories compare the persisted row's version against this value to detect
// concurrent modification.
func (a *Aggregate) BaseVersion() int {
	if a.baseVersion == 0 {
		return 1
	}
	return a.baseVersion
}

// Raise records a domain event and bumps the version. Callers must only raise
// after a successful state change.
func (a *Aggregate) Raise(name string, at time.Time, payload any) {
	a.version++
	a.events = append(a.events, Event{Name: name, OccurredAt: at, Payload: payload})
}

// Events returns the pending events in emission order.
func (a *Aggregate) Events() []Event { return a.events }

// ClearEvents drops pending events after they have been persisted/published.
func (a *Aggregate) ClearEvents() { a.events = nil }

// RaiseWithMeta records an event with metadata (actor/request/correlation).
func (a *Aggregate) RaiseWithMeta(name string, at time.Time, payload any, meta map[string]string) {
	a.version++
	a.events = append(a.events, Event{Name: name, OccurredAt: at, Payload: payload, Metadata: meta})
}

// Restore sets the version when rehydrating from storage; BaseVersion becomes
// the same value, anchoring the optimistic lock at the loaded state.
func (a *Aggregate) Restore(version int) {
	a.version = version
	a.baseVersion = version
}
