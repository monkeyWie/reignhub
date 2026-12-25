//go:build !js

package hubui

import "os"

type downloadTemp struct{ *os.File }

func newDownloadTemp(dir string) (*downloadTemp, error) {
	f, err := os.CreateTemp(dir, "rh-download-*")
	if err != nil {
		return nil, err
	}
	return &downloadTemp{f}, nil
}

func (f *downloadTemp) close() error { return f.Close() }

func (f *downloadTemp) remove() {
	f.Close()
	os.Remove(f.Name())
}
