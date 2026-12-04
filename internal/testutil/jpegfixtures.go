package testutil

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TinyCMYKJPEGBase64 is a 4x1 four-component Adobe JPEG.
const TinyCMYKJPEGBase64 = "/9j/4AAQSkZJRgABAQAAAAAAAAD/7gAOQWRvYmUAZAAAAAAC/9sAQwADAgICAgIDAgICAwMDAwQGBAQEBAQIBgYFBgkICgoJCAkJCgwPDAoLDgsJCQ0RDQ4PEBAREAoMEhMSEBMPEBAQ/9sAQwEDAwMEAwQIBAQIEAsJCxAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQ/8AAFAgAAQAEBAERAAIRAQMRAQQRAP/EABUAAQEAAAAAAAAAAAAAAAAAAAcJ/8QAGhAAAQUBAAAAAAAAAAAAAAAAAAMFCDeEtP/EABUBAQEAAAAAAAAAAAAAAAAAAAYI/8QAHxEAAAMJAAAAAAAAAAAAAAAAAAIEBQcINjeChLO0/9oADgQBAAIRAxEEAAA/ADmQlvv+XlSAzypoVWayCqYJaEsLK7FAqmf/2Q=="

// ReadTestdata reads a file below tests/testdata regardless of the calling
// package's working directory.
func ReadTestdata(tb testing.TB, rel string) []byte {
	tb.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		tb.Fatal("cannot locate testutil source")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	data, err := os.ReadFile(filepath.Join(root, "tests", "testdata", rel))
	if err != nil {
		tb.Fatal(err)
	}
	return data
}

// AdobeCMYKJPEG returns the embedded 4x1 CMYK JPEG with the Adobe APP14
// transform byte and the four component IDs replaced.
func AdobeCMYKJPEG(tb testing.TB, transform byte, ids [4]byte) []byte {
	tb.Helper()
	data, err := base64.StdEncoding.DecodeString(TinyCMYKJPEGBase64)
	if err != nil {
		tb.Fatal(err)
	}
	adobe := bytes.Index(data, []byte("Adobe"))
	if adobe < 0 {
		tb.Fatal("fixture has no Adobe marker")
	}
	data[adobe+11] = transform
	for pos := 2; pos+4 <= len(data); {
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		marker := data[pos]
		pos++
		length := int(data[pos])<<8 | int(data[pos+1])
		switch marker {
		case 0xc0:
			for i, id := range ids {
				data[pos+8+i*3] = id
			}
		case 0xda:
			for i, id := range ids {
				data[pos+3+i*2] = id
			}
			return data
		}
		pos += length
	}
	tb.Fatal("no SOS in fixture")
	return nil
}
