//go:build !linux

package process

import (
	"fmt"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func SignalTools(_ record.SessionBinding, captured map[int]string) error {
	if len(captured) != 0 {
		return fmt.Errorf("SESSION_TOOL_INTERRUPT_UNKNOWN")
	}
	return nil
}
