package idct

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"math"
)

const (
	fix16_0_071888074 int64 = 589
	fix16_0_138617169 int64 = 1136
	fix16_0_275899379 int64 = 2260
	fix16_0_410524528 int64 = 3363
	fix16_0_509795579 int64 = 4176
	fix16_0_541196100 int64 = 4433
	fix16_0_601344887 int64 = 4926
	fix16_0_666655658 int64 = 5461
	fix16_0_766367282 int64 = 6278
	fix16_0_897167586 int64 = 7350
	fix16_0_899976223 int64 = 7373
	fix16_1_065388962 int64 = 8728
	fix16_1_093201867 int64 = 8956
	fix16_1_125726048 int64 = 9222
	fix16_1_247225013 int64 = 10217
	fix16_1_306562965 int64 = 10703
	fix16_1_353318001 int64 = 11086
	fix16_1_387039845 int64 = 11363
	fix16_1_407403738 int64 = 11529
	fix16_1_835730603 int64 = 15038
	fix16_1_971951411 int64 = 16154
	fix16_2_286341144 int64 = 18730
	fix16_2_562915447 int64 = 20995
	fix16_3_141271809 int64 = 25733
)

// scaledCosBasis[n][out][k] holds c_k * cos((2*out+1)*k*pi / (2*n)) for n=1..16.
var scaledCosBasis [17][16][domain.DCTSize]float64

func init() {
	const invSqrt2 = 0.7071067811865476
	for n := 1; n <= 16; n++ {
		denom := 2 * float64(n)
		maxFreq := n
		if maxFreq > domain.DCTSize {
			maxFreq = domain.DCTSize
		}
		for out := 0; out < n; out++ {
			for k := 0; k < maxFreq; k++ {
				ck := 1.0
				if k == 0 {
					ck = invSqrt2
				}
				scaledCosBasis[n][out][k] = ck * math.Cos(float64(2*out+1)*float64(k)*math.Pi/denom)
			}
		}
	}
}

// IDCTScaledISlowImpl performs separable ISLOW dequantization plus scaled
// inverse DCT for block sizes that do not have a dedicated IJG kernel.
// Frequencies above min(8, outputDim) are truncated per the JPEG scaled IDCT
// definition so downscaled transforms do not alias high AC frequencies.
func IDCTScaledISlowImpl(coefBlock []domain.JCOEF, quantptr *ISlowMultTable, outputBuf []domain.BlockRow, outputCol, outputRows, outputCols int, rangeLimit *RangeLimitTable) {
	if outputRows <= 0 || outputCols <= 0 || len(coefBlock) < domain.DCTSize2 ||
		quantptr == nil || rangeLimit == nil || len(outputBuf) < outputRows || outputCol < 0 {
		return
	}
	for outY := 0; outY < outputRows; outY++ {
		if outputCol > len(outputBuf[outY])-outputCols {
			return
		}
	}
	maxV := outputRows
	if maxV > domain.DCTSize {
		maxV = domain.DCTSize
	}
	maxU := outputCols
	if maxU > domain.DCTSize {
		maxU = domain.DCTSize
	}

	var dequant [domain.DCTSize2]float64
	for v := 0; v < maxV; v++ {
		base := v * domain.DCTSize
		for u := 0; u < maxU; u++ {
			dequant[base+u] = float64(coefBlock[base+u]) * float64(quantptr[base+u])
		}
	}

	if outputRows <= 16 && outputCols <= 16 {
		basisY := &scaledCosBasis[outputRows]
		basisX := &scaledCosBasis[outputCols]

		// Pass 1: 1D vertical transform over columns u = 0..maxU-1.
		var colOut [16][domain.DCTSize]float64
		for outY := 0; outY < outputRows; outY++ {
			by := &basisY[outY]
			for u := 0; u < maxU; u++ {
				sum := 0.0
				for v := 0; v < maxV; v++ {
					sum += dequant[v*domain.DCTSize+u] * by[v]
				}
				colOut[outY][u] = sum
			}
		}

		// Pass 2: 1D horizontal transform over rows outY = 0..outputRows-1.
		for outY := 0; outY < outputRows; outY++ {
			outptr := outputBuf[outY]
			row := &colOut[outY]
			for outX := 0; outX < outputCols; outX++ {
				bx := &basisX[outX]
				sum := 0.0
				for u := 0; u < maxU; u++ {
					sum += row[u] * bx[u]
				}
				outptr[outputCol+outX] = rangeLimitFloat(rangeLimit, math.Round(sum/4)+float64(domain.RangeCenter))
			}
		}
		return
	}

	// Fallback for non-standard output sizes > 16.
	const invSqrt2 = 0.7071067811865476
	rowDenom := 2 * float64(outputRows)
	colDenom := 2 * float64(outputCols)
	basisX := make([][domain.DCTSize]float64, outputCols)
	for outX := 0; outX < outputCols; outX++ {
		for u := 0; u < maxU; u++ {
			cu := 1.0
			if u == 0 {
				cu = invSqrt2
			}
			basisX[outX][u] = cu * math.Cos(float64(2*outX+1)*float64(u)*math.Pi/colDenom)
		}
	}
	var row [domain.DCTSize]float64
	for outY := 0; outY < outputRows; outY++ {
		var by [domain.DCTSize]float64
		for v := 0; v < maxV; v++ {
			cv := 1.0
			if v == 0 {
				cv = invSqrt2
			}
			by[v] = cv * math.Cos(float64(2*outY+1)*float64(v)*math.Pi/rowDenom)
		}
		for u := 0; u < maxU; u++ {
			sum := 0.0
			for v := 0; v < maxV; v++ {
				sum += dequant[v*domain.DCTSize+u] * by[v]
			}
			row[u] = sum
		}
		outptr := outputBuf[outY]
		for outX := 0; outX < outputCols; outX++ {
			sum := 0.0
			for u := 0; u < maxU; u++ {
				sum += row[u] * basisX[outX][u]
			}
			outptr[outputCol+outX] = rangeLimitFloat(rangeLimit, math.Round(sum/4)+float64(domain.RangeCenter))
		}
	}
}

// IDCT16x16Impl performs IJG's 16x16 scaled ISLOW IDCT.
func IDCT16x16Impl(coefBlock []domain.JCOEF, quantptr *ISlowMultTable, outputBuf []domain.BlockRow, outputCol int, rangeLimit *RangeLimitTable) {
	if len(coefBlock) < domain.DCTSize2 || quantptr == nil || rangeLimit == nil ||
		len(outputBuf) < 16 || outputCol < 0 {
		return
	}
	_ = coefBlock[domain.DCTSize2-1]
	_ = outputBuf[15]

	var workspace [8 * 16]int64

	const (
		pass1Shift = islowConstBits - islowPass1Bits
		pass2Shift = islowConstBits + islowPass1Bits + 3
	)

	for ctr := 0; ctr < 8; ctr++ {
		inptr := ctr
		wsptr := ctr

		// Shortcut when all AC terms in this column are zero.
		if coefBlock[inptr+domain.DCTSize*1] == 0 &&
			coefBlock[inptr+domain.DCTSize*2] == 0 &&
			coefBlock[inptr+domain.DCTSize*3] == 0 &&
			coefBlock[inptr+domain.DCTSize*4] == 0 &&
			coefBlock[inptr+domain.DCTSize*5] == 0 &&
			coefBlock[inptr+domain.DCTSize*6] == 0 &&
			coefBlock[inptr+domain.DCTSize*7] == 0 {
			dcval := (int64(coefBlock[inptr]) * int64(quantptr[ctr])) << islowPass1Bits
			workspace[wsptr+8*0] = dcval
			workspace[wsptr+8*1] = dcval
			workspace[wsptr+8*2] = dcval
			workspace[wsptr+8*3] = dcval
			workspace[wsptr+8*4] = dcval
			workspace[wsptr+8*5] = dcval
			workspace[wsptr+8*6] = dcval
			workspace[wsptr+8*7] = dcval
			workspace[wsptr+8*8] = dcval
			workspace[wsptr+8*9] = dcval
			workspace[wsptr+8*10] = dcval
			workspace[wsptr+8*11] = dcval
			workspace[wsptr+8*12] = dcval
			workspace[wsptr+8*13] = dcval
			workspace[wsptr+8*14] = dcval
			workspace[wsptr+8*15] = dcval
			continue
		}

		tmp0 := int64(coefBlock[inptr+domain.DCTSize*0]) * int64(quantptr[domain.DCTSize*0+ctr])
		tmp0 <<= islowConstBits
		tmp0 += int64(1) << (islowConstBits - islowPass1Bits - 1)

		z1 := int64(coefBlock[inptr+domain.DCTSize*4]) * int64(quantptr[domain.DCTSize*4+ctr])
		tmp1 := z1 * fix16_1_306562965
		tmp2 := z1 * fix16_0_541196100

		tmp10 := tmp0 + tmp1
		tmp11 := tmp0 - tmp1
		tmp12 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2

		z1 = int64(coefBlock[inptr+domain.DCTSize*2]) * int64(quantptr[domain.DCTSize*2+ctr])
		z2 := int64(coefBlock[inptr+domain.DCTSize*6]) * int64(quantptr[domain.DCTSize*6+ctr])
		z3 := z1 - z2
		z4 := z3 * fix16_0_275899379
		z3 = z3 * fix16_1_387039845

		tmp0 = z3 + z2*fix16_2_562915447
		tmp1 = z4 + z1*fix16_0_899976223
		tmp2 = z3 - z1*fix16_0_601344887
		tmp3 := z4 - z2*fix16_0_509795579

		tmp20 := tmp10 + tmp0
		tmp27 := tmp10 - tmp0
		tmp21 := tmp12 + tmp1
		tmp26 := tmp12 - tmp1
		tmp22 := tmp13 + tmp2
		tmp25 := tmp13 - tmp2
		tmp23 := tmp11 + tmp3
		tmp24 := tmp11 - tmp3

		z1 = int64(coefBlock[inptr+domain.DCTSize*1]) * int64(quantptr[domain.DCTSize*1+ctr])
		z2 = int64(coefBlock[inptr+domain.DCTSize*3]) * int64(quantptr[domain.DCTSize*3+ctr])
		z3 = int64(coefBlock[inptr+domain.DCTSize*5]) * int64(quantptr[domain.DCTSize*5+ctr])
		z4 = int64(coefBlock[inptr+domain.DCTSize*7]) * int64(quantptr[domain.DCTSize*7+ctr])

		tmp11 = z1 + z3

		tmp1 = (z1 + z2) * fix16_1_353318001
		tmp2 = tmp11 * fix16_1_247225013
		tmp3 = (z1 + z4) * fix16_1_093201867
		tmp10 = (z1 - z4) * fix16_0_897167586
		tmp11 = tmp11 * fix16_0_666655658
		tmp12 = (z1 - z2) * fix16_0_410524528
		tmp0 = tmp1 + tmp2 + tmp3 - z1*fix16_2_286341144
		tmp13 = tmp10 + tmp11 + tmp12 - z1*fix16_1_835730603
		z1 = (z2 + z3) * fix16_0_138617169
		tmp1 += z1 + z2*fix16_0_071888074
		tmp2 += z1 - z3*fix16_1_125726048
		z1 = (z3 - z2) * fix16_1_407403738
		tmp11 += z1 - z3*fix16_0_766367282
		tmp12 += z1 + z2*fix16_1_971951411
		z2 += z4
		z1 = z2 * (-fix16_0_666655658)
		tmp1 += z1
		tmp3 += z1 + z4*fix16_1_065388962
		z2 = z2 * (-fix16_1_247225013)
		tmp10 += z2 + z4*fix16_3_141271809
		tmp12 += z2
		z2 = (z3 + z4) * (-fix16_1_353318001)
		tmp2 += z2
		tmp3 += z2
		z2 = (z4 - z3) * fix16_0_410524528
		tmp10 += z2
		tmp11 += z2

		workspace[wsptr+8*0] = (tmp20 + tmp0) >> pass1Shift
		workspace[wsptr+8*15] = (tmp20 - tmp0) >> pass1Shift
		workspace[wsptr+8*1] = (tmp21 + tmp1) >> pass1Shift
		workspace[wsptr+8*14] = (tmp21 - tmp1) >> pass1Shift
		workspace[wsptr+8*2] = (tmp22 + tmp2) >> pass1Shift
		workspace[wsptr+8*13] = (tmp22 - tmp2) >> pass1Shift
		workspace[wsptr+8*3] = (tmp23 + tmp3) >> pass1Shift
		workspace[wsptr+8*12] = (tmp23 - tmp3) >> pass1Shift
		workspace[wsptr+8*4] = (tmp24 + tmp10) >> pass1Shift
		workspace[wsptr+8*11] = (tmp24 - tmp10) >> pass1Shift
		workspace[wsptr+8*5] = (tmp25 + tmp11) >> pass1Shift
		workspace[wsptr+8*10] = (tmp25 - tmp11) >> pass1Shift
		workspace[wsptr+8*6] = (tmp26 + tmp12) >> pass1Shift
		workspace[wsptr+8*9] = (tmp26 - tmp12) >> pass1Shift
		workspace[wsptr+8*7] = (tmp27 + tmp13) >> pass1Shift
		workspace[wsptr+8*8] = (tmp27 - tmp13) >> pass1Shift
	}

	for ctr := 0; ctr < 16; ctr++ {
		if outputCol > len(outputBuf[ctr])-16 {
			return
		}
		wsptr := ctr * 8
		outptr := outputBuf[ctr][outputCol:]
		_ = outptr[15]

		dcBase := workspace[wsptr] +
			((int64(domain.RangeCenter) << (islowPass1Bits + 3)) +
				(int64(1) << (islowPass1Bits + 2)))

		if workspace[wsptr+1] == 0 && workspace[wsptr+2] == 0 &&
			workspace[wsptr+3] == 0 && workspace[wsptr+4] == 0 &&
			workspace[wsptr+5] == 0 && workspace[wsptr+6] == 0 &&
			workspace[wsptr+7] == 0 {
			dcval := rangeLimitGet64(rangeLimit, dcBase>>(islowPass1Bits+3))
			outptr[0] = dcval
			outptr[1] = dcval
			outptr[2] = dcval
			outptr[3] = dcval
			outptr[4] = dcval
			outptr[5] = dcval
			outptr[6] = dcval
			outptr[7] = dcval
			outptr[8] = dcval
			outptr[9] = dcval
			outptr[10] = dcval
			outptr[11] = dcval
			outptr[12] = dcval
			outptr[13] = dcval
			outptr[14] = dcval
			outptr[15] = dcval
			continue
		}

		tmp0 := dcBase << islowConstBits

		z1 := workspace[wsptr+4]
		tmp1 := z1 * fix16_1_306562965
		tmp2 := z1 * fix16_0_541196100

		tmp10 := tmp0 + tmp1
		tmp11 := tmp0 - tmp1
		tmp12 := tmp0 + tmp2
		tmp13 := tmp0 - tmp2

		z1 = workspace[wsptr+2]
		z2 := workspace[wsptr+6]
		z3 := z1 - z2
		z4 := z3 * fix16_0_275899379
		z3 = z3 * fix16_1_387039845

		tmp0 = z3 + z2*fix16_2_562915447
		tmp1 = z4 + z1*fix16_0_899976223
		tmp2 = z3 - z1*fix16_0_601344887
		tmp3 := z4 - z2*fix16_0_509795579

		tmp20 := tmp10 + tmp0
		tmp27 := tmp10 - tmp0
		tmp21 := tmp12 + tmp1
		tmp26 := tmp12 - tmp1
		tmp22 := tmp13 + tmp2
		tmp25 := tmp13 - tmp2
		tmp23 := tmp11 + tmp3
		tmp24 := tmp11 - tmp3

		z1 = workspace[wsptr+1]
		z2 = workspace[wsptr+3]
		z3 = workspace[wsptr+5]
		z4 = workspace[wsptr+7]

		tmp11 = z1 + z3

		tmp1 = (z1 + z2) * fix16_1_353318001
		tmp2 = tmp11 * fix16_1_247225013
		tmp3 = (z1 + z4) * fix16_1_093201867
		tmp10 = (z1 - z4) * fix16_0_897167586
		tmp11 = tmp11 * fix16_0_666655658
		tmp12 = (z1 - z2) * fix16_0_410524528
		tmp0 = tmp1 + tmp2 + tmp3 - z1*fix16_2_286341144
		tmp13 = tmp10 + tmp11 + tmp12 - z1*fix16_1_835730603
		z1 = (z2 + z3) * fix16_0_138617169
		tmp1 += z1 + z2*fix16_0_071888074
		tmp2 += z1 - z3*fix16_1_125726048
		z1 = (z3 - z2) * fix16_1_407403738
		tmp11 += z1 - z3*fix16_0_766367282
		tmp12 += z1 + z2*fix16_1_971951411
		z2 += z4
		z1 = z2 * (-fix16_0_666655658)
		tmp1 += z1
		tmp3 += z1 + z4*fix16_1_065388962
		z2 = z2 * (-fix16_1_247225013)
		tmp10 += z2 + z4*fix16_3_141271809
		tmp12 += z2
		z2 = (z3 + z4) * (-fix16_1_353318001)
		tmp2 += z2
		tmp3 += z2
		z2 = (z4 - z3) * fix16_0_410524528
		tmp10 += z2
		tmp11 += z2

		outptr[0] = rangeLimitGet64(rangeLimit, (tmp20+tmp0)>>pass2Shift)
		outptr[15] = rangeLimitGet64(rangeLimit, (tmp20-tmp0)>>pass2Shift)
		outptr[1] = rangeLimitGet64(rangeLimit, (tmp21+tmp1)>>pass2Shift)
		outptr[14] = rangeLimitGet64(rangeLimit, (tmp21-tmp1)>>pass2Shift)
		outptr[2] = rangeLimitGet64(rangeLimit, (tmp22+tmp2)>>pass2Shift)
		outptr[13] = rangeLimitGet64(rangeLimit, (tmp22-tmp2)>>pass2Shift)
		outptr[3] = rangeLimitGet64(rangeLimit, (tmp23+tmp3)>>pass2Shift)
		outptr[12] = rangeLimitGet64(rangeLimit, (tmp23-tmp3)>>pass2Shift)
		outptr[4] = rangeLimitGet64(rangeLimit, (tmp24+tmp10)>>pass2Shift)
		outptr[11] = rangeLimitGet64(rangeLimit, (tmp24-tmp10)>>pass2Shift)
		outptr[5] = rangeLimitGet64(rangeLimit, (tmp25+tmp11)>>pass2Shift)
		outptr[10] = rangeLimitGet64(rangeLimit, (tmp25-tmp11)>>pass2Shift)
		outptr[6] = rangeLimitGet64(rangeLimit, (tmp26+tmp12)>>pass2Shift)
		outptr[9] = rangeLimitGet64(rangeLimit, (tmp26-tmp12)>>pass2Shift)
		outptr[7] = rangeLimitGet64(rangeLimit, (tmp27+tmp13)>>pass2Shift)
		outptr[8] = rangeLimitGet64(rangeLimit, (tmp27-tmp13)>>pass2Shift)
	}
}
