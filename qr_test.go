package main

import (
	"bytes"
	"strings"
	"testing"
)

// The worked "HELLO WORLD" 1-M example from the QR specification tutorials: these data
// codewords give these ten error correction codewords.
func TestQRErrorCorrectionMatchesThePublishedExample(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	if got := qrRemainder(data, qrDivisor(len(want))); !bytes.Equal(got, want) {
		t.Fatalf("error correction = %v, want %v", got, want)
	}
}

func TestQRPicksTheSmallestVersion(t *testing.T) {
	for _, c := range []struct {
		n, version int
	}{{1, 1}, {14, 1}, {15, 2}, {26, 2}, {27, 3}, {62, 4}, {63, 5}, {213, 10}} {
		m, err := qrEncode(strings.Repeat("a", c.n))
		if err != nil {
			t.Fatalf("%d bytes: %v", c.n, err)
		}
		if got := (len(m) - 17) / 4; got != c.version {
			t.Errorf("%d bytes: version %d, want %d", c.n, got, c.version)
		}
	}
	if _, err := qrEncode(strings.Repeat("a", 214)); err == nil {
		t.Fatal("text longer than version 10 holds must be refused")
	}
}

// Reads every code back the way a scanner would and checks it says the same thing.
func TestQRReadsBack(t *testing.T) {
	for _, text := range []string{
		"http://192.168.1.23:8318/#t=Zm9vYmFyYmF6cXV4MTIzNDU2",
		"a",
		"http://10.0.0.7:8318/",
		strings.Repeat("0123456789abcdef", 10), // version 7: has version information
		strings.Repeat("x", 200),
	} {
		m, err := qrEncode(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := qrReadBack(t, m); got != text {
			t.Fatalf("read back %q, want %q", got, text)
		}
	}
}

func TestQRSVGIsSelfContained(t *testing.T) {
	svg, err := qrSVG("http://192.168.1.23:8318/")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(svg, "<svg") || strings.Contains(svg, "http://www.w3.org/1999/xlink") || strings.Contains(svg, "<image") {
		t.Fatalf("svg = %.120s", svg)
	}
}

// qrReadBack decodes a matrix written by qrEncode without using its drawing code for the
// data: it reads the format bits, removes the mask, walks the zigzag, splits the blocks,
// checks every block's error correction and parses the byte segment.
func qrReadBack(t *testing.T, m [][]bool) string {
	t.Helper()
	size := len(m)
	version := (size - 17) / 4
	at := func(x, y int) bool { return m[y][x] }

	// Format bits, first copy: (8,0..5), (8,7), (8,8), (7,8), (5..0,8).
	var bits int
	read := func(x, y, i int) {
		if at(x, y) {
			bits |= 1 << i
		}
	}
	for i := 0; i <= 5; i++ {
		read(8, i, i)
	}
	read(8, 7, 6)
	read(8, 8, 7)
	read(7, 8, 8)
	for i := 9; i < 15; i++ {
		read(14-i, 8, i)
	}
	// Second copy must agree.
	var second int
	for i := 0; i < 8; i++ {
		if at(size-1-i, 8) {
			second |= 1 << i
		}
	}
	for i := 8; i < 15; i++ {
		if at(8, size-15+i) {
			second |= 1 << i
		}
	}
	if bits != second {
		t.Fatalf("the two copies of the format bits differ: %015b vs %015b", bits, second)
	}
	format := bits ^ 0x5412
	data := format >> 10
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	if format&0x3FF != rem&0x3FF {
		t.Fatalf("format bits fail their check: %015b", format)
	}
	if data>>3 != 0 {
		t.Fatalf("error correction level bits %02b, want 00 (M)", data>>3)
	}
	mask := data & 7
	if !at(8, size-8) {
		t.Fatal("the dark module is missing")
	}

	// Which modules are function patterns, worked out here from the layout rules.
	fn := make([][]bool, size)
	for i := range fn {
		fn[i] = make([]bool, size)
	}
	mark := func(x0, y0, w, h int) {
		for y := y0; y < y0+h; y++ {
			for x := x0; x < x0+w; x++ {
				if x >= 0 && y >= 0 && x < size && y < size {
					fn[y][x] = true
				}
			}
		}
	}
	mark(0, 0, 9, 9)
	mark(size-8, 0, 8, 9)
	mark(0, size-8, 9, 8)
	mark(6, 0, 1, size)
	mark(0, 6, size, 1)
	if version >= 2 {
		pos := qrAlignmentPositions(version)
		last := len(pos) - 1
		for i, x := range pos {
			for j, y := range pos {
				if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
					continue
				}
				mark(x-2, y-2, 5, 5)
			}
		}
	}
	if version >= 7 {
		mark(size-11, 0, 3, 6)
		mark(0, size-11, 6, 3)
	}

	// Zigzag from the bottom right, two columns at a time, skipping the timing column.
	var stream []byte
	var cur byte
	n := 0
	up := true
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for v := 0; v < size; v++ {
			y := v
			if up {
				y = size - 1 - v
			}
			for j := 0; j < 2; j++ {
				x := right - j
				if fn[y][x] {
					continue
				}
				bit := at(x, y) != qrMaskBit(mask, x, y)
				cur <<= 1
				if bit {
					cur |= 1
				}
				n++
				if n == 8 {
					stream = append(stream, cur)
					cur, n = 0, 0
				}
			}
		}
		up = !up
	}

	total := qrRawCodewords(version)
	if len(stream) != total {
		t.Fatalf("read %d codewords, want %d", len(stream), total)
	}
	blocks := qrBlocksM[version]
	eccLen := qrECCPerBlockM[version]
	short := blocks - total%blocks
	shortLen := total/blocks - eccLen
	lens := make([]int, blocks)
	for i := range lens {
		lens[i] = shortLen
		if i >= short {
			lens[i]++
		}
	}
	split := make([][]byte, blocks)
	k := 0
	for i := 0; i < shortLen+1; i++ {
		for b := 0; b < blocks; b++ {
			if i < lens[b] {
				split[b] = append(split[b], stream[k])
				k++
			}
		}
	}
	var payload []byte
	div := qrDivisor(eccLen)
	for b := 0; b < blocks; b++ {
		payload = append(payload, split[b]...)
	}
	eccs := make([][]byte, blocks)
	for i := 0; i < eccLen; i++ {
		for b := 0; b < blocks; b++ {
			eccs[b] = append(eccs[b], stream[k])
			k++
		}
	}
	for b := 0; b < blocks; b++ {
		if !bytes.Equal(qrRemainder(split[b], div), eccs[b]) {
			t.Fatalf("block %d fails its error correction check", b)
		}
	}

	// Byte mode segment.
	br := bitReader{data: payload}
	if mode := br.read(4); mode != 4 {
		t.Fatalf("mode %04b, want 0100 (bytes)", mode)
	}
	count := br.read(8)
	if version >= 10 {
		count = count<<8 | br.read(8)
	}
	out := make([]byte, count)
	for i := range out {
		out[i] = byte(br.read(8))
	}
	return string(out)
}

type bitReader struct {
	data []byte
	pos  int
}

func (r *bitReader) read(n int) int {
	v := 0
	for i := 0; i < n; i++ {
		bit := (r.data[r.pos>>3] >> (7 - r.pos&7)) & 1
		v = v<<1 | int(bit)
		r.pos++
	}
	return v
}
