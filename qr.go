package main

import (
	"errors"
	"fmt"
	"strings"
)

// A small QR code encoder for the phone link on the status page, so the page needs no outside
// library or service. It writes byte-mode codes at error correction level M (about 15% of the
// code can be damaged) in versions 1 to 10, which hold up to 213 bytes; the phone link is
// about 60. The structure follows the QR specification (ISO/IEC 18004).

const qrMaxVersion = 10

// Per version (index 1..10), level M: error correction codewords per block, and blocks.
var (
	qrECCPerBlockM = [qrMaxVersion + 1]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26}
	qrBlocksM      = [qrMaxVersion + 1]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5}
)

// qrEncode returns the dark (true) and light modules of a QR code for text, without the quiet
// zone around it.
func qrEncode(text string) ([][]bool, error) {
	data := []byte(text)
	version := 0
	for v := 1; v <= qrMaxVersion; v++ {
		if 4+qrCountBits(v)+8*len(data) <= 8*qrDataCodewords(v) {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, errors.New("text too long for a QR code")
	}

	// Mode, count, bytes, terminator, then pad bytes up to the capacity.
	var bits qrBits
	bits.put(4, 4)
	bits.put(len(data), qrCountBits(version))
	for _, b := range data {
		bits.put(int(b), 8)
	}
	capacity := 8 * qrDataCodewords(version)
	bits.put(0, min(4, capacity-len(bits)))
	bits.put(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capacity; pad ^= 0xEC ^ 0x11 {
		bits.put(pad, 8)
	}
	codewords := qrInterleave(version, bits.bytes())

	q := newQRMatrix(version)
	q.drawFunctionPatterns()
	q.drawCodewords(codewords)
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		q.applyMask(mask)
		q.drawFormat(mask)
		if p := q.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		q.applyMask(mask) // masking twice undoes it
	}
	q.applyMask(best)
	q.drawFormat(best)
	return q.modules, nil
}

// qrSVG draws the code as an inline SVG, dark on white with the four-module quiet zone scanners
// need. It stays dark on white in the dark theme too, since many scanners cannot read it inverted.
func qrSVG(text string) (string, error) {
	m, err := qrEncode(text)
	if err != nil {
		return "", err
	}
	size := len(m) + 8
	var path strings.Builder
	for y, row := range m {
		for x := 0; x < len(row); x++ {
			if !row[x] {
				continue
			}
			run := 1
			for x+run < len(row) && row[x+run] {
				run++
			}
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", x+4, y+4, run, run)
			x += run - 1
		}
	}
	return fmt.Sprintf(`<svg class="qr" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="QR code for the phone link"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="%s"/></svg>`,
		size, size, size, size, path.String()), nil
}

func qrCountBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

// qrRawCodewords is how many codewords fit in a version once the function patterns are drawn.
func qrRawCodewords(version int) int {
	n := (16*version+128)*version + 64
	if version >= 2 {
		align := version/7 + 2
		n -= (25*align-10)*align - 55
		if version >= 7 {
			n -= 36
		}
	}
	return n / 8
}

func qrDataCodewords(version int) int {
	return qrRawCodewords(version) - qrECCPerBlockM[version]*qrBlocksM[version]
}

// qrInterleave splits the data into blocks, adds each block's error correction, and
// interleaves them in the order the code stores them.
func qrInterleave(version int, data []byte) []byte {
	blocks, eccLen := qrBlocksM[version], qrECCPerBlockM[version]
	raw := qrRawCodewords(version)
	short := blocks - raw%blocks
	shortLen := raw/blocks - eccLen
	div := qrDivisor(eccLen)
	dataBlocks := make([][]byte, blocks)
	eccBlocks := make([][]byte, blocks)
	k := 0
	for i := 0; i < blocks; i++ {
		n := shortLen
		if i >= short {
			n++
		}
		dataBlocks[i] = data[k : k+n]
		eccBlocks[i] = qrRemainder(dataBlocks[i], div)
		k += n
	}
	out := make([]byte, 0, raw)
	for i := 0; i <= shortLen; i++ {
		for _, b := range dataBlocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < eccLen; i++ {
		for _, e := range eccBlocks {
			out = append(out, e[i])
		}
	}
	return out
}

// qrMul multiplies in GF(2^8) with the QR polynomial 0x11D.
func qrMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}

// qrDivisor is the Reed-Solomon generator polynomial of the given degree, highest term first
// with its leading 1 left out.
func qrDivisor(degree int) []byte {
	out := make([]byte, degree)
	out[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range out {
			out[j] = qrMul(out[j], root)
			if j+1 < len(out) {
				out[j] ^= out[j+1]
			}
		}
		root = qrMul(root, 2)
	}
	return out
}

// qrRemainder is the error correction for data: the remainder of its division by the divisor.
func qrRemainder(data, divisor []byte) []byte {
	out := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ out[0]
		copy(out, out[1:])
		out[len(out)-1] = 0
		for i, d := range divisor {
			out[i] ^= qrMul(d, factor)
		}
	}
	return out
}

type qrBits []bool

func (b *qrBits) put(value, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, (value>>i)&1 == 1)
	}
}

func (b qrBits) bytes() []byte {
	out := make([]byte, len(b)/8)
	for i, bit := range b {
		if bit {
			out[i/8] |= 1 << (7 - i%8)
		}
	}
	return out
}

type qrMatrix struct {
	version  int
	size     int
	modules  [][]bool
	function [][]bool
}

func newQRMatrix(version int) *qrMatrix {
	size := 4*version + 17
	q := &qrMatrix{version: version, size: size, modules: make([][]bool, size), function: make([][]bool, size)}
	for i := 0; i < size; i++ {
		q.modules[i] = make([]bool, size)
		q.function[i] = make([]bool, size)
	}
	return q
}

func (q *qrMatrix) setFunction(x, y int, dark bool) {
	q.modules[y][x] = dark
	q.function[y][x] = true
}

// qrAlignmentPositions lists the centre coordinates of a version's alignment patterns.
func qrAlignmentPositions(version int) []int {
	if version == 1 {
		return nil
	}
	n := version/7 + 2
	step := (version*8 + n*3 + 5) / (n*4 - 4) * 2
	out := make([]int, n)
	out[0] = 6
	for i, pos := n-1, 4*version+17-7; i >= 1; i, pos = i-1, pos-step {
		out[i] = pos
	}
	return out
}

func (q *qrMatrix) drawFunctionPatterns() {
	for i := 0; i < q.size; i++ {
		q.setFunction(6, i, i%2 == 0)
		q.setFunction(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {q.size - 4, 3}, {3, q.size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := c[0]+dx, c[1]+dy
				if x < 0 || y < 0 || x >= q.size || y >= q.size {
					continue
				}
				d := max(abs(dx), abs(dy))
				q.setFunction(x, y, d != 2 && d != 4)
			}
		}
	}
	pos := qrAlignmentPositions(q.version)
	last := len(pos) - 1
	for i, x := range pos {
		for j, y := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					q.setFunction(x+dx, y+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	q.drawFormat(0) // reserves the format areas; redrawn once the mask is chosen
	if q.version >= 7 {
		rem := q.version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := q.version<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := q.size-11+i%3, i/3
			q.setFunction(a, b, dark)
			q.setFunction(b, a, dark)
		}
	}
}

// drawFormat writes the error correction level (M) and mask, twice, plus the dark module.
func (q *qrMatrix) drawFormat(mask int) {
	data := 0<<3 | mask // level M is 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	for i := 0; i <= 5; i++ {
		q.setFunction(8, i, bit(i))
	}
	q.setFunction(8, 7, bit(6))
	q.setFunction(8, 8, bit(7))
	q.setFunction(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		q.setFunction(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		q.setFunction(q.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		q.setFunction(8, q.size-15+i, bit(i))
	}
	q.setFunction(8, q.size-8, true)
}

// drawCodewords fills the data area in the zigzag order, upwards and downwards in two-module
// columns from the bottom right, skipping the vertical timing pattern.
func (q *qrMatrix) drawCodewords(data []byte) {
	i := 0
	for right := q.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		up := (right+1)&2 == 0
		for v := 0; v < q.size; v++ {
			y := v
			if up {
				y = q.size - 1 - v
			}
			for j := 0; j < 2; j++ {
				x := right - j
				if q.function[y][x] || i >= len(data)*8 {
					continue
				}
				q.modules[y][x] = (data[i>>3]>>(7-i&7))&1 == 1
				i++
			}
		}
	}
}

func qrMaskBit(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	default:
		return ((x+y)%2+x*y%3)%2 == 0
	}
}

func (q *qrMatrix) applyMask(mask int) {
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if !q.function[y][x] && qrMaskBit(mask, x, y) {
				q.modules[y][x] = !q.modules[y][x]
			}
		}
	}
}

// penalty scores a masked code by the specification's four rules; the lowest score reads best.
func (q *qrMatrix) penalty() int {
	n := q.size
	at := func(x, y int, transpose bool) bool {
		if transpose {
			return q.modules[x][y]
		}
		return q.modules[y][x]
	}
	score := 0
	finder := []bool{true, false, true, true, true, false, true}
	for _, transpose := range []bool{false, true} {
		for y := 0; y < n; y++ {
			// Rule 1: runs of five or more of the same colour.
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, transpose) == at(x-1, y, transpose) {
					run++
					continue
				}
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
			// Rule 3: a finder-like 1:1:3:1:1 pattern with four light modules on either side.
			for x := 0; x+7 <= n; x++ {
				match := true
				for k, want := range finder {
					if at(x+k, y, transpose) != want {
						match = false
						break
					}
				}
				if !match {
					continue
				}
				light := func(from, to int) bool {
					for i := from; i < to; i++ {
						if i >= 0 && i < n && at(i, y, transpose) {
							return false
						}
					}
					return true
				}
				if light(x-4, x) || light(x+7, x+11) {
					score += 40
				}
			}
		}
	}
	// Rule 2: 2x2 blocks of one colour.
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if q.modules[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := q.modules[y][x]
				if q.modules[y][x+1] == c && q.modules[y+1][x] == c && q.modules[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	// Rule 4: how far the share of dark modules is from half, in 5% steps.
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	return score + k*10
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
