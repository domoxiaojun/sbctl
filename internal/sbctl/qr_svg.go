package sbctl

import (
	"fmt"
	"strings"
)

// Pure-Go ISO/IEC 18004 QR Code encoder (Byte mode, Error Correction Level L, Versions 1..12)
// producing crisp, zero-dependency SVG output for the self-service subscription portal.

type qrVersionSpec struct {
	version    int
	totalCW    int
	dataCW     int
	ecPerBlock int
	g1Blocks   int
	g1DataCW   int
	g2Blocks   int
	g2DataCW   int
	alignPos   []int
}

var qrVersionsL = []qrVersionSpec{
	{1, 26, 19, 7, 1, 19, 0, 0, nil},
	{2, 44, 34, 10, 1, 34, 0, 0, []int{6, 18}},
	{3, 70, 55, 15, 1, 55, 0, 0, []int{6, 22}},
	{4, 100, 80, 20, 1, 80, 0, 0, []int{6, 26}},
	{5, 134, 108, 26, 1, 108, 0, 0, []int{6, 30}},
	{6, 172, 136, 18, 2, 68, 0, 0, []int{6, 34}},
	{7, 196, 156, 20, 2, 78, 0, 0, []int{6, 22, 38}},
	{8, 242, 194, 24, 2, 97, 0, 0, []int{6, 24, 42}},
	{9, 292, 232, 30, 2, 116, 0, 0, []int{6, 26, 46}},
	{10, 346, 274, 18, 2, 68, 2, 69, []int{6, 28, 50}},
	{11, 404, 324, 20, 4, 81, 0, 0, []int{6, 30, 54}},
	{12, 466, 370, 24, 2, 92, 2, 93, []int{6, 32, 58}},
}

func gfMul(x, y byte) byte {
	var z byte
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x1d)
		z ^= ((y >> i) & 1) * x
	}
	return z
}

func rsGeneratorPoly(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			res[j] = gfMul(res[j], root)
			if j+1 < degree {
				res[j] ^= res[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return res
}

func rsRemainder(data []byte, divisor []byte) []byte {
	rem := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[len(rem)-1] = 0
		for i, coef := range divisor {
			rem[i] ^= gfMul(coef, factor)
		}
	}
	return rem
}

type qrBitBuf struct {
	bits []byte
}

func (b *qrBitBuf) appendBits(val uint32, length int) {
	for i := length - 1; i >= 0; i-- {
		b.bits = append(b.bits, byte((val>>i)&1))
	}
}

func qrPickVersion(dataLen int) qrVersionSpec {
	for _, spec := range qrVersionsL {
		countBits := 8
		if spec.version >= 10 {
			countBits = 16
		}
		if 4+countBits+dataLen*8 <= spec.dataCW*8 {
			return spec
		}
	}
	fail("INVALID_REQUEST", "二维码内容过长，超出编码容量", 422)
	return qrVersionSpec{}
}

func qrEncodeMatrix(text string) [][]bool {
	raw := []byte(text)
	spec := qrPickVersion(len(raw))
	countBits := 8
	if spec.version >= 10 {
		countBits = 16
	}

	bb := &qrBitBuf{}
	bb.appendBits(0x4, 4) // Byte mode
	bb.appendBits(uint32(len(raw)), countBits)
	for _, ch := range raw {
		bb.appendBits(uint32(ch), 8)
	}
	dataCapBits := spec.dataCW * 8
	term := dataCapBits - len(bb.bits)
	if term > 4 {
		term = 4
	}
	bb.appendBits(0, term)
	if rem := len(bb.bits) % 8; rem != 0 {
		bb.appendBits(0, 8-rem)
	}
	padBytes := []byte{0xEC, 0x11}
	for i := 0; len(bb.bits) < dataCapBits; i++ {
		bb.appendBits(uint32(padBytes[i&1]), 8)
	}

	dataCW := make([]byte, spec.dataCW)
	for i := range dataCW {
		var v byte
		for bit := 0; bit < 8; bit++ {
			v = (v << 1) | bb.bits[i*8+bit]
		}
		dataCW[i] = v
	}

	// Split into RS blocks and interleave data + EC codewords.
	divisor := rsGeneratorPoly(spec.ecPerBlock)
	totalBlocks := spec.g1Blocks + spec.g2Blocks
	dataBlocks := make([][]byte, totalBlocks)
	ecBlocks := make([][]byte, totalBlocks)
	offset := 0
	for i := 0; i < totalBlocks; i++ {
		sz := spec.g1DataCW
		if i >= spec.g1Blocks {
			sz = spec.g2DataCW
		}
		blk := dataCW[offset : offset+sz]
		offset += sz
		dataBlocks[i] = blk
		ecBlocks[i] = rsRemainder(blk, divisor)
	}

	finalCW := make([]byte, 0, spec.totalCW)
	maxDataLen := spec.g1DataCW
	if spec.g2Blocks > 0 && spec.g2DataCW > maxDataLen {
		maxDataLen = spec.g2DataCW
	}
	for col := 0; col < maxDataLen; col++ {
		for bIdx := 0; bIdx < totalBlocks; bIdx++ {
			if col < len(dataBlocks[bIdx]) {
				finalCW = append(finalCW, dataBlocks[bIdx][col])
			}
		}
	}
	for col := 0; col < spec.ecPerBlock; col++ {
		for bIdx := 0; bIdx < totalBlocks; bIdx++ {
			finalCW = append(finalCW, ecBlocks[bIdx][col])
		}
	}

	size := spec.version*4 + 17
	modules := make([][]bool, size)
	isFunc := make([][]bool, size)
	for y := 0; y < size; y++ {
		modules[y] = make([]bool, size)
		isFunc[y] = make([]bool, size)
	}
	setFunc := func(x, y int, dark bool) {
		if x < 0 || y < 0 || x >= size || y >= size {
			return
		}
		modules[y][x] = dark
		isFunc[y][x] = true
	}

	// Timing patterns.
	for i := 0; i < size; i++ {
		setFunc(6, i, i%2 == 0)
		setFunc(i, 6, i%2 == 0)
	}
	// Finder patterns + separators.
	drawFinder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				dist := max(absInt(dx), absInt(dy))
				dark := dist != 2 && dist != 4
				setFunc(cx+dx, cy+dy, dark)
			}
		}
	}
	drawFinder(3, 3)
	drawFinder(size-4, 3)
	drawFinder(3, size-4)

	// Alignment patterns.
	for i, cy := range spec.alignPos {
		for j, cx := range spec.alignPos {
			if (i == 0 && j == 0) || (i == 0 && j == len(spec.alignPos)-1) || (i == len(spec.alignPos)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					dist := max(absInt(dx), absInt(dy))
					setFunc(cx+dx, cy+dy, dist != 1)
				}
			}
		}
	}

	// Reserve format info areas (filled after masking).
	drawFormat := func(mask int) {
		// ECC Level L format bits = 01
		data := (1 << 3) | mask
		rem := data
		for i := 0; i < 10; i++ {
			rem = (rem << 1) ^ ((rem >> 9) * 0x537)
		}
		bits := ((data << 10) | rem) ^ 0x5412

		for i := 0; i <= 5; i++ {
			setFunc(8, i, ((bits>>i)&1) != 0)
		}
		setFunc(8, 7, ((bits>>6)&1) != 0)
		setFunc(8, 8, ((bits>>7)&1) != 0)
		setFunc(7, 8, ((bits>>8)&1) != 0)
		for i := 9; i < 15; i++ {
			setFunc(14-i, 8, ((bits>>i)&1) != 0)
		}
		for i := 0; i < 8; i++ {
			setFunc(size-1-i, 8, ((bits>>i)&1) != 0)
		}
		for i := 8; i < 15; i++ {
			setFunc(8, size-15+i, ((bits>>i)&1) != 0)
		}
		setFunc(8, size-8, true) // Dark module
	}
	drawFormat(0)

	// Version info (Versions >= 7).
	if spec.version >= 7 {
		rem := spec.version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := (spec.version << 12) | rem
		for i := 0; i < 18; i++ {
			dark := ((bits >> i) & 1) != 0
			a := size - 11 + i%3
			b := i / 3
			setFunc(a, b, dark)
			setFunc(b, a, dark)
		}
	}

	// Place codewords in zig-zag order.
	bitIdx := 0
	totalBits := len(finalCW) * 8
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := ((right + 1) & 2) == 0
				y := vert
				if upward {
					y = size - 1 - vert
				}
				if !isFunc[y][x] && bitIdx < totalBits {
					modules[y][x] = ((finalCW[bitIdx>>3] >> (7 - (bitIdx & 7))) & 1) != 0
					bitIdx++
				}
			}
		}
	}

	applyMask := func(mask int) {
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if isFunc[y][x] {
					continue
				}
				var invert bool
				switch mask {
				case 0:
					invert = (x+y)%2 == 0
				case 1:
					invert = y%2 == 0
				case 2:
					invert = x%3 == 0
				case 3:
					invert = (x+y)%3 == 0
				case 4:
					invert = (x/3+y/2)%2 == 0
				case 5:
					invert = (x*y)%2+(x*y)%3 == 0
				case 6:
					invert = ((x*y)%2+(x*y)%3)%2 == 0
				case 7:
					invert = ((x+y)%2+(x*y)%3)%2 == 0
				}
				if invert {
					modules[y][x] = !modules[y][x]
				}
			}
		}
	}

	bestMask := 0
	bestPenalty := 1 << 30
	for mask := 0; mask < 8; mask++ {
		applyMask(mask)
		drawFormat(mask)
		p := qrPenaltyScore(modules)
		if p < bestPenalty {
			bestPenalty = p
			bestMask = mask
		}
		applyMask(mask) // unapply
	}
	applyMask(bestMask)
	drawFormat(bestMask)
	return modules
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func qrFinderPenaltyCountPatterns(h *[7]int) int {
	n := h[1]
	core := n > 0 && h[2] == n && h[3] == n*3 && h[4] == n && h[5] == n
	count := 0
	if core && h[0] >= n*4 && h[6] >= n {
		count++
	}
	if core && h[6] >= n*4 && h[0] >= n {
		count++
	}
	return count
}

func qrFinderPenaltyAddHistory(curLen int, h *[7]int, size int) {
	if h[0] == 0 {
		curLen += size
	}
	copy(h[1:], h[:6])
	h[0] = curLen
}

func qrFinderPenaltyTerminateAndCount(curColor bool, curLen int, h *[7]int, size int) int {
	if curColor {
		qrFinderPenaltyAddHistory(curLen, h, size)
		curLen = 0
	}
	curLen += size
	qrFinderPenaltyAddHistory(curLen, h, size)
	return qrFinderPenaltyCountPatterns(h)
}

func qrPenaltyScore(m [][]bool) int {
	size := len(m)
	penalty := 0
	// Rules 1 & 3: Horizontal runs + finder-like 1:1:3:1:1 patterns (including quiet-zone boundaries).
	for y := 0; y < size; y++ {
		runColor := false
		runLen := 0
		var hist [7]int
		for x := 0; x < size; x++ {
			if m[y][x] == runColor {
				runLen++
				if runLen == 5 {
					penalty += 3
				} else if runLen > 5 {
					penalty++
				}
			} else {
				qrFinderPenaltyAddHistory(runLen, &hist, size)
				if !runColor {
					penalty += qrFinderPenaltyCountPatterns(&hist) * 40
				}
				runColor = m[y][x]
				runLen = 1
			}
		}
		penalty += qrFinderPenaltyTerminateAndCount(runColor, runLen, &hist, size) * 40
	}
	// Rules 1 & 3: Vertical runs.
	for x := 0; x < size; x++ {
		runColor := false
		runLen := 0
		var hist [7]int
		for y := 0; y < size; y++ {
			if m[y][x] == runColor {
				runLen++
				if runLen == 5 {
					penalty += 3
				} else if runLen > 5 {
					penalty++
				}
			} else {
				qrFinderPenaltyAddHistory(runLen, &hist, size)
				if !runColor {
					penalty += qrFinderPenaltyCountPatterns(&hist) * 40
				}
				runColor = m[y][x]
				runLen = 1
			}
		}
		penalty += qrFinderPenaltyTerminateAndCount(runColor, runLen, &hist, size) * 40
	}
	// Rule 2: 2x2 blocks of same color.
	for y := 0; y < size-1; y++ {
		for x := 0; x < size-1; x++ {
			c := m[y][x]
			if c == m[y][x+1] && c == m[y+1][x] && c == m[y+1][x+1] {
				penalty += 3
			}
		}
	}
	// Rule 4: Dark/light balance.
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if m[y][x] {
				dark++
			}
		}
	}
	total := size * size
	k := (absInt(dark*20-total*10)+total-1)/total - 1
	if k > 0 {
		penalty += k * 10
	}
	return penalty
}

// renderQRCodeSVG renders a crisp, minimal-path SVG QR code with a 4-module quiet zone.
func renderQRCodeSVG(text string) string {
	modules := qrEncodeMatrix(text)
	size := len(modules)
	quiet := 4
	vb := size + quiet*2
	var path strings.Builder
	path.Grow(size * size * 4)
	for y := 0; y < size; y++ {
		x := 0
		for x < size {
			if !modules[y][x] {
				x++
				continue
			}
			start := x
			for x < size && modules[y][x] {
				x++
			}
			w := x - start
			fmt.Fprintf(&path, "M%d,%dh%dv1h-%dz", start+quiet, y+quiet, w, w)
		}
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="240" height="240" shape-rendering="crispEdges">
<rect width="100%%" height="100%%" fill="#ffffff"/>
<path d="%s" fill="#0f172a"/>
</svg>`, vb, vb, path.String())
}
