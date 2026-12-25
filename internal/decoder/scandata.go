package decoder

import (
	"bufio"
	"io"
	"sync"
)

// JPEG restart marker codes (ITU-T T.81 Table B.1).
const (
	markerRST0         = 0xD0
	markerRST7         = 0xD7
	maxInitScanHint    = 64 << 10
	maxPooledScanBytes = 2 << 20
)

var scanDataPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 16384)
		return &b
	},
}

// releaseScanData drops the buffered entropy segment, returns its bytes to
// the memory budget, and recycles moderately sized backing arrays.
func (dec *Decoder) releaseScanData() {
	if dec.scanDataReserved > 0 {
		dec.mem.release(dec.scanDataReserved)
		dec.scanDataReserved = 0
	}
	if dec.scanDataPoolPtr != nil {
		if cap(dec.scanData) > 0 && cap(dec.scanData) <= maxPooledScanBytes {
			*dec.scanDataPoolPtr = dec.scanData[:0]
			scanDataPool.Put(dec.scanDataPoolPtr)
		}
		dec.scanDataPoolPtr = nil
	}
	dec.scanData = nil
}

// readScanData reads the current scan's entropy-coded bytes up to the next
// non-restart marker (such as EOI or SOS) without draining trailing bytes
// beyond the marker.
func (dec *Decoder) readScanData() error {
	dec.releaseScanData()
	src := dec.p.Source()
	if src == nil {
		return errSuspension
	}

	initCap := 4096
	if hint := dec.p.SourceLenHint(); hint > initCap {
		if hint > maxInitScanHint {
			initCap = maxInitScanHint
		} else {
			initCap = hint
		}
	}
	var (
		buf     []byte
		poolPtr *[]byte
	)
	if dec.mem.limit > 0 {
		avail := dec.mem.limit - dec.mem.used
		if avail < 0 {
			avail = 0
		}
		if int64(initCap) > avail {
			initCap = int(avail)
		}
		buf = make([]byte, 0, initCap)
	} else {
		bp := scanDataPool.Get().(*[]byte)
		if cap(*bp) < initCap {
			*bp = make([]byte, 0, initCap)
		}
		buf = (*bp)[:0]
		poolPtr = bp
	}

	if br, ok := src.(*bufio.Reader); ok {
		var err error
		buf, err = dec.readScanDataBuffered(br, buf)
		if err != nil {
			if poolPtr != nil && cap(buf) <= maxPooledScanBytes {
				*poolPtr = buf[:0]
				scanDataPool.Put(poolPtr)
			}
			return err
		}
	} else {
		var err error
		buf, err = dec.readScanDataUnbuffered(src, buf)
		if err != nil {
			if poolPtr != nil && cap(buf) <= maxPooledScanBytes {
				*poolPtr = buf[:0]
				scanDataPool.Put(poolPtr)
			}
			return err
		}
	}

	if err := dec.reserveMemory(int64(len(buf)), "entropy stream"); err != nil {
		if poolPtr != nil && cap(buf) <= maxPooledScanBytes {
			*poolPtr = buf[:0]
			scanDataPool.Put(poolPtr)
		}
		return err
	}
	dec.scanData = buf
	dec.scanDataPoolPtr = poolPtr
	dec.scanDataReserved = int64(len(buf))
	return nil
}

func (dec *Decoder) readScanDataBuffered(br *bufio.Reader, buf []byte) ([]byte, error) {
	for {
		if err := dec.checkContext(); err != nil {
			return nil, err
		}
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
			case next >= markerRST0 && next <= markerRST7:
				if err := dec.mem.checkStream(len(buf) + 2); err != nil {
					return nil, err
				}
				buf = append(buf, 0xFF, next)
			default:
				dec.p.SetUnreadMarker(int(next))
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

func (dec *Decoder) readScanDataUnbuffered(src io.Reader, buf []byte) ([]byte, error) {
	var scratch [1]byte
	for n := 0; ; n++ {
		if n&255 == 0 {
			if err := dec.checkContext(); err != nil {
				return nil, err
			}
		}
		if _, err := io.ReadFull(src, scratch[:]); err != nil {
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

		if _, err := io.ReadFull(src, scratch[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return buf, nil
			}
			return nil, err
		}
		next := scratch[0]
		for next == 0xFF {
			if _, err := io.ReadFull(src, scratch[:]); err != nil {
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
		case next >= markerRST0 && next <= markerRST7:
			if err := dec.mem.checkStream(len(buf) + 2); err != nil {
				return nil, err
			}
			buf = append(buf, 0xFF, next)
		default:
			dec.p.SetUnreadMarker(int(next))
			return buf, nil
		}
	}
}
