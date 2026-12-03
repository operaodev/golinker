// Package protocol implements the KeyLinker wire format.
//
// It contains no transport code. Callers hand it plaintext or encrypted
// frames; everything here is deterministic and unit-testable.
package protocol

import (
	"crypto/rand"
	"fmt"
)

// Frame is a decoded plaintext protocol frame.
type Frame struct {
	Opcode  byte
	Len     byte
	Seq     byte
	Rand    byte
	Payload []byte
	Sum     byte
	SumOK   bool
}

var sbox = [256]byte{
	0, 121, 242, 139, 51, 74, 193, 184, 102, 31, 148, 237, 85, 44, 167, 222,
	204, 181, 62, 71, 255, 134, 13, 116, 170, 211, 88, 33, 153, 224, 107, 18,
	79, 54, 189, 196, 124, 5, 142, 247, 41, 80, 219, 162, 26, 99, 232, 145,
	131, 250, 113, 8, 176, 201, 66, 59, 229, 156, 23, 110, 214, 175, 36, 93,
	158, 231, 108, 21, 173, 212, 95, 38, 248, 129, 10, 115, 203, 178, 57, 64,
	82, 43, 160, 217, 97, 24, 147, 234, 52, 77, 198, 191, 7, 126, 245, 140,
	209, 168, 35, 90, 226, 155, 16, 105, 183, 206, 69, 60, 132, 253, 118, 15,
	29, 100, 239, 150, 46, 87, 220, 165, 123, 2, 137, 240, 72, 49, 186, 195,
	235, 146, 25, 96, 216, 161, 42, 83, 141, 244, 127, 6, 190, 199, 76, 53,
	39, 94, 213, 172, 20, 109, 230, 159, 65, 56, 179, 202, 114, 11, 128, 249,
	164, 221, 86, 47, 151, 238, 101, 28, 194, 187, 48, 73, 241, 136, 3, 122,
	104, 17, 154, 227, 91, 34, 169, 208, 14, 119, 252, 133, 61, 68, 207, 182,
	117, 12, 135, 254, 70, 63, 180, 205, 19, 106, 225, 152, 32, 89, 210, 171,
	185, 192, 75, 50, 138, 243, 120, 1, 223, 166, 45, 84, 236, 149, 30, 103,
	58, 67, 200, 177, 9, 112, 251, 130, 92, 37, 174, 215, 111, 22, 157, 228,
	246, 143, 4, 125, 197, 188, 55, 78, 144, 233, 98, 27, 163, 218, 81, 40,
}

var k4 = [15]byte{51, 99, 157, 121, 242, 219, 162, 26, 170, 33, 139, 232, 116, 211, 88}

var k5 = [40]byte{
	161, 82, 213, 163, 245, 137, 246, 143, 240, 157, 72, 147, 234, 52, 49, 186, 195, 77, 198, 235,
	73, 96, 216, 163, 218, 42, 83, 141, 244, 97, 24, 191, 174, 215, 111, 81, 228, 160, 217, 146,
}

// Checksum implements the folding S-box checksum from util/e.java k().
func Checksum(body []byte) byte {
	var v byte
	for _, b := range body {
		v = sbox[v^b]
	}
	return v
}

func tableAt(table []byte, i int) byte {
	if i < 0 || i >= len(table) {
		return 0
	}
	return table[i]
}

// Encrypt converts a plaintext frame to on-air bytes.
func Encrypt(input []byte) []byte {
	n := len(input)
	if n < 4 {
		panic(fmt.Sprintf("golinker/protocol: frame too short (%d bytes)", n))
	}
	out := make([]byte, n)
	b2, b3 := input[2], input[3]
	s := b2 + b3

	out[0] = input[0] ^ (s - 154)
	out[1] = input[1] ^ (s + 155)
	out[2] = (b2 - 173) ^ b3
	out[3] = (b3 + 191) ^ 219
	for i := 4; i+1 < n; i++ {
		out[i] = input[i] ^ (s - tableAt(k4[:], i-4))
	}
	out[n-1] = input[n-1]

	off := int(out[3]&2) * 10
	for i := 0; i < n; i++ {
		out[i] ^= tableAt(k5[:], off+i)
	}
	return out
}

// Decrypt converts on-air bytes back to a plaintext frame.
func Decrypt(input []byte) []byte {
	n := len(input)
	if n < 4 {
		panic(fmt.Sprintf("golinker/protocol: frame too short (%d bytes)", n))
	}
	out := make([]byte, n)

	off := 0
	if (input[3]^k5[3])&2 != 0 {
		off = 20
	}
	for i := 0; i < n; i++ {
		out[i] = input[i] ^ tableAt(k5[:], off+i)
	}

	b3 := (out[3] ^ 219) - 191
	out[3] = b3
	b2 := (out[2] ^ b3) + 173
	out[2] = b2
	s := b2 + b3
	out[1] ^= s + 155
	out[0] ^= s - 154
	for i := 4; i+1 < n; i++ {
		out[i] ^= s - tableAt(k4[:], i-4)
	}
	return out
}

// ParseFrame decodes and validates a plaintext frame.
func ParseFrame(plain []byte) (Frame, error) {
	if len(plain) < 5 {
		return Frame{}, fmt.Errorf("golinker/protocol: frame too short (%d bytes)", len(plain))
	}
	body := plain[:len(plain)-1]
	f := Frame{
		Opcode:  plain[0],
		Len:     plain[1],
		Seq:     plain[2],
		Rand:    plain[3],
		Payload: append([]byte(nil), plain[4:len(plain)-1]...),
		Sum:     plain[len(plain)-1],
	}
	f.SumOK = Checksum(body) == f.Sum
	return f, nil
}

// Decode decrypts and parses one notification frame.
func Decode(wire []byte) (Frame, error) {
	return ParseFrame(Decrypt(wire))
}

// Session builds frames exactly like the Android app's util/e.java.
type Session struct {
	seq     uint8
	seqTag  uint8
	packTag uint8
	Rand    func() byte
}

// NewSession creates a session with a cryptographic random source.
func NewSession() *Session {
	return &Session{Rand: randomByte, packTag: 8}
}

func randomByte() byte {
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return b[0]
}

// NextSeq mirrors util/e.java K().
func (s *Session) NextSeq() byte {
	s.seq++
	if s.seq%2 == 0 {
		return (s.seq % 128) + 128
	}
	return s.seq % 128
}

// nextTaggedSeq mirrors util/e.java I().
func (s *Session) nextTaggedSeq(tag uint8) byte {
	s.seq++
	return ((s.seq % 2) << 7) | ((tag & 0x0f) << 3) | (s.seq % 8)
}

// nextPackTag mirrors util/e.java p().
func (s *Session) nextPackTag() uint8 {
	if s.packTag == 0 {
		s.packTag = 8
	}
	s.packTag--
	return s.packTag % 8
}

func (s *Session) randByte() byte {
	if s.Rand == nil {
		return 0
	}
	return s.Rand()
}

func finish(body []byte) []byte {
	return append(body, Checksum(body))
}

// BuildSimple creates a normal request frame.
func (s *Session) BuildSimple(opcode byte, payload []byte) []byte {
	body := make([]byte, 0, 4+len(payload)+1)
	body = append(body, opcode, byte(len(payload)+5), s.NextSeq(), s.randByte())
	body = append(body, payload...)
	return finish(body)
}

// BuildBlock creates a frame using H()/I() block addressing.
func (s *Session) BuildBlock(opcode byte, payload []byte, block int) []byte {
	length := byte(0x80 | ((block & 3) << 5) | ((len(payload) + 5) & 0x1f))
	body := make([]byte, 0, 4+len(payload)+1)
	body = append(body, opcode, length, s.nextTaggedSeq(uint8((block>>2)&0x0f)), s.randByte())
	body = append(body, payload...)
	return finish(body)
}

// BuildPacked creates a frame using p()/r() packed length and tagged sequence.
func (s *Session) BuildPacked(opcode byte, payload []byte, lengthTag, seqTag uint8) []byte {
	// util/e.java p()/r() encode three tag bits followed by the five-bit
	// length. Unlike block frames, packed frames do not force bit 7.
	length := ((lengthTag & 7) << 5) | byte((len(payload)+5)&0x1f)
	body := make([]byte, 0, 4+len(payload)+1)
	body = append(body, opcode, length, s.nextTaggedSeq(seqTag), s.randByte())
	body = append(body, payload...)
	return finish(body)
}

// BuildPackedAuto creates a frame using the app's cycling length tag and an
// explicit sequence tag. This is what l0()/n0() do.
func (s *Session) BuildPackedAuto(opcode byte, payload []byte, seqTag uint8) []byte {
	return s.BuildPacked(opcode, payload, s.nextPackTag(), seqTag)
}

// EncodeSimple encrypts a simple frame.
func (s *Session) EncodeSimple(opcode byte, payload []byte) []byte {
	return Encrypt(s.BuildSimple(opcode, payload))
}

// EncodeBlock encrypts a block-addressed frame.
func (s *Session) EncodeBlock(opcode byte, payload []byte, block int) []byte {
	return Encrypt(s.BuildBlock(opcode, payload, block))
}

// EncodePackedAuto encrypts a frame with the app's packed length tag.
func (s *Session) EncodePackedAuto(opcode byte, payload []byte, seqTag uint8) []byte {
	return Encrypt(s.BuildPackedAuto(opcode, payload, seqTag))
}
