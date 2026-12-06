package decoder

import (
	"bufio"
	"io"

	"github.com/dh-kam/djpeg-go/internal/marker"
)

// releaseScanData drops the buffered entropy segment and returns its bytes to
// the memory budget.
func (dec *Decoder) releaseScanData() {
	if dec.scanDataReserved > 0 {
		dec.mem.release(dec.scanDataReserved)
		dec.scanDataReserved = 0
	}
	dec.scanData = nil
}

// readScanData reads the current scan's entropy-coded bytes up to the next
// non-restart marker (such as EOI or SOS) without draining trailing bytes
// beyond the marker.
func (dec *Decoder) readScanData() error {
	dec.releaseScanData()
	if dec.d.Src == nil {
		return marker.ErrSuspension
	}

	initCap := 4096
	if dec.mem.limit > 0 {
		avail := dec.mem.limit - dec.mem.used
		if avail < 0 {
			avail = 0
		}
		if int64(initCap) > avail {
			initCap = int(avail)
		}
	}
	buf := make([]byte, 0, initCap)

	if br, ok := dec.d.Src.(*bufio.Reader); ok {
		var err error
		buf, err = dec.readScanDataBuffered(br, buf)
		if err != nil {
			return err
		}
	} else {
		var err error
		buf, err = dec.readScanDataUnbuffered(buf)
		if err != nil {
			return err
		}
	}

	if err := dec.reserveMemory(int64(len(buf)), "entropy stream"); err != nil {
		return err
	}
	dec.scanData = buf
	dec.scanDataReserved = int64(len(buf))
	return nil
}

func (dec *Decoder) readScanDataBuffered(br *bufio.Reader, buf []byte) ([]byte, error) {
	for {
		chunk, err := br.ReadSlice(0xFF)
		if err == nil {
			// chunk ends with 0xFF; everything before it contains no 0xFF.
			if len(chunk) > 1 {
				if err := dec.mem.checkStream(len(buf) + len(chunk) - 1); err != nil {
					return nil, err
				}
				buf = append(buf, chunk[:len(chunk)-1]...)
			}
			next, berr := br.ReadByte()
			if berr != nil {
				if berr == io.EOF {
					return buf, nil
				}
				return nil, berr
			}
			for next == 0xFF {
				next, berr = br.ReadByte()
				if berr != nil {
					if berr == io.EOF {
						return buf, nil
					}
					return nil, berr
				}
			}
			switch {
			case next == 0x00:
				if err := dec.mem.checkStream(len(buf) + 2); err != nil {
					return nil, err
				}
				buf = append(buf, 0xFF, 0x00)
			case next >= marker.M_RST0 && next <= marker.M_RST7:
				if err := dec.mem.checkStream(len(buf) + 2); err != nil {
					return nil, err
				}
				buf = append(buf, 0xFF, next)
			default:
				dec.d.UnreadMarker = int(next)
				return buf, nil
			}
			continue
		}

		if len(chunk) > 0 {
			if cerr := dec.mem.checkStream(len(buf) + len(chunk)); cerr != nil {
				return nil, cerr
			}
			buf = append(buf, chunk...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return buf, nil
		}
		return nil, err
	}
}

func (dec *Decoder) readScanDataUnbuffered(buf []byte) ([]byte, error) {
	var scratch [1]byte
	for {
		if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return buf, nil
			}
			return nil, err
		}
		c := scratch[0]
		if c != 0xFF {
			if err := dec.mem.checkStream(len(buf) + 1); err != nil {
				return nil, err
			}
			buf = append(buf, c)
			continue
		}

		if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return buf, nil
			}
			return nil, err
		}
		next := scratch[0]
		for next == 0xFF {
			if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
				if err == io.EOF || err == io.ErrUnexpectedEOF {
					return buf, nil
				}
				return nil, err
			}
			next = scratch[0]
		}
		switch {
		case next == 0x00:
			if err := dec.mem.checkStream(len(buf) + 2); err != nil {
				return nil, err
			}
			buf = append(buf, 0xFF, 0x00)
		case next >= marker.M_RST0 && next <= marker.M_RST7:
			if err := dec.mem.checkStream(len(buf) + 2); err != nil {
				return nil, err
			}
			buf = append(buf, 0xFF, next)
		default:
			dec.d.UnreadMarker = int(next)
			return buf, nil
		}
	}
}
