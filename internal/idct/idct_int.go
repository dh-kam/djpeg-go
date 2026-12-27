package idct

import (
	"encoding/binary"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Accurate integer IDCT implementation constants and helpers.
// Ported from jidctint.c (IJG libjpeg 9f).

const (
	islowConstBits = 13
	islowPass1Bits = 2

	// Pre-calculated constants for CONST_BITS = 13.
	// Formula: FIX(x) = int(x * 8192 + 0.5)
	fix0_298631336 int64 = 2446  // FIX(0.298631336)
	fix0_390180644 int64 = 3196  // FIX(0.390180644)
	fix0_541196100 int64 = 4433  // FIX(0.541196100)
	fix0_765366865 int64 = 6270  // FIX(0.765366865)
	fix0_899976223 int64 = 7373  // FIX(0.899976223)
	fix1_175875602 int64 = 9633  // FIX(1.175875602)
	fix1_501321110 int64 = 12299 // FIX(1.501321110)
	fix1_847759065 int64 = 15137 // FIX(1.847759065)
	fix1_961570560 int64 = 16069 // FIX(1.961570560)
	fix2_053119869 int64 = 16819 // FIX(2.053119869)
	fix2_562915447 int64 = 20995 // FIX(2.562915447)
	fix3_072711026 int64 = 25172 // FIX(3.072711026)
)

// clampByte64 clamps any signed int64 to [0, 255].
// Verified exact across the entire [math.MinInt64, math.MaxInt64] range.
func clampByte64(v int64) byte {
	if uint64(v) <= 255 {
		return byte(v)
	}
	if v < 0 {
		return 0
	}
	return 255
}

// rangeLimitGet clamps val into [0, RangeMask] and maps it through the
// post-IDCT range-limit table without modulo wraparound.
func rangeLimitGet(rl *RangeLimitTable, val int) domain.JSAMPLE {
	if uint(val) <= domain.RangeMask {
		return rl[val]
	}
	if val < 0 {
		return 0
	}
	return domain.MaxJSample
}

// rangeLimitGet64 is the int64 counterpart of rangeLimitGet, preventing
// truncation overflows on 32-bit targets with 16-bit quantization tables.
func rangeLimitGet64(rl *RangeLimitTable, val int64) domain.JSAMPLE {
	if uint64(val) <= domain.RangeMask {
		return rl[val]
	}
	if val < 0 {
		return 0
	}
	return domain.MaxJSample
}

// rangeLimitFloat clamps a floating-point range-limit index safely before
// converting to an integer table index. NaN maps to 0 on all architectures.
func rangeLimitFloat(rl *RangeLimitTable, val float64) domain.JSAMPLE {
	if !(val >= 0) {
		return 0
	}
	if val > domain.RangeMask {
		return domain.MaxJSample
	}
	return rl[int(val)]
}

func idctISlowPass1(coefBlock []domain.JCOEF, quantptr *ISlowMultTable, ws *[8 * 16]int64) {
	const shift1 = islowConstBits - islowPass1Bits
	_ = coefBlock[domain.DCTSize2-1]

	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		c1 := coefBlock[ctr+domain.DCTSize*1]
		c2 := coefBlock[ctr+domain.DCTSize*2]
		c3 := coefBlock[ctr+domain.DCTSize*3]
		c4 := coefBlock[ctr+domain.DCTSize*4]
		c5 := coefBlock[ctr+domain.DCTSize*5]
		c6 := coefBlock[ctr+domain.DCTSize*6]
		c7 := coefBlock[ctr+domain.DCTSize*7]

		if (c1 | c2 | c3 | c4 | c5 | c6 | c7) == 0 {
			dcval := (int64(coefBlock[ctr]) * int64(quantptr[ctr])) << islowPass1Bits
			ws[ctr] = dcval
			ws[ctr+domain.DCTSize] = dcval
			ws[ctr+domain.DCTSize*2] = dcval
			ws[ctr+domain.DCTSize*3] = dcval
			ws[ctr+domain.DCTSize*4] = dcval
			ws[ctr+domain.DCTSize*5] = dcval
			ws[ctr+domain.DCTSize*6] = dcval
			ws[ctr+domain.DCTSize*7] = dcval
			continue
		}

		// Even part
		z2 := int64(coefBlock[ctr]) * int64(quantptr[ctr])
		z3 := int64(c4) * int64(quantptr[domain.DCTSize*4+ctr])
		z2 <<= islowConstBits
		z3 <<= islowConstBits
		z2 += 1 << (islowConstBits - islowPass1Bits - 1)
		tmp0 := z2 + z3
		tmp1 := z2 - z3
		z2 = int64(c2) * int64(quantptr[domain.DCTSize*2+ctr])
		z3 = int64(c6) * int64(quantptr[domain.DCTSize*6+ctr])
		z1 := (z2 + z3) * fix0_541196100
		tmp2 := z1 + z2*fix0_765366865
		tmp3 := z1 - z3*fix1_847759065
		tmp10 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2
		tmp11 := tmp1 + tmp3
		tmp12 := tmp1 - tmp3

		// Odd part
		t0 := int64(c7) * int64(quantptr[domain.DCTSize*7+ctr])
		t1 := int64(c5) * int64(quantptr[domain.DCTSize*5+ctr])
		t2 := int64(c3) * int64(quantptr[domain.DCTSize*3+ctr])
		t3 := int64(c1) * int64(quantptr[domain.DCTSize*1+ctr])
		z2 = t0 + t2
		z3 = t1 + t3
		z1 = (z2 + z3) * fix1_175875602
		z2 = z2 * (-fix1_961570560)
		z3 = z3 * (-fix0_390180644)
		z2 += z1
		z3 += z1
		z1 = (t0 + t3) * (-fix0_899976223)
		t0 = t0*fix0_298631336 + z1 + z2
		t3 = t3*fix1_501321110 + z1 + z3
		z1 = (t1 + t2) * (-fix2_562915447)
		t1 = t1*fix2_053119869 + z1 + z3
		t2 = t2*fix3_072711026 + z1 + z2

		ws[ctr] = (tmp10 + t3) >> shift1
		ws[ctr+domain.DCTSize*7] = (tmp10 - t3) >> shift1
		ws[ctr+domain.DCTSize] = (tmp11 + t2) >> shift1
		ws[ctr+domain.DCTSize*6] = (tmp11 - t2) >> shift1
		ws[ctr+domain.DCTSize*2] = (tmp12 + t1) >> shift1
		ws[ctr+domain.DCTSize*5] = (tmp12 - t1) >> shift1
		ws[ctr+domain.DCTSize*3] = (tmp13 + t0) >> shift1
		ws[ctr+domain.DCTSize*4] = (tmp13 - t0) >> shift1
	}
}

func idctISlowPass2Row(ws *[8 * 16]int64, wsptr int, outptr []byte) {
	const shift3 = islowConstBits + islowPass1Bits + 3
	_ = outptr[7]
	rl := globalRangeLimitTable

	w1 := ws[wsptr+1]
	w2 := ws[wsptr+2]
	w3 := ws[wsptr+3]
	w4 := ws[wsptr+4]
	w5 := ws[wsptr+5]
	w6 := ws[wsptr+6]
	w7 := ws[wsptr+7]

	z2 := ws[wsptr] + (int64(domain.RangeCenter) << 5) + (1 << 4)
	if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
		dcval := rangeLimitGet64(rl, z2>>5)
		binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
		return
	}

	z2 <<= islowConstBits
	z3 := w4 << islowConstBits
	tmp0 := z2 + z3
	tmp1 := z2 - z3
	z1 := (w2 + w6) * fix0_541196100
	tmp2 := z1 + w2*fix0_765366865
	tmp3 := z1 - w6*fix1_847759065
	tmp10 := tmp0 + tmp2
	tmp13 := tmp0 - tmp2
	tmp11 := tmp1 + tmp3
	tmp12 := tmp1 - tmp3

	t0, t1, t2, t3 := w7, w5, w3, w1
	z2 = t0 + t2
	z3 = t1 + t3
	z1 = (z2 + z3) * fix1_175875602
	z2 = z2 * (-fix1_961570560)
	z3 = z3 * (-fix0_390180644)
	z2 += z1
	z3 += z1
	z1 = (t0 + t3) * (-fix0_899976223)
	t0 = t0*fix0_298631336 + z1 + z2
	t3 = t3*fix1_501321110 + z1 + z3
	z1 = (t1 + t2) * (-fix2_562915447)
	t1 = t1*fix2_053119869 + z1 + z3
	t2 = t2*fix3_072711026 + z1 + z2

	outptr[0] = rangeLimitGet64(rl, (tmp10+t3)>>shift3)
	outptr[7] = rangeLimitGet64(rl, (tmp10-t3)>>shift3)
	outptr[1] = rangeLimitGet64(rl, (tmp11+t2)>>shift3)
	outptr[6] = rangeLimitGet64(rl, (tmp11-t2)>>shift3)
	outptr[2] = rangeLimitGet64(rl, (tmp12+t1)>>shift3)
	outptr[5] = rangeLimitGet64(rl, (tmp12-t1)>>shift3)
	outptr[3] = rangeLimitGet64(rl, (tmp13+t0)>>shift3)
	outptr[4] = rangeLimitGet64(rl, (tmp13-t0)>>shift3)
}

func idctISlowFlat(coefBlock []domain.JCOEF, quantptr *ISlowMultTable, dst []byte, stride int, ws *[8 * 16]int64, dcOnly bool) {
	if len(coefBlock) < domain.DCTSize2 || stride < domain.DCTSize || len(dst) < 7*stride+domain.DCTSize {
		return
	}
	if dcOnly {
		dc := (int64(coefBlock[0]) * int64(quantptr[0])) << islowPass1Bits
		dcval := rangeLimitGet64(globalRangeLimitTable, (dc+(int64(domain.RangeCenter)<<5)+(1<<4))>>5)
		fill := uint64(dcval) * 0x0101010101010101
		rowOff := 0
		for r := 0; r < domain.DCTSize; r++ {
			binary.LittleEndian.PutUint64(dst[rowOff:], fill)
			rowOff += stride
		}
		return
	}

	const (
		shift1 = islowConstBits - islowPass1Bits
		shift3 = islowConstBits + islowPass1Bits + 3
	)
	_ = coefBlock[domain.DCTSize2-1]

	// Pass 1: process columns from input, store into workspace.
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		c1 := coefBlock[ctr+domain.DCTSize*1]
		c2 := coefBlock[ctr+domain.DCTSize*2]
		c3 := coefBlock[ctr+domain.DCTSize*3]
		c4 := coefBlock[ctr+domain.DCTSize*4]
		c5 := coefBlock[ctr+domain.DCTSize*5]
		c6 := coefBlock[ctr+domain.DCTSize*6]
		c7 := coefBlock[ctr+domain.DCTSize*7]

		if (c1 | c2 | c3 | c4 | c5 | c6 | c7) == 0 {
			dcval := (int64(coefBlock[ctr]) * int64(quantptr[ctr])) << islowPass1Bits
			ws[ctr] = dcval
			ws[ctr+domain.DCTSize] = dcval
			ws[ctr+domain.DCTSize*2] = dcval
			ws[ctr+domain.DCTSize*3] = dcval
			ws[ctr+domain.DCTSize*4] = dcval
			ws[ctr+domain.DCTSize*5] = dcval
			ws[ctr+domain.DCTSize*6] = dcval
			ws[ctr+domain.DCTSize*7] = dcval
			continue
		}

		z2 := int64(coefBlock[ctr]) * int64(quantptr[ctr])
		z3 := int64(c4) * int64(quantptr[domain.DCTSize*4+ctr])
		z2 <<= islowConstBits
		z3 <<= islowConstBits
		z2 += 1 << (islowConstBits - islowPass1Bits - 1)
		tmp0 := z2 + z3
		tmp1 := z2 - z3
		z2 = int64(c2) * int64(quantptr[domain.DCTSize*2+ctr])
		z3 = int64(c6) * int64(quantptr[domain.DCTSize*6+ctr])
		z1 := (z2 + z3) * fix0_541196100
		tmp2 := z1 + z2*fix0_765366865
		tmp3 := z1 - z3*fix1_847759065
		tmp10 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2
		tmp11 := tmp1 + tmp3
		tmp12 := tmp1 - tmp3

		t0 := int64(c7) * int64(quantptr[domain.DCTSize*7+ctr])
		t1 := int64(c5) * int64(quantptr[domain.DCTSize*5+ctr])
		t2 := int64(c3) * int64(quantptr[domain.DCTSize*3+ctr])
		t3 := int64(c1) * int64(quantptr[domain.DCTSize*1+ctr])
		z2 = t0 + t2
		z3 = t1 + t3
		z1 = (z2 + z3) * fix1_175875602
		z2 = z2 * (-fix1_961570560)
		z3 = z3 * (-fix0_390180644)
		z2 += z1
		z3 += z1
		z1 = (t0 + t3) * (-fix0_899976223)
		t0 = t0*fix0_298631336 + z1 + z2
		t3 = t3*fix1_501321110 + z1 + z3
		z1 = (t1 + t2) * (-fix2_562915447)
		t1 = t1*fix2_053119869 + z1 + z3
		t2 = t2*fix3_072711026 + z1 + z2

		ws[ctr] = (tmp10 + t3) >> shift1
		ws[ctr+domain.DCTSize*7] = (tmp10 - t3) >> shift1
		ws[ctr+domain.DCTSize] = (tmp11 + t2) >> shift1
		ws[ctr+domain.DCTSize*6] = (tmp11 - t2) >> shift1
		ws[ctr+domain.DCTSize*2] = (tmp12 + t1) >> shift1
		ws[ctr+domain.DCTSize*5] = (tmp12 - t1) >> shift1
		ws[ctr+domain.DCTSize*3] = (tmp13 + t0) >> shift1
		ws[ctr+domain.DCTSize*4] = (tmp13 - t0) >> shift1
	}

	// Pass 2: process rows from workspace, store directly into contiguous dst.
	rowOff := 0
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		outptr := dst[rowOff : rowOff+domain.DCTSize]
		rowOff += stride
		wsptr := ctr * domain.DCTSize

		w1 := ws[wsptr+1]
		w2 := ws[wsptr+2]
		w3 := ws[wsptr+3]
		w4 := ws[wsptr+4]
		w5 := ws[wsptr+5]
		w6 := ws[wsptr+6]
		w7 := ws[wsptr+7]

		z2 := ws[wsptr] + (int64(domain.RangeCenter) << 5) + (1 << 4)
		if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
			dcval := rangeLimitGet64(globalRangeLimitTable, z2>>5)
			binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
			continue
		}

		z2 <<= islowConstBits
		z3 := w4 << islowConstBits
		tmp0 := z2 + z3
		tmp1 := z2 - z3
		z1 := (w2 + w6) * fix0_541196100
		tmp2 := z1 + w2*fix0_765366865
		tmp3 := z1 - w6*fix1_847759065
		tmp10 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2
		tmp11 := tmp1 + tmp3
		tmp12 := tmp1 - tmp3

		t0, t1, t2, t3 := w7, w5, w3, w1
		z2 = t0 + t2
		z3 = t1 + t3
		z1 = (z2 + z3) * fix1_175875602
		z2 = z2 * (-fix1_961570560)
		z3 = z3 * (-fix0_390180644)
		z2 += z1
		z3 += z1
		z1 = (t0 + t3) * (-fix0_899976223)
		t0 = t0*fix0_298631336 + z1 + z2
		t3 = t3*fix1_501321110 + z1 + z3
		z1 = (t1 + t2) * (-fix2_562915447)
		t1 = t1*fix2_053119869 + z1 + z3
		t2 = t2*fix3_072711026 + z1 + z2

		rl := globalRangeLimitTable
		outptr[0] = rangeLimitGet64(rl, (tmp10+t3)>>shift3)
		outptr[7] = rangeLimitGet64(rl, (tmp10-t3)>>shift3)
		outptr[1] = rangeLimitGet64(rl, (tmp11+t2)>>shift3)
		outptr[6] = rangeLimitGet64(rl, (tmp11-t2)>>shift3)
		outptr[2] = rangeLimitGet64(rl, (tmp12+t1)>>shift3)
		outptr[5] = rangeLimitGet64(rl, (tmp12-t1)>>shift3)
		outptr[3] = rangeLimitGet64(rl, (tmp13+t0)>>shift3)
		outptr[4] = rangeLimitGet64(rl, (tmp13-t0)>>shift3)
	}
}

func idctISlowRows(coefBlock []domain.JCOEF, quantptr *ISlowMultTable, outputBuf []domain.BlockRow, outputCol int, ws *[8 * 16]int64) {
	if len(coefBlock) < domain.DCTSize2 || len(outputBuf) < domain.DCTSize || outputCol < 0 {
		return
	}
	_ = outputBuf[domain.DCTSize-1]
	idctISlowPass1(coefBlock, quantptr, ws)
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		idctISlowPass2Row(ws, ctr*domain.DCTSize, outputBuf[ctr][outputCol:])
	}
}

// IDCTISlowImpl performs dequantization and inverse DCT on one block of
// coefficients using the accurate integer (ISLOW) method.
func IDCTISlowImpl(coefBlock []domain.JCOEF, quantptr *ISlowMultTable,
	outputBuf []domain.BlockRow, outputCol int, rangeLimit *RangeLimitTable) {

	if len(coefBlock) < domain.DCTSize2 || quantptr == nil || rangeLimit == nil ||
		len(outputBuf) < domain.DCTSize || outputCol < 0 {
		return
	}
	var ws [8 * 16]int64
	if rangeLimit == globalRangeLimitTable {
		idctISlowRows(coefBlock, quantptr, outputBuf, outputCol, &ws)
		return
	}

	_ = outputBuf[domain.DCTSize-1]
	idctISlowPass1(coefBlock, quantptr, &ws)

	const shift3 = islowConstBits + islowPass1Bits + 3
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		outptr := outputBuf[ctr][outputCol:]
		_ = outptr[7]
		wsptr := ctr * domain.DCTSize

		w1, w2, w3, w4 := ws[wsptr+1], ws[wsptr+2], ws[wsptr+3], ws[wsptr+4]
		w5, w6, w7 := ws[wsptr+5], ws[wsptr+6], ws[wsptr+7]
		z2 := ws[wsptr] + (int64(domain.RangeCenter) << 5) + (1 << 4)
		if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
			dcval := rangeLimitGet64(rangeLimit, z2>>5)
			binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
			continue
		}

		z2 <<= islowConstBits
		z3 := w4 << islowConstBits
		tmp0 := z2 + z3
		tmp1 := z2 - z3
		z1 := (w2 + w6) * fix0_541196100
		tmp2 := z1 + w2*fix0_765366865
		tmp3 := z1 - w6*fix1_847759065
		tmp10 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2
		tmp11 := tmp1 + tmp3
		tmp12 := tmp1 - tmp3

		t0, t1, t2, t3 := w7, w5, w3, w1
		z2 = t0 + t2
		z3 = t1 + t3
		z1 = (z2 + z3) * fix1_175875602
		z2 = z2 * (-fix1_961570560)
		z3 = z3 * (-fix0_390180644)
		z2 += z1
		z3 += z1
		z1 = (t0 + t3) * (-fix0_899976223)
		t0 = t0*fix0_298631336 + z1 + z2
		t3 = t3*fix1_501321110 + z1 + z3
		z1 = (t1 + t2) * (-fix2_562915447)
		t1 = t1*fix2_053119869 + z1 + z3
		t2 = t2*fix3_072711026 + z1 + z2

		outptr[0] = rangeLimitGet64(rangeLimit, (tmp10+t3)>>shift3)
		outptr[7] = rangeLimitGet64(rangeLimit, (tmp10-t3)>>shift3)
		outptr[1] = rangeLimitGet64(rangeLimit, (tmp11+t2)>>shift3)
		outptr[6] = rangeLimitGet64(rangeLimit, (tmp11-t2)>>shift3)
		outptr[2] = rangeLimitGet64(rangeLimit, (tmp12+t1)>>shift3)
		outptr[5] = rangeLimitGet64(rangeLimit, (tmp12-t1)>>shift3)
		outptr[3] = rangeLimitGet64(rangeLimit, (tmp13+t0)>>shift3)
		outptr[4] = rangeLimitGet64(rangeLimit, (tmp13-t0)>>shift3)
	}
}
