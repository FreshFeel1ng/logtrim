//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	hkeyCurrentUser = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyQueryValue    = 0x0001
	keyWow64_64      = 0x0100
	keyWow64_32      = 0x0200
	keyWow6432Key    = 0x0004
	keyRead          = 0x00020019
	regSZ            = 1
	regExpandSZ      = 2
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW   = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueEx = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey     = advapi32.NewProc("RegCloseKey")
)

func openRegistryKey(parent uintptr, subkey string) (uintptr, bool) {
	sub, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return 0, false
	}
	for _, access := range []uint32{keyRead | keyWow64_64, keyRead | keyWow6432Key, keyRead} {
		var h uintptr
		r, _, _ := procRegOpenKeyExW.Call(parent, uintptr(unsafe.Pointer(sub)), 0, uintptr(access), uintptr(unsafe.Pointer(&h)))
		if r == 0 && h != 0 {
			return h, true
		}
	}
	return 0, false
}

func queryRegistryString(h uintptr, name string) string {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var typ uint32
	var size uint32
	r, _, _ := procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	if r != 0 || size == 0 || (typ != regSZ && typ != regExpandSZ) {
		return ""
	}
	buf := make([]uint16, size/2+1)
	r, _, _ = procRegQueryValueEx.Call(h, uintptr(unsafe.Pointer(n)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return ""
	}
	s := syscall.UTF16ToString(buf)
	if typ == regExpandSZ {
		s = os.ExpandEnv(s)
	}
	return strings.TrimRight(s, "\x00")
}

// registryNotepadCandidates reads the install directory Notepad++'s own
// installer records, from both the 64-bit and WOW6432Node views.
func registryNotepadCandidates() []string {
	var out []string
	for _, root := range []uintptr{hkeyLocalMachine, hkeyCurrentUser} {
		if h, ok := openRegistryKey(root, `SOFTWARE\Notepad++`); ok {
			if v := queryRegistryString(h, ""); v != "" {
				out = append(out, v)
			}
			procRegCloseKey.Call(h)
		}
		if h, ok := openRegistryKey(root, `SOFTWARE\WOW6432Node\Notepad++`); ok {
			if v := queryRegistryString(h, ""); v != "" {
				out = append(out, v)
			}
			procRegCloseKey.Call(h)
		}
		if h, ok := openRegistryKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\notepad++.exe`); ok {
			if v := queryRegistryString(h, ""); v != "" {
				out = append(out, filepath.Dir(v))
			}
			procRegCloseKey.Call(h)
		}
	}
	return out
}

// BrowseFile / BrowseFolder are assigned by the GUI layer (mygo dialog).

// utf16Ptr is kept for callers that need a raw pointer.
func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

var _ = utf16.Encode
