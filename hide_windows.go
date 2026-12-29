//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

const adbName = "adb.exe"

// family: اسم حزمة متجر مايكروسوفت إذا كان البرنامج مثبتًا منه، وإلا نص فارغ.
var testFamily string // للاختبار فقط، عبر ldflags

func family() string {
	if testFamily != "" {
		return testFamily
	}
	p := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentPackageFamilyName")
	if p.Find() != nil {
		return ""
	}
	n := uint32(256)
	b := make([]uint16, n)
	if r, _, _ := p.Call(uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&b[0]))); r != 0 {
		return ""
	}
	return syscall.UTF16ToString(b)
}

func fromStore() bool { return family() != "" }

// packagedDir مجلد البيانات الحقيقي لنسخة المتجر. نكتبه صراحة حتى يجد adb.exe نفس المسار.
func packagedDir() string {
	f := family()
	l := os.Getenv("LOCALAPPDATA")
	if f == "" || l == "" {
		return ""
	}
	return filepath.Join(l, "Packages", f, "LocalCache", "MonjaroTool")
}
