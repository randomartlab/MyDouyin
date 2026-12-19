package media

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestH5EUnmaskSliceRestoresMiddleBlock(t *testing.T) {
	// The middle block of a CCTV-1 P slice as the official module returned it,
	// and the same bytes in the source RBSP (live capture, 2026-12-16).
	masked, _ := hex.DecodeString("bbd5abea053709ca891e840e7f79be01")
	source, _ := hex.DecodeString("5c34a6ba2d091d35da3946f4c30ea390")
	dec := append(bytes.Repeat([]byte{0x11}, 16), masked...)
	got := h5eUnmaskSlice(dec)
	want := append(bytes.Repeat([]byte{0x11}, 16), source...)
	if !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
}

func TestH5EUnmaskSliceEscapesOnlyStartCodes(t *testing.T) {
	// The module output keeps its own 00 00 03; a start code inside the NAL
	// must still be escaped for the TS.
	dec := append([]byte{0x41, 0x00, 0x00, 0x03, 0x05, 0x00, 0x00, 0x01}, bytes.Repeat([]byte{0x11}, 40)...)
	got := h5eUnmaskSlice(dec)
	want := []byte{0x41, 0x00, 0x00, 0x03, 0x05, 0x00, 0x00, 0x03, 0x01}
	if !bytes.HasPrefix(got, want) {
		t.Fatalf("got %x want prefix %x", got[:10], want)
	}
}

func TestH5ENormalizeSPSReservedBits(t *testing.T) {
	in := []byte{0x67, 0x64, 0x02, 0x28, 0xac}
	got := h5eNormalizeSPS(in)
	want := []byte{0x67, 0x64, 0x00, 0x28, 0xac}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	if in[2] != 0x02 {
		t.Fatalf("normalize mutated its input")
	}
}
