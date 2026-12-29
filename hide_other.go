//go:build !windows

package main

import "os/exec"

func hideWindow(c *exec.Cmd) {}

const adbName = "adb"

func packagedDir() string { return "" }
func fromStore() bool     { return false }
