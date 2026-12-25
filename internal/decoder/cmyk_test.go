package decoder

import (
	"bytes"
	"github.com/dh-kam/djpeg-go/internal/domain"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/marker"
)

func TestUpsampleAndConvertCMYKPassthrough(t *testing.T) {
	dec := newFourComponentDecoder(domain.CSCMYK, domain.CSCMYK)
	dec.componentBuf = [][][]byte{
		{{10, 20}},
		{{30, 40}},
		{{50, 60}},
		{{70, 80}},
	}

	out := make([]byte, 8)
	dec.renderer = dec.stages.NewRenderer(dec.p, rendererOptions{fancyUpsampling: dec.DoFancyUpsampling, disableChromaIDCTScaling: dec.DisableChromaIDCTScaling})
	dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, out)

	want := []byte{10, 30, 50, 70, 20, 40, 60, 80}
	if !bytes.Equal(out, want) {
		t.Fatalf("CMYK output = %v, want %v", out, want)
	}
}

func TestUpsampleAndConvertYCCKToCMYK(t *testing.T) {
	dec := newFourComponentDecoder(domain.CSYCCK, domain.CSCMYK)
	dec.componentBuf = [][][]byte{
		{{128, 128}},
		{{128, 128}},
		{{128, 128}},
		{{17, 18}},
	}

	out := make([]byte, 8)
	dec.renderer = dec.stages.NewRenderer(dec.p, rendererOptions{fancyUpsampling: dec.DoFancyUpsampling, disableChromaIDCTScaling: dec.DisableChromaIDCTScaling})
	dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, out)

	want := []byte{127, 127, 127, 17, 127, 127, 127, 18}
	if !bytes.Equal(out, want) {
		t.Fatalf("YCCK->CMYK output = %v, want %v", out, want)
	}
}

func TestUpsampleAndConvertYCCKToRGB(t *testing.T) {
	dec := newFourComponentDecoder(domain.CSYCCK, domain.CSRGB)
	dec.componentBuf = [][][]byte{
		{{128, 128}},
		{{128, 128}},
		{{128, 128}},
		{{0, 128}},
	}

	out := make([]byte, 6)
	dec.renderer = dec.stages.NewRenderer(dec.p, rendererOptions{fancyUpsampling: dec.DoFancyUpsampling, disableChromaIDCTScaling: dec.DisableChromaIDCTScaling})
	dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, out)

	want := []byte{128, 128, 128, 63, 63, 63}
	if !bytes.Equal(out, want) {
		t.Fatalf("YCCK->RGB output = %v, want %v", out, want)
	}
}

func TestUpsampleAndConvertCMYKToGray(t *testing.T) {
	dec := newFourComponentDecoder(domain.CSCMYK, domain.CSGrayScale)
	dec.componentBuf = [][][]byte{
		{{0, 255}},
		{{255, 0}},
		{{255, 255}},
		{{0, 0}},
	}

	out := make([]byte, 2)
	dec.renderer = dec.stages.NewRenderer(dec.p, rendererOptions{fancyUpsampling: dec.DoFancyUpsampling, disableChromaIDCTScaling: dec.DisableChromaIDCTScaling})
	dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, out)

	want := []byte{76, 150}
	if !bytes.Equal(out, want) {
		t.Fatalf("CMYK->Gray output = %v, want %v", out, want)
	}
}

func TestValidateUnsupportedFourComponentConversion(t *testing.T) {
	dec := newFourComponentDecoder(domain.CSCMYK, domain.CSRGB)
	dec.p.SetOutColorSpace(domain.CSYCCK)
	if err := dec.validateColorConversion(); err == nil {
		t.Fatal("expected unsupported conversion error")
	}
}

func newFourComponentDecoder(jpegCS, outCS domain.ColorSpace) *Decoder {
	outComps := 4
	switch outCS {
	case domain.CSGrayScale:
		outComps = 1
	case domain.CSRGB:
		outComps = 3
	}
	d := &marker.Decompressor{
		ImageWidth:               2,
		ImageHeight:              1,
		OutputWidth:              2,
		OutputHeight:             1,
		NumComponents:            4,
		OutputComponents:         outComps,
		OutColorComponents:       outComps,
		JPEGColorSpace:           jpegCS,
		OutColorSpace:            outCS,
		MaxHSampFactor:           1,
		MaxVSampFactor:           1,
		MinDCTHScaledSize:        1,
		MinDCTVScaledSize:        1,
		DoFancyUpsampling:        true,
		DisableChromaIDCTScaling: true,
		CompInfo:                 make([]marker.ComponentInfo, 4),
	}
	for i := 0; i < 4; i++ {
		d.CompInfo[i] = marker.ComponentInfo{
			ComponentIndex:  i,
			HSampFactor:     1,
			VSampFactor:     1,
			DCHScaledSize:   1,
			DCVScaledSize:   1,
			ComponentNeeded: true,
		}
	}
	dec := &Decoder{
		p:      &markerParser{d: d},
		stages: defaultStages{},
	}
	return dec
}
