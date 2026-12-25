// Package frame encodes bounded packet transfers before encryption.
package frame

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"sync"
	"unicode/utf8"
)

var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return w
}}

const (
	Version    = 1
	ChunkSize  = 4096
	MaxPayload = 16 << 20
	Identity   = "identity"
	Gzip       = "gzip"
)

type Chunk struct {
	Request  string
	ID       string
	Index    int
	Total    int
	Encoding string
	RawSize  int
	Data     []byte
}

func (c Chunk) Valid() bool {
	return c.Request != "" && len(c.Request) <= 256 && len(c.ID) > 0 && len(c.ID) <= 256 && utf8.ValidString(c.ID) && utf8.ValidString(c.Request) && len(c.Data) > 0 && c.Total >= 1 && c.Total <= MaxPayload/ChunkSize && c.Index >= 0 && c.Index < c.Total && len(c.Data) <= ChunkSize && c.RawSize > 0 && c.RawSize <= MaxPayload && (c.Encoding == Identity || c.Encoding == Gzip)
}

// Compress before encryption; incompressible files keep their original bytes.
// BestSpeed avoids spending scarce mobile CPU on marginal size reductions.
func Encode(raw []byte) (data []byte, encoding string, err error) {
	if len(raw) == 0 || len(raw) > MaxPayload {
		return nil, "", errors.New("RPC payload must be between 1 byte and 16 MiB")
	}
	if len(raw) < 1024 {
		return raw, Identity, nil
	}
	var b bytes.Buffer
	w := gzipWriters.Get().(*gzip.Writer)
	w.Reset(&b)
	defer func() {
		w.Reset(io.Discard)
		gzipWriters.Put(w)
	}()
	if _, err = w.Write(raw); err != nil {
		return nil, "", err
	}
	if err = w.Close(); err != nil {
		return nil, "", err
	}
	if b.Len()*8 > len(raw)*7 {
		return raw, Identity, nil
	}
	return b.Bytes(), Gzip, nil
}
func Decode(data []byte, encoding string, rawSize int) ([]byte, error) {
	if rawSize < 1 || rawSize > MaxPayload || len(data) > MaxPayload {
		return nil, errors.New("RPC payload exceeds limit")
	}
	if encoding == Identity {
		if len(data) != rawSize {
			return nil, errors.New("RPC payload length mismatch")
		}
		return data, nil
	}
	if encoding != Gzip {
		return nil, errors.New("unknown RPC encoding")
	}
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, int64(rawSize)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) != rawSize {
		return nil, errors.New("RPC decompressed length mismatch")
	}
	return raw, nil
}
