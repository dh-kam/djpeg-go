package output

import (
	"bytes"
	"testing"
)

func FuzzReadColorMap(f *testing.F) {
	f.Add([]byte("P6\n2 1\n255\n\x00\x01\x02\x20\x0a\x23"))
	f.Add([]byte("P3\n1 1\n255\n10 20 30\n"))
	f.Add([]byte("GIF87a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ReadColorMap(bytes.NewReader(data))
	})
}
