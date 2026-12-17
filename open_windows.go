//go:build windows

package main

import "os/exec"

// openWithSystem hands the file to Windows ShellExecute with the "open" verb,
// i.e. whatever program is associated with its extension.
func openWithSystem(absPath string) error {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", absPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
