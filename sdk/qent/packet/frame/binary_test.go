package frame

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestBrowserFixture(t *testing.T) {
	c := Chunk{Request: "请求", ID: "id", Encoding: Identity, RawSize: 3, Total: 1, Data: []byte{0, 128, 255}}
	raw, err := c.MarshalBinary()
	if err != nil || hex.EncodeToString(raw) != "00000000010000000300060002e8afb7e6b18269640080ff" {
		t.Fatal("wire mismatch", err)
	}
	var got Chunk
	if err := got.UnmarshalBinary(raw); err != nil || got.Request != c.Request || got.ID != c.ID || !bytes.Equal(got.Data, c.Data) {
		t.Fatal("decode", err)
	}
	for _, b := range [][]byte{raw[:12], raw[:len(raw)-3], []byte(`{"id":"old","r":"request"}`), append(raw, make([]byte, ChunkSize)...)} {
		if got.UnmarshalBinary(b) == nil {
			t.Fatal("accepted invalid chunk")
		}
	}
	for _, i := range []int{0, 1, 3, 5, 9, 11, 13} {
		b := bytes.Clone(raw)
		b[i] = 255
		if got.UnmarshalBinary(b) == nil {
			t.Fatalf("accepted corrupt field %d", i)
		}
	}
}

func BenchmarkFrame(b *testing.B) {
	c := Chunk{Request: "request", ID: "0123456789abcdef0123456789abcdef", Encoding: Identity, RawSize: 4096, Total: 1, Data: make([]byte, 4096)}
	var recv Chunk
	b.ReportAllocs()
	b.SetBytes(4096)
	for b.Loop() {
		raw, err := c.MarshalBinary()
		if err != nil || recv.UnmarshalBinary(raw) != nil {
			b.Fatal("roundtrip failed")
		}
	}
}
