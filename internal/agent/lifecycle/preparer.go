package agentlifecycle

import (
	"context"
	"fmt"
	"reflect"
	"sync"
)

// InteractivePreparer installs scoped lifecycle callbacks and builds resume flags
// for an interactive agent kind without coupling spawn or revive to execution.
type InteractivePreparer interface {
	Kind() string
	PrepareInteractive(ctx context.Context, options SessionOptions) ([]string, error)
	ResumeArgs(conversation string) (args []string, clearSessionUUID bool)
}

var (
	interactivePreparersMu sync.RWMutex
	interactivePreparers   = map[string]InteractivePreparer{}
)

func isNilInteractivePreparer(preparer InteractivePreparer) bool {
	if preparer == nil {
		return true
	}
	v := reflect.ValueOf(preparer)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// RegisterInteractivePreparer registers a scoped interactive launch preparer by exact Kind().
func RegisterInteractivePreparer(preparer InteractivePreparer) error {
	if isNilInteractivePreparer(preparer) {
		return fmt.Errorf("INVALID_INTERACTIVE_PREPARER")
	}
	kind := preparer.Kind()
	if kind == "" {
		return fmt.Errorf("INVALID_INTERACTIVE_PREPARER")
	}
	interactivePreparersMu.Lock()
	defer interactivePreparersMu.Unlock()
	if _, exists := interactivePreparers[kind]; exists {
		return fmt.Errorf("INTERACTIVE_PREPARER_ALREADY_REGISTERED: %s", kind)
	}
	interactivePreparers[kind] = preparer
	return nil
}

func mustRegisterInteractivePreparer(preparer InteractivePreparer) {
	if err := RegisterInteractivePreparer(preparer); err != nil {
		panic(err)
	}
}

func lookupInteractivePreparer(kind string) (InteractivePreparer, bool) {
	if kind == "" {
		return nil, false
	}
	interactivePreparersMu.RLock()
	preparer, ok := interactivePreparers[kind]
	interactivePreparersMu.RUnlock()
	if !ok || isNilInteractivePreparer(preparer) || preparer.Kind() != kind {
		return nil, false
	}
	return preparer, true
}

// HasInteractivePreparer reports whether kind has a registered scoped interactive preparer.
func HasInteractivePreparer(kind string) bool {
	_, ok := lookupInteractivePreparer(kind)
	return ok
}

// InteractiveEnvBuilder encodes scoped environment variables for an interactive launch with the resolved model.
type InteractiveEnvBuilder interface {
	Env(model string) (map[string]string, error)
}

// InteractiveConfigPreparer is an optional extension of InteractivePreparer for providers
// that inject scoped lifecycle callbacks via environment variables alongside CLI flags.
type InteractiveConfigPreparer interface {
	InteractivePreparer
	PrepareInteractiveConfig(ctx context.Context, options SessionOptions) (args []string, env InteractiveEnvBuilder, err error)
}

// StrictScopedLauncher can be implemented by an InteractivePreparer whose agent
// must fail closed rather than falling back to an unscoped bare launch.
type StrictScopedLauncher interface {
	RequiresScopedLaunch() bool
}

// RequiresScopedLaunch reports whether kind forbids falling back to an unscoped bare launch.
func RequiresScopedLaunch(kind string) bool {
	preparer, ok := lookupInteractivePreparer(kind)
	if !ok {
		return false
	}
	strict, ok := preparer.(StrictScopedLauncher)
	return ok && strict.RequiresScopedLaunch()
}

// PrepareInteractive builds scoped lifecycle arguments when kind has a registered preparer.
func PrepareInteractive(ctx context.Context, kind string, options SessionOptions) (args []string, supported bool, err error) {
	args, _, supported, err = PrepareInteractiveConfig(ctx, kind, options)
	return args, supported, err
}

// PrepareInteractiveConfig builds scoped lifecycle arguments and optional env builder for a registered preparer.
func PrepareInteractiveConfig(ctx context.Context, kind string, options SessionOptions) (args []string, env InteractiveEnvBuilder, supported bool, err error) {
	preparer, ok := lookupInteractivePreparer(kind)
	if !ok {
		return nil, nil, false, nil
	}
	if configPreparer, ok := preparer.(InteractiveConfigPreparer); ok {
		args, env, err = configPreparer.PrepareInteractiveConfig(ctx, options)
		return args, env, true, err
	}
	args, err = preparer.PrepareInteractive(ctx, options)
	return args, nil, true, err
}

// ResumeInteractiveArgs returns the resume arguments and whether SessionUUID must be cleared before prefixing.
func ResumeInteractiveArgs(kind, conversation string) (args []string, clearSessionUUID, ok bool) {
	preparer, found := lookupInteractivePreparer(kind)
	if !found {
		return nil, false, false
	}
	args, clearSessionUUID = preparer.ResumeArgs(conversation)
	return args, clearSessionUUID, true
}
