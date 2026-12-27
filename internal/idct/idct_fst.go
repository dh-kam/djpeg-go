package idct

import (
	"encoding/binary"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Fast integer IDCT implementation.
// Ported from jidctfst.c (IJG libjpeg 9f).

const (
	ifastConstBits = 8
	ifastPass1Bits = 2

	fstFix1_082392200 int64 = 277 // FIX(1.082392200)
	fstFix1_414213562 int64 = 362 // FIX(1.414213562)
	fstFix1_847759065 int64 = 473 // FIX(1.847759065)
	fstFix2_613125930 int64 = 669 // FIX(2.613125930)
)

func ifastMultiply(var_, const_ int64) int64 {
	return (var_ * const_) >> ifastConstBits
}

func idctIFastPass1(coefBlock []domain.JCOEF, quantptr *IFASTMultTable, ws *[8 * 16]int64) {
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
			dcval := int64(coefBlock[ctr]) * int64(quantptr[ctr])
			ws[ctr+domain.DCTSize*0] = dcval
			ws[ctr+domain.DCTSize*1] = dcval
			ws[ctr+domain.DCTSize*2] = dcval
			ws[ctr+domain.DCTSize*3] = dcval
			ws[ctr+domain.DCTSize*4] = dcval
			ws[ctr+domain.DCTSize*5] = dcval
			ws[ctr+domain.DCTSize*6] = dcval
			ws[ctr+domain.DCTSize*7] = dcval
			continue
		}

		tmp0 := int64(coefBlock[ctr]) * int64(quantptr[ctr])
		tmp1 := int64(c2) * int64(quantptr[domain.DCTSize*2+ctr])
		tmp2 := int64(c4) * int64(quantptr[domain.DCTSize*4+ctr])
		tmp3 := int64(c6) * int64(quantptr[domain.DCTSize*6+ctr])

		tmp10 := tmp0 + tmp2
		tmp11 := tmp0 - tmp2

		tmp13 := tmp1 + tmp3
		tmp12 := ifastMultiply(tmp1-tmp3, fstFix1_414213562) - tmp13

		tmp0 = tmp10 + tmp13
		tmp3 = tmp10 - tmp13
		tmp1 = tmp11 + tmp12
		tmp2 = tmp11 - tmp12

		tmp4 := int64(c1) * int64(quantptr[domain.DCTSize*1+ctr])
		tmp5 := int64(c3) * int64(quantptr[domain.DCTSize*3+ctr])
		tmp6 := int64(c5) * int64(quantptr[domain.DCTSize*5+ctr])
		tmp7 := int64(c7) * int64(quantptr[domain.DCTSize*7+ctr])

		z13 := tmp6 + tmp5
		z10 := tmp6 - tmp5
		z11 := tmp4 + tmp7
		z12 := tmp4 - tmp7

		tmp7 = z11 + z13
		tmp11 = ifastMultiply(z11-z13, fstFix1_414213562)

		z5 := ifastMultiply(z10+z12, fstFix1_847759065)
		tmp10 = z5 - ifastMultiply(z12, fstFix1_082392200)
		tmp12 = z5 - ifastMultiply(z10, fstFix2_613125930)

		tmp6 = tmp12 - tmp7
		tmp5 = tmp11 - tmp6
		tmp4 = tmp10 - tmp5

		ws[ctr+domain.DCTSize*0] = tmp0 + tmp7
		ws[ctr+domain.DCTSize*7] = tmp0 - tmp7
		ws[ctr+domain.DCTSize*1] = tmp1 + tmp6
		ws[ctr+domain.DCTSize*6] = tmp1 - tmp6
		ws[ctr+domain.DCTSize*2] = tmp2 + tmp5
		ws[ctr+domain.DCTSize*5] = tmp2 - tmp5
		ws[ctr+domain.DCTSize*3] = tmp3 + tmp4
		ws[ctr+domain.DCTSize*4] = tmp3 - tmp4
	}
}

func idctIFastPass2Row(ws *[8 * 16]int64, wsptr int, outptr []byte) {
	const (
		bias  = int64(domain.RangeCenter<<(ifastPass1Bits+3)) + int64(1<<(ifastPass1Bits+2))
		shift = uint(ifastPass1Bits + 3)
	)
	_ = outptr[7]
	rl := globalRangeLimitTable

	w1, w2, w3, w4 := ws[wsptr+1], ws[wsptr+2], ws[wsptr+3], ws[wsptr+4]
	w5, w6, w7 := ws[wsptr+5], ws[wsptr+6], ws[wsptr+7]
	z5row := ws[wsptr] + bias
	if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
		dcval := rangeLimitGet64(rl, z5row>>shift)
		binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
		return
	}

	rtmp10 := z5row + w4
	rtmp11 := z5row - w4
	rtmp13 := w2 + w6
	rtmp12 := ifastMultiply(w2-w6, fstFix1_414213562) - rtmp13

	rtmp0 := rtmp10 + rtmp13
	rtmp3 := rtmp10 - rtmp13
	rtmp1 := rtmp11 + rtmp12
	rtmp2 := rtmp11 - rtmp12

	rz13 := w5 + w3
	rz10 := w5 - w3
	rz11 := w1 + w7
	rz12 := w1 - w7

	rtmp7 := rz11 + rz13
	rtmp11 = ifastMultiply(rz11-rz13, fstFix1_414213562)

	rz5 := ifastMultiply(rz10+rz12, fstFix1_847759065)
	rtmp10 = rz5 - ifastMultiply(rz12, fstFix1_082392200)
	rtmp12 = rz5 - ifastMultiply(rz10, fstFix2_613125930)

	rtmp6 := rtmp12 - rtmp7
	rtmp5 := rtmp11 - rtmp6
	rtmp4 := rtmp10 - rtmp5

	outptr[0] = rangeLimitGet64(rl, (rtmp0+rtmp7)>>shift)
	outptr[7] = rangeLimitGet64(rl, (rtmp0-rtmp7)>>shift)
	outptr[1] = rangeLimitGet64(rl, (rtmp1+rtmp6)>>shift)
	outptr[6] = rangeLimitGet64(rl, (rtmp1-rtmp6)>>shift)
	outptr[2] = rangeLimitGet64(rl, (rtmp2+rtmp5)>>shift)
	outptr[5] = rangeLimitGet64(rl, (rtmp2-rtmp5)>>shift)
	outptr[3] = rangeLimitGet64(rl, (rtmp3+rtmp4)>>shift)
	outptr[4] = rangeLimitGet64(rl, (rtmp3-rtmp4)>>shift)
}

func idctIFastFlat(coefBlock []domain.JCOEF, quantptr *IFASTMultTable, dst []byte, stride int, ws *[8 * 16]int64, dcOnly bool) {
	if len(coefBlock) < domain.DCTSize2 || stride < domain.DCTSize || len(dst) < 7*stride+domain.DCTSize {
		return
	}
	const (
		bias  = int64(domain.RangeCenter<<(ifastPass1Bits+3)) + int64(1<<(ifastPass1Bits+2))
		shift = uint(ifastPass1Bits + 3)
	)
	rl := globalRangeLimitTable
	if dcOnly {
		dc := int64(coefBlock[0]) * int64(quantptr[0])
		dcval := rangeLimitGet64(rl, (dc+bias)>>shift)
		fill := uint64(dcval) * 0x0101010101010101
		rowOff := 0
		for r := 0; r < domain.DCTSize; r++ {
			binary.LittleEndian.PutUint64(dst[rowOff:], fill)
			rowOff += stride
		}
		return
	}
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
			dcval := int64(coefBlock[ctr]) * int64(quantptr[ctr])
			ws[ctr+domain.DCTSize*0] = dcval
			ws[ctr+domain.DCTSize*1] = dcval
			ws[ctr+domain.DCTSize*2] = dcval
			ws[ctr+domain.DCTSize*3] = dcval
			ws[ctr+domain.DCTSize*4] = dcval
			ws[ctr+domain.DCTSize*5] = dcval
			ws[ctr+domain.DCTSize*6] = dcval
			ws[ctr+domain.DCTSize*7] = dcval
			continue
		}

		tmp0 := int64(coefBlock[ctr]) * int64(quantptr[ctr])
		tmp1 := int64(c2) * int64(quantptr[domain.DCTSize*2+ctr])
		tmp2 := int64(c4) * int64(quantptr[domain.DCTSize*4+ctr])
		tmp3 := int64(c6) * int64(quantptr[domain.DCTSize*6+ctr])

		tmp10 := tmp0 + tmp2
		tmp11 := tmp0 - tmp2

		tmp13 := tmp1 + tmp3
		tmp12 := ifastMultiply(tmp1-tmp3, fstFix1_414213562) - tmp13

		tmp0 = tmp10 + tmp13
		tmp3 = tmp10 - tmp13
		tmp1 = tmp11 + tmp12
		tmp2 = tmp11 - tmp12

		tmp4 := int64(c1) * int64(quantptr[domain.DCTSize*1+ctr])
		tmp5 := int64(c3) * int64(quantptr[domain.DCTSize*3+ctr])
		tmp6 := int64(c5) * int64(quantptr[domain.DCTSize*5+ctr])
		tmp7 := int64(c7) * int64(quantptr[domain.DCTSize*7+ctr])

		z13 := tmp6 + tmp5
		z10 := tmp6 - tmp5
		z11 := tmp4 + tmp7
		z12 := tmp4 - tmp7

		tmp7 = z11 + z13
		tmp11 = ifastMultiply(z11-z13, fstFix1_414213562)

		z5 := ifastMultiply(z10+z12, fstFix1_847759065)
		tmp10 = z5 - ifastMultiply(z12, fstFix1_082392200)
		tmp12 = z5 - ifastMultiply(z10, fstFix2_613125930)

		tmp6 = tmp12 - tmp7
		tmp5 = tmp11 - tmp6
		tmp4 = tmp10 - tmp5

		ws[ctr+domain.DCTSize*0] = tmp0 + tmp7
		ws[ctr+domain.DCTSize*7] = tmp0 - tmp7
		ws[ctr+domain.DCTSize*1] = tmp1 + tmp6
		ws[ctr+domain.DCTSize*6] = tmp1 - tmp6
		ws[ctr+domain.DCTSize*2] = tmp2 + tmp5
		ws[ctr+domain.DCTSize*5] = tmp2 - tmp5
		ws[ctr+domain.DCTSize*3] = tmp3 + tmp4
		ws[ctr+domain.DCTSize*4] = tmp3 - tmp4
	}

	rowOff := 0
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		outptr := dst[rowOff : rowOff+domain.DCTSize]
		rowOff += stride
		wsptr := ctr * domain.DCTSize

		w1, w2, w3, w4 := ws[wsptr+1], ws[wsptr+2], ws[wsptr+3], ws[wsptr+4]
		w5, w6, w7 := ws[wsptr+5], ws[wsptr+6], ws[wsptr+7]
		z5row := ws[wsptr] + bias
		if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
			dcval := rangeLimitGet64(rl, z5row>>shift)
			binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
			continue
		}

		rtmp10 := z5row + w4
		rtmp11 := z5row - w4
		rtmp13 := w2 + w6
		rtmp12 := ifastMultiply(w2-w6, fstFix1_414213562) - rtmp13

		rtmp0 := rtmp10 + rtmp13
		rtmp3 := rtmp10 - rtmp13
		rtmp1 := rtmp11 + rtmp12
		rtmp2 := rtmp11 - rtmp12

		rz13 := w5 + w3
		rz10 := w5 - w3
		rz11 := w1 + w7
		rz12 := w1 - w7

		rtmp7 := rz11 + rz13
		rtmp11 = ifastMultiply(rz11-rz13, fstFix1_414213562)

		rz5 := ifastMultiply(rz10+rz12, fstFix1_847759065)
		rtmp10 = rz5 - ifastMultiply(rz12, fstFix1_082392200)
		rtmp12 = rz5 - ifastMultiply(rz10, fstFix2_613125930)

		rtmp6 := rtmp12 - rtmp7
		rtmp5 := rtmp11 - rtmp6
		rtmp4 := rtmp10 - rtmp5

		outptr[0] = rangeLimitGet64(rl, (rtmp0+rtmp7)>>shift)
		outptr[7] = rangeLimitGet64(rl, (rtmp0-rtmp7)>>shift)
		outptr[1] = rangeLimitGet64(rl, (rtmp1+rtmp6)>>shift)
		outptr[6] = rangeLimitGet64(rl, (rtmp1-rtmp6)>>shift)
		outptr[2] = rangeLimitGet64(rl, (rtmp2+rtmp5)>>shift)
		outptr[5] = rangeLimitGet64(rl, (rtmp2-rtmp5)>>shift)
		outptr[3] = rangeLimitGet64(rl, (rtmp3+rtmp4)>>shift)
		outptr[4] = rangeLimitGet64(rl, (rtmp3-rtmp4)>>shift)
	}
}

func idctIFastRows(coefBlock []domain.JCOEF, quantptr *IFASTMultTable, outputBuf []domain.BlockRow, outputCol int, ws *[8 * 16]int64) {
	if len(coefBlock) < domain.DCTSize2 || len(outputBuf) < domain.DCTSize || outputCol < 0 {
		return
	}
	_ = outputBuf[domain.DCTSize-1]
	idctIFastPass1(coefBlock, quantptr, ws)
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		idctIFastPass2Row(ws, ctr*domain.DCTSize, outputBuf[ctr][outputCol:])
	}
}

// IDCTIFastImpl performs dequantization and inverse DCT on one block
// of coefficients using the fast integer (AA&N) method.
// Ported from jpeg_idct_ifast in jidctfst.c.
func IDCTIFastImpl(coefBlock []domain.JCOEF, quantptr *IFASTMultTable,
	outputBuf []domain.BlockRow, outputCol int, rangeLimit *RangeLimitTable) {

	if len(coefBlock) < domain.DCTSize2 || quantptr == nil || rangeLimit == nil ||
		len(outputBuf) < domain.DCTSize || outputCol < 0 {
		return
	}
	var ws [8 * 16]int64
	if rangeLimit == globalRangeLimitTable {
		idctIFastRows(coefBlock, quantptr, outputBuf, outputCol, &ws)
		return
	}

	_ = outputBuf[domain.DCTSize-1]
	idctIFastPass1(coefBlock, quantptr, &ws)

	const (
		bias  = int64(domain.RangeCenter<<(ifastPass1Bits+3)) + int64(1<<(ifastPass1Bits+2))
		shift = uint(ifastPass1Bits + 3)
	)
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		wsptr := ctr * domain.DCTSize
		outptr := outputBuf[ctr][outputCol:]
		_ = outptr[7]

		w1, w2, w3, w4 := ws[wsptr+1], ws[wsptr+2], ws[wsptr+3], ws[wsptr+4]
		w5, w6, w7 := ws[wsptr+5], ws[wsptr+6], ws[wsptr+7]
		z5row := ws[wsptr] + bias
		if (w1 | w2 | w3 | w4 | w5 | w6 | w7) == 0 {
			dcval := rangeLimitGet64(rangeLimit, z5row>>shift)
			binary.LittleEndian.PutUint64(outptr, uint64(dcval)*0x0101010101010101)
			continue
		}

		rtmp10 := z5row + w4
		rtmp11 := z5row - w4
		rtmp13 := w2 + w6
		rtmp12 := ifastMultiply(w2-w6, fstFix1_414213562) - rtmp13

		rtmp0 := rtmp10 + rtmp13
		rtmp3 := rtmp10 - rtmp13
		rtmp1 := rtmp11 + rtmp12
		rtmp2 := rtmp11 - rtmp12

		rz13 := w5 + w3
		rz10 := w5 - w3
		rz11 := w1 + w7
		rz12 := w1 - w7

		rtmp7 := rz11 + rz13
		rtmp11 = ifastMultiply(rz11-rz13, fstFix1_414213562)

		rz5 := ifastMultiply(rz10+rz12, fstFix1_847759065)
		rtmp10 = rz5 - ifastMultiply(rz12, fstFix1_082392200)
		rtmp12 = rz5 - ifastMultiply(rz10, fstFix2_613125930)

		rtmp6 := rtmp12 - rtmp7
		rtmp5 := rtmp11 - rtmp6
		rtmp4 := rtmp10 - rtmp5

		outptr[0] = rangeLimitGet64(rangeLimit, (rtmp0+rtmp7)>>shift)
		outptr[7] = rangeLimitGet64(rangeLimit, (rtmp0-rtmp7)>>shift)
		outptr[1] = rangeLimitGet64(rangeLimit, (rtmp1+rtmp6)>>shift)
		outptr[6] = rangeLimitGet64(rangeLimit, (rtmp1-rtmp6)>>shift)
		outptr[2] = rangeLimitGet64(rangeLimit, (rtmp2+rtmp5)>>shift)
		outptr[5] = rangeLimitGet64(rangeLimit, (rtmp2-rtmp5)>>shift)
		outptr[3] = rangeLimitGet64(rangeLimit, (rtmp3+rtmp4)>>shift)
		outptr[4] = rangeLimitGet64(rangeLimit, (rtmp3-rtmp4)>>shift)
	}
}
