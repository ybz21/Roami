package cron

import (
	"strings"
	"testing"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func TestLegacyCommandsForwardToHost(t *testing.T) {
	plugin := Activate(nil)
	for _, command := range Manifest().Contributes.Commands {
		name := strings.TrimPrefix(command.ID, "cron.")
		handler := plugin.Commands[name]
		if handler == nil {
			t.Fatalf("missing command %s", name)
		}
		if name == "serve" {
			continue
		}
		_, err := handler(&sdk.Ctx{}, nil)
		if err == nil || !strings.Contains(err.Error(), "no host connection") {
			t.Fatalf("%s: expected host call, got %v", name, err)
		}
	}
}
