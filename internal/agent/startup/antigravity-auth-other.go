//go:build !linux && !darwin

package agentstartup

import (
	"io"
	"os"
)

func openAntigravityAuthorization(string, io.Writer) (func(), error) {
	return nil, os.ErrInvalid
}

func WriteAntigravityAuthorization(string, Outcome, []byte) error {
	return os.ErrInvalid
}
