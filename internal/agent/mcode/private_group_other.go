//go:build !linux

package mcode

import "os"

func privateGroupDirectory(*os.Root, uint32) bool { return false }

func privateParentDirectory(*os.Root, os.FileInfo) bool { return false }

func directoryHasNoPOSIXACL(*os.Root) bool { return true }

func fileHasNoPOSIXACL(*os.File) bool { return true }

func soleUserPrivateGroup(uint32) bool { return false }
