// Package okrcommands owns the context-bound OKR command paths.
package okrcommands

import (
	_ "embed"
	"encoding/json"
)

//go:embed commands.json
var definition []byte

func Paths() map[string][]string {
	var paths map[string][]string
	if err := json.Unmarshal(definition, &paths); err != nil {
		panic(err)
	}
	return paths
}
