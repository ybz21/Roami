package agent

import (
	"os"
	"strings"
)

const (
	DefaultNodeOldSpaceSizeFlag = "--max-old-space-size=1024"
	DefaultNodeOptimizeSizeFlag = "--optimize-for-size"
	DefaultNodeOptions          = DefaultNodeOldSpaceSizeFlag + " " + DefaultNodeOptimizeSizeFlag
	DefaultMallocArenaMax       = "2"
	DefaultGoGC                 = "50"
	DefaultGoMemLimit           = "384MiB"
)

type runtimeFamily int

const (
	runtimeFamilyUnknown runtimeFamily = iota
	runtimeFamilyNode
	runtimeFamilyGo
)

func classifyRuntimeFamily(kind string) runtimeFamily {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "claude", "mcode", "minimax-code":
		return runtimeFamilyNode
	case "antigravity", "agy":
		return runtimeFamilyGo
	default:
		return runtimeFamilyUnknown
	}
}

// RuntimeMemoryEnvShellPrefix returns an inline POSIX shell environment prefix
// (with trailing space when non-empty) that injects overridable memory-tuning
// defaults for Node.js and Go agent runtimes.
func RuntimeMemoryEnvShellPrefix(kind string) string {
	switch classifyRuntimeFamily(kind) {
	case runtimeFamilyNode:
		return `MALLOC_ARENA_MAX="${MALLOC_ARENA_MAX:-` + DefaultMallocArenaMax + `}" ` +
			`NODE_OPTIONS="` + DefaultNodeOptions + `${NODE_OPTIONS:+ $NODE_OPTIONS}" `
	case runtimeFamilyGo:
		return `GOGC="${GOGC:-` + DefaultGoGC + `}" ` +
			`GOMEMLIMIT="${GOMEMLIMIT:-` + DefaultGoMemLimit + `}" `
	default:
		return ""
	}
}

// RuntimeMemoryEnvExport returns a POSIX shell `export ... && ` statement for
// compound shell commands (e.g. `if ...; then exec ...; fi`) where inline
// assignments cannot precede a shell keyword.
func RuntimeMemoryEnvExport(kind string) string {
	prefix := strings.TrimSpace(RuntimeMemoryEnvShellPrefix(kind))
	if prefix == "" {
		return ""
	}
	return "export " + prefix + " && "
}

// RuntimeMemoryEnvOverrides returns KEY=VALUE entries to merge into a child
// process environment (respecting any non-empty values already present in baseEnv).
// If baseEnv is nil, os.Environ() is consulted.
func RuntimeMemoryEnvOverrides(kind string, baseEnv []string) []string {
	family := classifyRuntimeFamily(kind)
	if family == runtimeFamilyUnknown {
		return nil
	}
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	existing := make(map[string]string, 4)
	for _, entry := range baseEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch k {
		case "NODE_OPTIONS", "MALLOC_ARENA_MAX", "GOGC", "GOMEMLIMIT":
			existing[k] = v
		}
	}
	switch family {
	case runtimeFamilyNode:
		var out []string
		if strings.TrimSpace(existing["MALLOC_ARENA_MAX"]) == "" {
			out = append(out, "MALLOC_ARENA_MAX="+DefaultMallocArenaMax)
		}
		merged := MergeNodeOptions(existing["NODE_OPTIONS"])
		out = append(out, "NODE_OPTIONS="+merged)
		return out
	case runtimeFamilyGo:
		var out []string
		if strings.TrimSpace(existing["GOGC"]) == "" {
			out = append(out, "GOGC="+DefaultGoGC)
		}
		if strings.TrimSpace(existing["GOMEMLIMIT"]) == "" {
			out = append(out, "GOMEMLIMIT="+DefaultGoMemLimit)
		}
		return out
	default:
		return nil
	}
}

// MergeNodeOptions prepends default V8 memory-tuning flags to an existing
// NODE_OPTIONS value without overriding flags the user already specified.
func MergeNodeOptions(existing string) string {
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return DefaultNodeOptions
	}
	fields := strings.Fields(existing)
	hasMaxOldSpace := false
	hasOptimizeSize := false
	for _, f := range fields {
		if f == "--max-old-space-size" || strings.HasPrefix(f, "--max-old-space-size=") {
			hasMaxOldSpace = true
		}
		if f == DefaultNodeOptimizeSizeFlag {
			hasOptimizeSize = true
		}
	}
	var defaults []string
	if !hasMaxOldSpace {
		defaults = append(defaults, DefaultNodeOldSpaceSizeFlag)
	}
	if !hasOptimizeSize {
		defaults = append(defaults, DefaultNodeOptimizeSizeFlag)
	}
	if len(defaults) == 0 {
		return existing
	}
	return strings.Join(defaults, " ") + " " + existing
}
