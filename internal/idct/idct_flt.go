package idct

import "github.com/dh-kam/djpeg-go/internal/domain"

// Floating-point IDCT implementation.
// Ported from jidctflt.c (IJG libjpeg 9f).
//
// This implementation should be more accurate than either of the integer
// IDCT implementations. However, it may not give the same results on all
// machines because of differences in roundoff behavior.
//
// Based on the Arai, Agui, and Nakajima (AA&N) algorithm for scaled DCT.
// With floating-point arithmetic, the scaled quantization values are exact,
// so the AA&N method's primary disadvantage (imprecise fixed-point scaling)
// is avoided.

// IDCTFloatImpl performs dequantization and inverse DCT on one block
// of coefficients using the floating-point method.
// Ported from jpeg_idct_float in jidctflt.c.
func IDCTFloatImpl(coefBlock []domain.JCOEF, quantptr *FloatMultTable,
	outputBuf []domain.BlockRow, outputCol int, rangeLimit *RangeLimitTable) {

	if len(coefBlock) < domain.DCTSize2 || quantptr == nil || rangeLimit == nil ||
		len(outputBuf) < domain.DCTSize || outputCol < 0 {
		return
	}
	_ = coefBlock[domain.DCTSize2-1]
	_ = outputBuf[domain.DCTSize-1]

	var workspace [domain.DCTSize2]float64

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
			dcval := float64(coefBlock[inptr+domain.DCTSize*0]) * quantptr[domain.DCTSize*0+ctr]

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
		tmp0 := float64(coefBlock[inptr+domain.DCTSize*0]) * quantptr[domain.DCTSize*0+ctr]
		tmp1 := float64(coefBlock[inptr+domain.DCTSize*2]) * quantptr[domain.DCTSize*2+ctr]
		tmp2 := float64(coefBlock[inptr+domain.DCTSize*4]) * quantptr[domain.DCTSize*4+ctr]
		tmp3 := float64(coefBlock[inptr+domain.DCTSize*6]) * quantptr[domain.DCTSize*6+ctr]

		tmp10 := tmp0 + tmp2 // phase 3
		tmp11 := tmp0 - tmp2

		tmp13 := tmp1 + tmp3                     // phases 5-3
		tmp12 := (tmp1-tmp3)*1.414213562 - tmp13 // 2*c4

		tmp0 = tmp10 + tmp13 // phase 2
		tmp3 = tmp10 - tmp13
		tmp1 = tmp11 + tmp12
		tmp2 = tmp11 - tmp12

		// Odd part
		tmp4 := float64(coefBlock[inptr+domain.DCTSize*1]) * quantptr[domain.DCTSize*1+ctr]
		tmp5 := float64(coefBlock[inptr+domain.DCTSize*3]) * quantptr[domain.DCTSize*3+ctr]
		tmp6 := float64(coefBlock[inptr+domain.DCTSize*5]) * quantptr[domain.DCTSize*5+ctr]
		tmp7 := float64(coefBlock[inptr+domain.DCTSize*7]) * quantptr[domain.DCTSize*7+ctr]

		z13 := tmp6 + tmp5 // phase 6
		z10 := tmp6 - tmp5
		z11 := tmp4 + tmp7
		z12 := tmp4 - tmp7

		tmp7 = z11 + z13                  // phase 5
		tmp11 = (z11 - z13) * 1.414213562 // 2*c4

		z5 := (z10 + z12) * 1.847759065 // 2*c2
		tmp10 = z5 - z12*1.082392200    // 2*(c2-c6)
		tmp12 = z5 - z10*2.613125930    // 2*(c2+c6)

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

	// Pass 2: process rows from work array, store into output array. As in
	// jidctflt.c the range center and a 0.5 rounding term are folded into the
	// DC term, so the range_limit lookup also applies the level shift.
	for ctr := 0; ctr < domain.DCTSize; ctr++ {
		if outputCol > len(outputBuf[ctr])-domain.DCTSize {
			return
		}
		wsptr := ctr * domain.DCTSize
		outptr := outputBuf[ctr][outputCol:]
		_ = outptr[7]
		outIdx := 0

		// Even part
		fz5row := workspace[wsptr+0] + (float64(domain.RangeCenter) + 0.5)
		ftmp10 := fz5row + workspace[wsptr+4]
		ftmp11 := fz5row - workspace[wsptr+4]

		ftmp13 := workspace[wsptr+2] + workspace[wsptr+6]
		ftmp12 := (workspace[wsptr+2]-workspace[wsptr+6])*1.414213562 - ftmp13 // 2*c4

		ftmp0 := ftmp10 + ftmp13
		ftmp3 := ftmp10 - ftmp13
		ftmp1 := ftmp11 + ftmp12
		ftmp2 := ftmp11 - ftmp12

		// Odd part
		fz13 := workspace[wsptr+5] + workspace[wsptr+3]
		fz10 := workspace[wsptr+5] - workspace[wsptr+3]
		fz11 := workspace[wsptr+1] + workspace[wsptr+7]
		fz12 := workspace[wsptr+1] - workspace[wsptr+7]

		ftmp7 := fz11 + fz13                 // phase 5
		ftmp11 = (fz11 - fz13) * 1.414213562 // 2*c4

		fz5 := (fz10 + fz12) * 1.847759065 // 2*c2
		ftmp10 = fz5 - fz12*1.082392200    // 2*(c2-c6)
		ftmp12 = fz5 - fz10*2.613125930    // 2*(c2+c6)

		ftmp6 := ftmp12 - ftmp7 // phase 2
		ftmp5 := ftmp11 - ftmp6
		ftmp4 := ftmp10 - ftmp5

		// Final output stage: float->int conversion and range-limit
		outptr[outIdx+0] = rangeLimitFloat(rangeLimit, ftmp0+ftmp7)
		outptr[outIdx+7] = rangeLimitFloat(rangeLimit, ftmp0-ftmp7)
		outptr[outIdx+1] = rangeLimitFloat(rangeLimit, ftmp1+ftmp6)
		outptr[outIdx+6] = rangeLimitFloat(rangeLimit, ftmp1-ftmp6)
		outptr[outIdx+2] = rangeLimitFloat(rangeLimit, ftmp2+ftmp5)
		outptr[outIdx+5] = rangeLimitFloat(rangeLimit, ftmp2-ftmp5)
		outptr[outIdx+3] = rangeLimitFloat(rangeLimit, ftmp3+ftmp4)
		outptr[outIdx+4] = rangeLimitFloat(rangeLimit, ftmp3-ftmp4)
	}
}
