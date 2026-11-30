package token

import (
	"encoding/binary"
	"hash/crc32"
)

// A frame wraps a token for bit-level carriers (pixels, zero-width text):
// a 2-byte magic, the token, and a CRC-32 of the token. The CRC lets
// extractors discard noise cheaply before attempting decryption.
const FrameSize = 2 + Size + 4

var frameMagic = [2]byte{'F', 'L'}

// Frame wraps tok into a FrameSize-byte frame.
func Frame(tok []byte) []byte {
	f := make([]byte, 0, FrameSize)
	f = append(f, frameMagic[:]...)
	f = append(f, tok...)
	f = binary.BigEndian.AppendUint32(f, crc32.ChecksumIEEE(tok))
	return f
}

// ParseFrame returns the token inside f, or false if f is not an intact frame.
func ParseFrame(f []byte) ([]byte, bool) {
	if len(f) != FrameSize || f[0] != frameMagic[0] || f[1] != frameMagic[1] {
		return nil, false
	}
	tok := f[2 : 2+Size]
	if binary.BigEndian.Uint32(f[2+Size:]) != crc32.ChecksumIEEE(tok) {
		return nil, false
	}
	return append([]byte(nil), tok...), true
}
