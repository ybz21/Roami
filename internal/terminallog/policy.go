package terminallog

import (
	"fmt"
	"math"
)

const DefaultMaxBytes int64 = 10 << 20

type Policy struct {
	RetentionDays int   `yaml:"terminal_log_retention_days"`
	MaxFileMiB    int64 `yaml:"terminal_log_max_file_mib"`
}

func DefaultPolicy() Policy {
	return Policy{RetentionDays: 3, MaxFileMiB: DefaultMaxBytes >> 20}
}

func (p Policy) Validate() error {
	if p.RetentionDays < 0 || p.RetentionDays > 36500 {
		return fmt.Errorf("storage.terminal_log_retention_days must be between 0 and 36500")
	}
	if p.MaxFileMiB < 1 || p.MaxFileMiB > math.MaxInt64>>20 {
		return fmt.Errorf("storage.terminal_log_max_file_mib must be a positive size in MiB")
	}
	return nil
}

func (p Policy) MaxBytes() int64 { return p.MaxFileMiB << 20 }
