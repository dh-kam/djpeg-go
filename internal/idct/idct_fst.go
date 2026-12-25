package idct

import "github.com/dh-kam/djpeg-go/internal/domain"

// Fast integer IDCT implementation.
// Ported from jidctfst.c (IJG libjpeg 9f).
//
// This is a fast, not-so-accurate integer implementation based on the
// Arai, Agui, and Nakajima (AA&N) algorithm for scaled DCT.
//
// The AA&N method leaves only 5 multiplies and 29 adds in the 1-D DCT.
// The primary disadvantage is that with fixed-point math, accuracy is lost
// due to imprecise representation of the scaled quantization values.
//
// Scaling constants for 8-bit JSAMPLE:
//   CONST_BITS  = 8
//   PASS1_BITS  = 2

const (
	ifastConstBits = 8
	ifastPass1Bits = 2

	// Pre-calculated constants for CONST_BITS = 8.
	fstFix1_082392200 int64 = 277 // FIX(1.082392200)
	fstFix1_414213562 int64 = 362 // FIX(1.414213562)
	fstFix1_847759065 int64 = 473 // FIX(1.847759065)
	fstFix2_613125930 int64 = 669 // FIX(2.613125930)
)

// ifastMultiply multiplies a DCTELEM variable by a constant,
// and immediately descales to yield a result.
// MULTIPLY(var,const) = DESCALE(var * const, CONST_BITS)
func ifastMultiply(var_, const_ int64) int64 {
	return (var_ * const_) >> ifastConstBits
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
	_ = coefBlock[domain.DCTSize2-1]
	_ = outputBuf[domain.DCTSize-1]

	var workspace [domain.DCTSize2]int64

	// Pass 1: process columns from input, store into work array.
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		inptr := ctr
		wsptr := ctr

		// Check if all AC terms are zero.
		if coefBlock[inptr+domain.DCTSize*1] == 0 &&
			coefBlock[inptr+domain.DCTSize*2] == 0 &&
			coefBlock[inptr+domain.DCTSize*3] == 0 &&
			coefBlock[inptr+domain.DCTSize*4] == 0 &&
			coefBlock[inptr+domain.DCTSize*5] == 0 &&
			coefBlock[inptr+domain.DCTSize*6] == 0 &&
			coefBlock[inptr+domain.DCTSize*7] == 0 {
			// AC terms all zero
			dcval := int64(coefBlock[inptr+domain.DCTSize*0]) * int64(quantptr[domain.DCTSize*0+ctr])

			workspace[wsptr+domain.DCTSize*0] = dcval
			workspace[wsptr+domain.DCTSize*1] = dcval
			workspace[wsptr+domain.DCTSize*2] = dcval
			workspace[wsptr+domain.DCTSize*3] = dcval
			workspace[wsptr+domain.DCTSize*4] = dcval
			workspace[wsptr+domain.DCTSize*5] = dcval
			workspace[wsptr+domain.DCTSize*6] = dcval
			workspace[wsptr+domain.DCTSize*7] = dcval
			continue
		}

		// Even part
		tmp0 := int64(coefBlock[inptr+domain.DCTSize*0]) * int64(quantptr[domain.DCTSize*0+ctr])
		tmp1 := int64(coefBlock[inptr+domain.DCTSize*2]) * int64(quantptr[domain.DCTSize*2+ctr])
		tmp2 := int64(coefBlock[inptr+domain.DCTSize*4]) * int64(quantptr[domain.DCTSize*4+ctr])
		tmp3 := int64(coefBlock[inptr+domain.DCTSize*6]) * int64(quantptr[domain.DCTSize*6+ctr])

		tmp10 := tmp0 + tmp2 // phase 3
		tmp11 := tmp0 - tmp2

		tmp13 := tmp1 + tmp3                                         // phases 5-3
		tmp12 := ifastMultiply(tmp1-tmp3, fstFix1_414213562) - tmp13 // 2*c4

		tmp0 = tmp10 + tmp13 // phase 2
		tmp3 = tmp10 - tmp13
		tmp1 = tmp11 + tmp12
		tmp2 = tmp11 - tmp12

		// Odd part
		tmp4 := int64(coefBlock[inptr+domain.DCTSize*1]) * int64(quantptr[domain.DCTSize*1+ctr])
		tmp5 := int64(coefBlock[inptr+domain.DCTSize*3]) * int64(quantptr[domain.DCTSize*3+ctr])
		tmp6 := int64(coefBlock[inptr+domain.DCTSize*5]) * int64(quantptr[domain.DCTSize*5+ctr])
		tmp7 := int64(coefBlock[inptr+domain.DCTSize*7]) * int64(quantptr[domain.DCTSize*7+ctr])

		z13 := tmp6 + tmp5 // phase 6
		z10 := tmp6 - tmp5
		z11 := tmp4 + tmp7
		z12 := tmp4 - tmp7

		tmp7 = z11 + z13                                  // phase 5
		tmp11 = ifastMultiply(z11-z13, fstFix1_414213562) // 2*c4

		z5 := ifastMultiply(z10+z12, fstFix1_847759065)    // 2*c2
		tmp10 = z5 - ifastMultiply(z12, fstFix1_082392200) // 2*(c2-c6)
		tmp12 = z5 - ifastMultiply(z10, fstFix2_613125930) // 2*(c2+c6)

		tmp6 = tmp12 - tmp7 // phase 2
		tmp5 = tmp11 - tmp6
		tmp4 = tmp10 - tmp5

		workspace[wsptr+domain.DCTSize*0] = tmp0 + tmp7
		workspace[wsptr+domain.DCTSize*7] = tmp0 - tmp7
		workspace[wsptr+domain.DCTSize*1] = tmp1 + tmp6
		workspace[wsptr+domain.DCTSize*6] = tmp1 - tmp6
		workspace[wsptr+domain.DCTSize*2] = tmp2 + tmp5
		workspace[wsptr+domain.DCTSize*5] = tmp2 - tmp5
		workspace[wsptr+domain.DCTSize*3] = tmp3 + tmp4
		workspace[wsptr+domain.DCTSize*4] = tmp3 - tmp4
	}

	// Pass 2: process rows from work array, store into output array.
	// Descale by factor of 8 (2^3) and undo PASS1_BITS scaling. As in
	// jidctfst.c, the range center and a rounding fudge factor are folded into
	// the DC term so that the range_limit lookup also applies the level shift:
	//   z5 = wsptr[0] + (RANGE_CENTER << (PASS1_BITS+3)) + (1 << (PASS1_BITS+2))
	const bias = int64(domain.RangeCenter<<(ifastPass1Bits+3)) + int64(1<<(ifastPass1Bits+2))
	shift := uint(ifastPass1Bits + 3) // 5

	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		wsptr := ctr * domain.DCTSize
		outptr := outputBuf[ctr][outputCol:]
		_ = outptr[7]
		outIdx := 0

		z5row := workspace[wsptr+0] + bias

		// Check if AC terms are all zero.
		if workspace[wsptr+1] == 0 && workspace[wsptr+2] == 0 &&
			workspace[wsptr+3] == 0 && workspace[wsptr+4] == 0 &&
			workspace[wsptr+5] == 0 && workspace[wsptr+6] == 0 &&
			workspace[wsptr+7] == 0 {
			dcval := rangeLimitGet64(rangeLimit, z5row>>shift)
			outptr[outIdx+0] = dcval
			outptr[outIdx+1] = dcval
			outptr[outIdx+2] = dcval
			outptr[outIdx+3] = dcval
			outptr[outIdx+4] = dcval
			outptr[outIdx+5] = dcval
			outptr[outIdx+6] = dcval
			outptr[outIdx+7] = dcval
			continue
		}

		// Even part
		rtmp10 := z5row + workspace[wsptr+4]
		rtmp11 := z5row - workspace[wsptr+4]

		rtmp13 := workspace[wsptr+2] + workspace[wsptr+6]
		rtmp12 := ifastMultiply(workspace[wsptr+2]-workspace[wsptr+6],
			fstFix1_414213562) - rtmp13 // 2*c4

		rtmp0 := rtmp10 + rtmp13
		rtmp3 := rtmp10 - rtmp13
		rtmp1 := rtmp11 + rtmp12
		rtmp2 := rtmp11 - rtmp12

		// Odd part
		rz13 := workspace[wsptr+5] + workspace[wsptr+3]
		rz10 := workspace[wsptr+5] - workspace[wsptr+3]
		rz11 := workspace[wsptr+1] + workspace[wsptr+7]
		rz12 := workspace[wsptr+1] - workspace[wsptr+7]

		rtmp7 := rz11 + rz13                                 // phase 5
		rtmp11 = ifastMultiply(rz11-rz13, fstFix1_414213562) // 2*c4

		rz5 := ifastMultiply(rz10+rz12, fstFix1_847759065)    // 2*c2
		rtmp10 = rz5 - ifastMultiply(rz12, fstFix1_082392200) // 2*(c2-c6)
		rtmp12 = rz5 - ifastMultiply(rz10, fstFix2_613125930) // 2*(c2+c6)

		rtmp6 := rtmp12 - rtmp7 // phase 2
		rtmp5 := rtmp11 - rtmp6
		rtmp4 := rtmp10 - rtmp5

		// Final output stage: scale down by factor of 8 and range-limit.
		outptr[outIdx+0] = rangeLimitGet64(rangeLimit, (rtmp0+rtmp7)>>shift)
		outptr[outIdx+7] = rangeLimitGet64(rangeLimit, (rtmp0-rtmp7)>>shift)
		outptr[outIdx+1] = rangeLimitGet64(rangeLimit, (rtmp1+rtmp6)>>shift)
		outptr[outIdx+6] = rangeLimitGet64(rangeLimit, (rtmp1-rtmp6)>>shift)
		outptr[outIdx+2] = rangeLimitGet64(rangeLimit, (rtmp2+rtmp5)>>shift)
		outptr[outIdx+5] = rangeLimitGet64(rangeLimit, (rtmp2-rtmp5)>>shift)
		outptr[outIdx+3] = rangeLimitGet64(rangeLimit, (rtmp3+rtmp4)>>shift)
		outptr[outIdx+4] = rangeLimitGet64(rangeLimit, (rtmp3-rtmp4)>>shift)
	}
}
