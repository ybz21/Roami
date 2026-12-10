//go:build !linux

package mcode

import "os"

func privateGroupDirectory(*os.Root, uint32) bool { return false }

func soleUserPrivateGroup(uint32) bool { return false }
