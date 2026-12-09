// Package driver defines the single architectural bifurcation in Layer 1
// between terminal-backed resident TUI drivers ("term") and built-in model API
// loop drivers ("api").
package driver

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Mode identifies the execution substrate owned by a SessionDriver.
type Mode string

const (
	// ModeTerm runs interactive CLI agents inside managed roami-term resident TUI panes.
	ModeTerm Mode = "term"
	// ModeAPI runs the built-in Roami native model API loop with zero PTY/terminal coupling.
	ModeAPI Mode = "api"
)

// Valid reports whether m is one of the canonical session driver modes.
func (m Mode) Valid() bool {
	return m == ModeTerm || m == ModeAPI
}

var (
	ErrInvalidDriver           = errors.New("INVALID_SESSION_DRIVER")
	ErrDriverAlreadyRegistered = errors.New("SESSION_DRIVER_ALREADY_REGISTERED")
	ErrDriverNotFound          = errors.New("SESSION_DRIVER_NOT_FOUND")
	ErrExecutorNotFound        = errors.New("SESSION_EXECUTOR_NOT_FOUND")
)

// Capabilities declares the execution semantics exposed by a driver or executor.
type Capabilities struct {
	Interactive       bool `json:"interactive"`
	Persistent        bool `json:"persistent"`
	ResidentTUI       bool `json:"residentTui"`
	GatewayRouted     bool `json:"gatewayRouted"`
	Managed           bool `json:"managed"`
	RequiresTerminal  bool `json:"requiresTerminal"`
	SupportsModelLoop bool `json:"supportsModelLoop"`
}

// DriverDescriptor summarizes a registered session driver and its owned executors.
type DriverDescriptor struct {
	Mode         Mode         `json:"mode"`
	Name         string       `json:"name"`
	DisplayName  string       `json:"displayName"`
	Executors    []string     `json:"executors"`
	Capabilities Capabilities `json:"capabilities"`
}

// ExecutorDescriptor describes a single executor candidate owned by a driver.
type ExecutorDescriptor struct {
	Kind         string       `json:"kind"`
	DisplayName  string       `json:"displayName"`
	DriverMode   Mode         `json:"driverMode"`
	Installed    bool         `json:"installed"`
	Tracked      bool         `json:"tracked"`
	Capabilities Capabilities `json:"capabilities"`
}

// SessionDriver is the unified Layer 1 driver contract implemented by
// driver/term (roami-term resident TUI) and driver/api (built-in native API loop).
type SessionDriver interface {
	Mode() Mode
	Descriptor() DriverDescriptor
	SupportsExecutor(kind string) bool
	Executors() []ExecutorDescriptor
}

// Registry maintains a deterministic, concurrency-safe mapping of session drivers.
type Registry struct {
	mu      sync.RWMutex
	drivers map[Mode]SessionDriver
}

// NewRegistry creates an empty session driver registry.
func NewRegistry() *Registry {
	return &Registry{drivers: map[Mode]SessionDriver{}}
}

func isNilDriver(d SessionDriver) bool {
	if d == nil {
		return true
	}
	v := reflect.ValueOf(d)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// Register adds a driver under its declared Mode(), rejecting nil, invalid, or
// duplicate registrations fail-closed.
func (r *Registry) Register(d SessionDriver) error {
	if r == nil || isNilDriver(d) {
		return ErrInvalidDriver
	}
	mode := d.Mode()
	if !mode.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidDriver, mode)
	}
	desc := d.Descriptor()
	if desc.Mode != mode || desc.Name == "" {
		return fmt.Errorf("%w: descriptor mismatch for %q", ErrInvalidDriver, mode)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.drivers[mode]; exists {
		return fmt.Errorf("%w: %s", ErrDriverAlreadyRegistered, mode)
	}
	r.drivers[mode] = d
	return nil
}

// MustRegister registers d or panics on contract violation.
func (r *Registry) MustRegister(d SessionDriver) {
	if err := r.Register(d); err != nil {
		panic(err)
	}
}

// Get returns the driver registered for mode.
func (r *Registry) Get(mode Mode) (SessionDriver, bool) {
	if r == nil || !mode.Valid() {
		return nil, false
	}
	r.mu.RLock()
	d, ok := r.drivers[mode]
	r.mu.RUnlock()
	if !ok || isNilDriver(d) {
		return nil, false
	}
	return d, true
}

// ResolveExecutor finds the unique driver owning executor kind.
func (r *Registry) ResolveExecutor(kind string) (SessionDriver, error) {
	if r == nil || kind == "" {
		return nil, ErrExecutorNotFound
	}
	r.mu.RLock()
	ordered := r.orderedDriversLocked()
	r.mu.RUnlock()
	var matched SessionDriver
	for _, d := range ordered {
		if d.SupportsExecutor(kind) {
			if matched != nil {
				return nil, fmt.Errorf("%w: ambiguous executor %q", ErrInvalidDriver, kind)
			}
			matched = d
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("%w: %s", ErrExecutorNotFound, kind)
	}
	return matched, nil
}

// ModeForExecutor resolves the Mode ("term" | "api") for an executor kind.
func (r *Registry) ModeForExecutor(kind string) (Mode, error) {
	d, err := r.ResolveExecutor(kind)
	if err != nil {
		return "", err
	}
	return d.Mode(), nil
}

// Descriptors returns all registered driver descriptors sorted by mode.
func (r *Registry) Descriptors() []DriverDescriptor {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	ordered := r.orderedDriversLocked()
	r.mu.RUnlock()
	out := make([]DriverDescriptor, 0, len(ordered))
	for _, d := range ordered {
		desc := d.Descriptor()
		executors := append([]string(nil), desc.Executors...)
		sort.Strings(executors)
		desc.Executors = executors
		out = append(out, desc)
	}
	return out
}

// Executors aggregates all executor descriptors across registered drivers in
// deterministic (driver mode, executor kind) order.
func (r *Registry) Executors() []ExecutorDescriptor {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	ordered := r.orderedDriversLocked()
	r.mu.RUnlock()
	var out []ExecutorDescriptor
	for _, d := range ordered {
		items := append([]ExecutorDescriptor(nil), d.Executors()...)
		sort.Slice(items, func(i, j int) bool { return items[i].Kind < items[j].Kind })
		out = append(out, items...)
	}
	return out
}

func (r *Registry) orderedDriversLocked() []SessionDriver {
	modes := make([]string, 0, len(r.drivers))
	for mode := range r.drivers {
		modes = append(modes, string(mode))
	}
	sort.Strings(modes)
	out := make([]SessionDriver, 0, len(modes))
	for _, m := range modes {
		if d := r.drivers[Mode(m)]; !isNilDriver(d) {
			out = append(out, d)
		}
	}
	return out
}
