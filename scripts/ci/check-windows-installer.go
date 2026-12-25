//go:build ignore

// Validate an Inno Setup Windows installer and (when provided) its packaged
// binaries' PE machine architecture.
package main

import (
	"bytes"
	"debug/pe"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

func checkPE(path string, wantMachine uint16) error {
	f, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer f.Close()
	if wantMachine != 0 && f.Machine != wantMachine {
		return fmt.Errorf("%s: unexpected PE machine %#x, want %#x", path, f.Machine, wantMachine)
	}
	return nil
}

func checkInnoSetup(path string) error {
	if err := checkPE(path, 0); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(data) < 1<<20 {
		return fmt.Errorf("%s: installer unexpectedly small (%d bytes)", path, len(data))
	}
	hasMarker := bytes.Contains(data, []byte("Inno Setup Setup Data")) ||
		bytes.Contains(data, []byte("Inno Setup Messages")) ||
		bytes.Contains(data, []byte("rDlPtS"))
	if !hasMarker {
		return fmt.Errorf("%s: missing Inno Setup loader signature", path)
	}
	return nil
}

func checkBundle(dir string, machine uint16) error {
	for _, name := range []string{"ReignHub.exe", "ghostty-vt.dll"} {
		if err := checkPE(filepath.Join(dir, name), machine); err != nil {
			return err
		}
	}
	notices := filepath.Join(dir, "THIRD_PARTY_NOTICES.txt")
	info, err := os.Stat(notices)
	if err != nil {
		return err
	}
	if info.Size() == 0 || info.Size() > 2<<20 {
		return fmt.Errorf("%s: unexpected size %d bytes", notices, info.Size())
	}
	return nil
}

func main() {
	bundle := flag.String("bundle", "", "optional directory containing extracted/staged Windows binaries")
	flag.Parse()
	machines := map[string]uint16{
		"windows_x64":   pe.IMAGE_FILE_MACHINE_AMD64,
		"windows_arm64": pe.IMAGE_FILE_MACHINE_ARM64,
	}
	if flag.NArg() != 2 || machines[flag.Arg(0)] == 0 {
		log.Fatal("usage: check-windows-installer.go [-bundle DIR] <windows_x64|windows_arm64> <setup.exe>")
	}
	machine := machines[flag.Arg(0)]
	if err := checkInnoSetup(flag.Arg(1)); err != nil {
		log.Fatal(err)
	}
	if *bundle != "" {
		if err := checkBundle(*bundle, machine); err != nil {
			log.Fatal(err)
		}
	}
}
