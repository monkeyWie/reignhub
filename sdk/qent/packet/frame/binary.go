package frame

import (
	"encoding/binary"
	"errors"
)

// Fixed header followed by UTF-8 request ID, transfer ID, then raw bytes.
// Lengths are network byte order. The enclosing AEAD supplies record length.
const header = 13

var errChunk = errors.New("qent: invalid chunk")

func (c Chunk) MarshalBinary() ([]byte, error) {
	if !c.Valid() {
		return nil, errChunk
	}
	b := make([]byte, header, header+len(c.Request)+len(c.ID)+len(c.Data))
	if c.Encoding == Gzip {
		b[0] = 1
	}
	binary.BigEndian.PutUint16(b[1:], uint16(c.Index))
	binary.BigEndian.PutUint16(b[3:], uint16(c.Total))
	binary.BigEndian.PutUint32(b[5:], uint32(c.RawSize))
	binary.BigEndian.PutUint16(b[9:], uint16(len(c.Request)))
	binary.BigEndian.PutUint16(b[11:], uint16(len(c.ID)))
	b = append(b, c.Request...)
	b = append(b, c.ID...)
	return append(b, c.Data...), nil
}

func (c *Chunk) UnmarshalBinary(b []byte) error {
	if len(b) < header || len(b) > header+512+ChunkSize || b[0] > 1 {
		return errChunk
	}
	i := header + int(binary.BigEndian.Uint16(b[9:]))
	j := i + int(binary.BigEndian.Uint16(b[11:]))
	if j >= len(b) {
		return errChunk
	}
	v := Chunk{Index: int(binary.BigEndian.Uint16(b[1:])), Total: int(binary.BigEndian.Uint16(b[3:])), RawSize: int(binary.BigEndian.Uint32(b[5:])), Encoding: Identity, Request: string(b[header:i]), ID: string(b[i:j]), Data: b[j:]}
	if b[0] == 1 {
		v.Encoding = Gzip
	}
	if !v.Valid() {
		return errChunk
	}
	*c = v
	return nil
}
