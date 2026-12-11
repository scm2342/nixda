// Package nixwire reads and writes the wire format of Nix (the serialisation of libutil): unsigned 64-bit integers in
// little endian, and strings with a length and a padding to 8 bytes. The build hook protocol uses it
// (plans/spikes/s4-build-hook.md).
package nixwire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// MaxString is the maximum length of a string that Reader accepts (protection against a corrupt stream).
const MaxString = 64 << 20

// MaxList is the maximum number of elements of a list that Reader accepts.
const MaxList = 1 << 20

// ErrTooLarge is returned for a string or a list above the limits.
var ErrTooLarge = errors.New("nixwire: value too large")

// Reader reads values. Each read is from the underlying reader; wrap it in a bufio.Reader for speed.
type Reader struct {
	r io.Reader
}

// NewReader returns a Reader.
func NewReader(r io.Reader) *Reader { return &Reader{r: r} }

// Uint64 reads one integer.
func (r *Reader) Uint64() (uint64, error) {
	var b [8]byte
	if _, err := io.ReadFull(r.r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

// String reads one string.
func (r *Reader) String() (string, error) {
	n, err := r.Uint64()
	if err != nil {
		return "", err
	}
	if n > MaxString {
		return "", fmt.Errorf("%w: string of %d bytes", ErrTooLarge, n)
	}
	b := make([]byte, (n+7)/8*8)
	if _, err := io.ReadFull(r.r, b); err != nil {
		return "", noEOF(err)
	}
	for _, c := range b[n:] {
		if c != 0 {
			return "", errors.New("nixwire: padding is not zero")
		}
	}
	return string(b[:n]), nil
}

// Strings reads a list of strings.
func (r *Reader) Strings() ([]string, error) {
	n, err := r.Uint64()
	if err != nil {
		return nil, err
	}
	if n > MaxList {
		return nil, fmt.Errorf("%w: list of %d elements", ErrTooLarge, n)
	}
	s := make([]string, 0, n)
	for range n {
		v, err := r.String()
		if err != nil {
			return nil, noEOF(err)
		}
		s = append(s, v)
	}
	return s, nil
}

func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Buffer collects values for a write.
type Buffer struct {
	B []byte
}

// Uint64 appends one integer.
func (b *Buffer) Uint64(v uint64) { b.B = binary.LittleEndian.AppendUint64(b.B, v) }

// String appends one string.
func (b *Buffer) String(s string) {
	b.Uint64(uint64(len(s)))
	b.B = append(b.B, s...)
	for len(b.B)%8 != 0 {
		b.B = append(b.B, 0)
	}
}

// Strings appends a list of strings.
func (b *Buffer) Strings(s []string) {
	b.Uint64(uint64(len(s)))
	for _, v := range s {
		b.String(v)
	}
}
