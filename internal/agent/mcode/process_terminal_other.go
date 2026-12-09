//go:build !linux

package mcode

func InteractiveProcess(int) bool { return false }
