package domain

import "testing"

func TestChromaNeeded(t *testing.T) {
	cases := []struct {
		jpeg, out ColorSpace
		want      bool
	}{
		{CSYCbCr, CSGrayScale, false},
		{CSBGYCC, CSGrayScale, false},
		{CSGrayScale, CSGrayScale, false},
		{CSRGB, CSGrayScale, true},
		{CSCMYK, CSGrayScale, true},
		{CSYCbCr, CSRGB, true},
		{CSYCCK, CSCMYK, true},
		{CSUnknown, CSGrayScale, false}, // unknown input behaves like YCbCr
	}
	for _, c := range cases {
		if got := ChromaNeeded(c.jpeg, c.out); got != c.want {
			t.Errorf("ChromaNeeded(%v,%v) = %v, want %v", c.jpeg, c.out, got, c.want)
		}
	}
}

func TestNormalizeConversion(t *testing.T) {
	j, o := NormalizeConversion(CSUnknown, CSUnknown)
	if j != CSYCbCr || o != CSRGB {
		t.Fatalf("got %v %v", j, o)
	}
	j, o = NormalizeConversion(CSCMYK, CSYCCK)
	if j != CSCMYK || o != CSYCCK {
		t.Fatalf("known spaces must pass through: %v %v", j, o)
	}
}

func TestConversionSupported(t *testing.T) {
	type c struct {
		n         int
		jpeg, out ColorSpace
		want      bool
	}
	for _, tc := range []c{
		{3, CSYCbCr, CSRGB, true}, {3, CSBGYCC, CSRGB, true}, {3, CSRGB, CSRGB, true},
		{3, CSYCbCr, CSGrayScale, true}, {3, CSRGB, CSGrayScale, true}, {3, CSBGRGB, CSGrayScale, true},
		{3, CSYCbCr, CSYCbCr, true}, {3, CSRGB, CSYCbCr, false},
		{3, CSBGRGB, CSBGRGB, true}, {3, CSRGB, CSBGRGB, false},
		{3, CSBGYCC, CSBGYCC, true}, {3, CSYCbCr, CSBGYCC, false},
		{3, CSYCbCr, CSCMYK, false},
		{4, CSCMYK, CSCMYK, true}, {4, CSYCCK, CSCMYK, true}, {4, CSYCCK, CSYCCK, true},
		{4, CSCMYK, CSYCCK, false}, {4, CSCMYK, CSRGB, true}, {4, CSYCCK, CSGrayScale, true},
		{4, CSCMYK, CSYCbCr, false},
		{1, CSGrayScale, CSGrayScale, true}, {1, CSGrayScale, CSRGB, true}, {1, CSGrayScale, CSCMYK, false},
		{2, CSUnknown, CSUnknown, false}, {5, CSUnknown, CSUnknown, false},
	} {
		if got := ConversionSupported(tc.n, tc.jpeg, tc.out); got != tc.want {
			t.Errorf("ConversionSupported(%d,%v,%v) = %v, want %v", tc.n, tc.jpeg, tc.out, got, tc.want)
		}
	}
}

func TestDefaultOutputColorSpace(t *testing.T) {
	for in, want := range map[ColorSpace]ColorSpace{
		CSGrayScale: CSGrayScale, CSRGB: CSRGB, CSYCbCr: CSRGB, CSBGYCC: CSRGB,
		CSBGRGB: CSBGRGB, CSCMYK: CSCMYK, CSYCCK: CSCMYK,
	} {
		got, ok := DefaultOutputColorSpace(in)
		if !ok || got != want {
			t.Errorf("DefaultOutputColorSpace(%v) = %v,%v want %v", in, got, ok, want)
		}
	}
	if _, ok := DefaultOutputColorSpace(CSUnknown); ok {
		t.Error("unknown color space must have no default")
	}
}

func TestInferJPEGColorSpace(t *testing.T) {
	cases := []struct {
		name           string
		ids            []int
		sawJFIF        bool
		sawAdobe       bool
		adobeTransform uint8
		want           ColorSpace
	}{
		{"gray", []int{1}, false, false, 0, CSGrayScale},
		{"ycbcr_ids", []int{1, 2, 3}, false, true, 0, CSYCbCr},
		{"bgycc_ids", []int{1, 0x22, 0x23}, false, false, 0, CSBGYCC},
		{"rgb_ascii", []int{'R', 'G', 'B'}, true, false, 0, CSRGB},
		{"bgrgb_ascii", []int{'r', 'g', 'b'}, false, false, 0, CSBGRGB},
		{"3comp_jfif", []int{10, 20, 30}, true, true, 0, CSYCbCr},
		{"3comp_adobe_rgb", []int{10, 20, 30}, false, true, 0, CSRGB},
		{"3comp_adobe_ycc", []int{10, 20, 30}, false, true, 1, CSYCbCr},
		{"3comp_default", []int{10, 20, 30}, false, false, 0, CSYCbCr},
		{"4comp_ycck_ids", []int{1, 2, 3, 4}, false, false, 0, CSYCCK},
		{"4comp_cmyk_ascii", []int{'C', 'M', 'Y', 'K'}, false, true, 2, CSCMYK},
		{"4comp_adobe_cmyk", []int{10, 20, 30, 40}, false, true, 0, CSCMYK},
		{"4comp_adobe_ycck", []int{10, 20, 30, 40}, false, true, 2, CSYCCK},
		{"4comp_default", []int{10, 20, 30, 40}, false, false, 0, CSCMYK},
		{"2comp_unknown", []int{1, 2}, false, false, 0, CSUnknown},
		{"0comp_unknown", nil, false, false, 0, CSUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := InferJPEGColorSpace(tc.ids, tc.sawJFIF, tc.sawAdobe, tc.adobeTransform); got != tc.want {
				t.Fatalf("InferJPEGColorSpace(%v, jfif=%v, adobe=%v, t=%d) = %v, want %v",
					tc.ids, tc.sawJFIF, tc.sawAdobe, tc.adobeTransform, got, tc.want)
			}
		})
	}
}
