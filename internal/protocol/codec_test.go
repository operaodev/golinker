package protocol

import (
	"bytes"
	"testing"
)

func TestChecksumVector(t *testing.T) {
	if got := Checksum([]byte{0x91, 0x05, 0x01, 0xd8}); got != 0x74 {
		t.Fatalf("checksum = 0x%02x, want 0x74", got)
	}
}

func TestDeterministicSimpleFrame(t *testing.T) {
	s := NewSession()
	s.Rand = func() byte { return 216 }
	got := s.BuildSimple(0x91, nil)
	want := []byte{0x91, 0x05, 0x01, 0xd8, 0x74}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildSimple = % x, want % x", got, want)
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	s := NewSession()
	for i := 0; i < 2000; i++ {
		payload := make([]byte, i%60)
		for j := range payload {
			payload[j] = byte(i*7 + j*13)
		}
		plain := s.BuildSimple(byte(0x90+i%16), payload)
		wire := Encrypt(plain)
		if back := Decrypt(wire); !bytes.Equal(back, plain) {
			t.Fatalf("round-trip mismatch\nplain % x\nback  % x", plain, back)
		}
		f, err := ParseFrame(Decrypt(wire))
		if err != nil {
			t.Fatal(err)
		}
		if !f.SumOK || f.Opcode != plain[0] || !bytes.Equal(f.Payload, payload) {
			t.Fatalf("bad parsed frame: %+v", f)
		}
	}
}

func TestSequenceAlternatesHighBit(t *testing.T) {
	s := NewSession()
	want := []byte{1, 130, 3, 132, 5, 134}
	for i, w := range want {
		if got := s.NextSeq(); got != w {
			t.Fatalf("seq[%d] = %d, want %d", i, got, w)
		}
	}
}

func TestBlockFrame(t *testing.T) {
	s := NewSession()
	s.Rand = func() byte { return 2 }
	f := s.BuildBlock(0x18, []byte{0xaa, 0xbb}, 5)
	if f[1] != 0x80|(1<<5)|7 {
		t.Fatalf("len = 0x%02x", f[1])
	}
	if (f[2]>>3)&0xf != 1 || f[2]%8 != 1 {
		t.Fatalf("seq = 0x%02x", f[2])
	}
	if got := Checksum(f[:len(f)-1]); got != f[len(f)-1] {
		t.Fatalf("checksum = 0x%02x, want 0x%02x", f[len(f)-1], got)
	}
}

func TestPackedFrame(t *testing.T) {
	s := NewSession()
	s.Rand = func() byte { return 3 }
	f := s.BuildPacked(0x31, []byte{1, 2, 3}, 7, 9)
	if f[1] != (7<<5)|8 {
		t.Fatalf("len = 0x%02x", f[1])
	}
	if (f[2]>>3)&0xf != 9 {
		t.Fatalf("seq = 0x%02x", f[2])
	}
}
