package mcode

import (
	"os"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

func TestMCodeBindingRejectsAnyIdentityChange(t *testing.T) {
	directory, home := t.TempDir(), t.TempDir()
	pid, explicit := os.Getpid(), true
	binding := record.SessionBinding{
		Name: "session", ID: "session", NativeProcess: "native", Created: "10", Server: "host", Pane: "p-1", PID: pid,
		Directory: directory, DirectoryProof: agentlifecycle.DirectoryProof(directory), HostProof: agentlifecycle.HostProof(),
		ProviderID: "mvs_021813f393244ed09bfa34fc8eeac235", ProviderHome: home,
		ProviderHomeProof: agentlifecycle.DirectoryProof(home), ProviderHomeExplicit: &explicit,
		Scope: "/scope", Processes: map[int]string{pid: "token"}, ForeignProcesses: map[int]string{},
	}
	if !bindingsMatch(binding, binding) {
		t.Fatal("identical binding rejected")
	}
	implicit := false
	for name, alter := range map[string]func(*record.SessionBinding){
		"host":              func(b *record.SessionBinding) { b.HostProof = "different" },
		"directory":         func(b *record.SessionBinding) { b.DirectoryProof = "different" },
		"profile":           func(b *record.SessionBinding) { b.ProviderHome = directory },
		"profile proof":     func(b *record.SessionBinding) { b.ProviderHomeProof = "" },
		"profile mode":      func(b *record.SessionBinding) { b.ProviderHomeExplicit = &implicit },
		"provider id":       func(b *record.SessionBinding) { b.ProviderID = "mvs_521813f393244ed09bfa34fc8eeac235" },
		"pane":              func(b *record.SessionBinding) { b.Pane = "p-4" },
		"scope":             func(b *record.SessionBinding) { b.Scope = "/other" },
		"processes":         func(b *record.SessionBinding) { b.Processes = map[int]string{pid: "other"} },
		"foreign processes": func(b *record.SessionBinding) { b.ForeignProcesses = map[int]string{42: "other"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := binding
			alter(&changed)
			if bindingsMatch(binding, changed) {
				t.Fatal("different binding accepted")
			}
		})
	}
}
