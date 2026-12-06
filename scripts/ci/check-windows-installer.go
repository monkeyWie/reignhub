//go:build ignore

// Run from the client module so the verifier uses the packaged NSGo version.
package main

import (
	"bytes"
	"debug/pe"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/nsgo-dev/nsgo/cmd/nsgo/windowsinstaller"
)

func check(path string, machine uint16) error {
	setup, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer setup.Close()
	if setup.Machine != machine {
		return fmt.Errorf("unexpected setup architecture %#x", setup.Machine)
	}
	payload, file, err := windowsinstaller.OpenPayload(path)
	if err != nil {
		return err
	}
	defer file.Close()
	for _, name := range []string{"ReignHub.exe", "Uninstall.exe"} {
		entry, err := payload.Open(name)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(entry)
		entry.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		image, err := pe.NewFile(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if image.Machine != machine {
			return fmt.Errorf("%s: unexpected architecture %#x", name, image.Machine)
		}
	}
	return nil
}

func main() {
	machine := map[string]uint16{"windows_x64": pe.IMAGE_FILE_MACHINE_AMD64, "windows_arm64": pe.IMAGE_FILE_MACHINE_ARM64}
	if len(os.Args) != 3 || machine[os.Args[1]] == 0 {
		log.Fatal("expected a Windows target and installer path")
	}
	if err := check(os.Args[2], machine[os.Args[1]]); err != nil {
		log.Fatal(err)
	}
}
