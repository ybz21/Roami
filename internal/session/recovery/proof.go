// Package recovery centralizes host/directory identity proofs, session closure
// sealing invariants, and graded state convergence primitives for Layer 1.
package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/fsguard"
)

// HostProof computes a digest bound to the current machine, boot, and Linux
// process/cgroup/mount namespaces so copied local state cannot be replayed
// across hosts, reboots, or isolated containers.
func HostProof() string {
	var parts []string
	for _, path := range []string{"/etc/machine-id", "/proc/sys/kernel/random/boot_id"} {
		value, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(value)) == "" {
			return ""
		}
		parts = append(parts, strings.TrimSpace(string(value)))
	}
	for _, namespace := range []string{"pid", "cgroup", "mnt"} {
		info, err := os.Stat("/proc/self/ns/" + namespace)
		if err != nil {
			return ""
		}
		dev, ino, ok := fsguard.FileIdentity(info)
		if !ok {
			return ""
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d", namespace, dev, ino))
	}
	return IdentityHash(strings.Join(parts, "\x00"))
}

// DirectoryProof binds a directory path to its underlying device and inode so
// replaced or symlink-swapped workspaces are detected fail-closed.
func DirectoryProof(directory string) string {
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return ""
	}
	dev, ino, ok := fsguard.FileIdentity(info)
	if !ok {
		return ""
	}
	return IdentityHash(fmt.Sprintf("%s\x00%d:%d", directory, dev, ino))
}

// VerifyProofs checks that non-empty host and directory proofs match the
// current host and live directory identity.
func VerifyProofs(hostProof, directory, dirProof string) bool {
	currentHost := HostProof()
	currentDir := DirectoryProof(directory)
	return currentHost != "" && hostProof == currentHost && currentDir != "" && dirProof == currentDir
}

// IdentityHash produces a SHA-256 hex digest for canonical session identity tuples.
func IdentityHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
