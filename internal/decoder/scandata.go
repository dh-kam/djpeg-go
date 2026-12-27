package decoder

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"sync"
)

// JPEG restart marker codes (ITU-T T.81 Table B.1).
const (
	markerRST0         = 0xD0
	markerRST7         = 0xD7
	maxInitScanHint    = 64 << 10
	maxPooledScanBytes = 2 << 20
	maxScanFillBytes   = 1 << 20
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
	if hint := dec.p.SourceLenHint(); hint > 0 {
		if hint > maxInitScanHint {
			initCap = maxInitScanHint
		} else {
			initCap = hint
		}
	}
	var (
		buf      []byte
		poolPtr  *[]byte
		maxBytes int64 = -1
	)
	if dec.mem.limit > 0 {
		avail := dec.mem.limit - dec.mem.used
		if avail < 0 {
			avail = 0
		}
		maxBytes = avail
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
		buf, err = dec.readScanDataBuffered(br, buf, maxBytes)
		if err != nil {
			if poolPtr != nil && cap(buf) <= maxPooledScanBytes {
				*poolPtr = buf[:0]
				scanDataPool.Put(poolPtr)
			}
			return err
		}
	} else {
		var err error
		buf, err = dec.readScanDataUnbuffered(src, buf, maxBytes)
		if err != nil {
			if poolPtr != nil && cap(buf) <= maxPooledScanBytes {
				*poolPtr = buf[:0]
				scanDataPool.Put(poolPtr)
			}
			return err
		}
	}

	if dec.mem.limit > 0 && cap(buf) > 4096 && cap(buf) > len(buf)*2 {
		trimmed := make([]byte, len(buf))
		copy(trimmed, buf)
		buf = trimmed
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

func (dec *Decoder) maxFillBytes() int64 {
	if dec.mem.limit > 0 && dec.mem.limit < maxScanFillBytes {
		return dec.mem.limit
	}
	return maxScanFillBytes
}

func (dec *Decoder) appendScanSlice(buf []byte, maxBytes int64, src []byte) ([]byte, error) {
	if len(src) == 0 {
		return buf, nil
	}
	maxInt := int64(int(^uint(0) >> 1))
	if int64(len(src)) > maxInt-int64(len(buf)) {
		return nil, fmt.Errorf("%w: entropy stream exceeds maximum slice length", ErrMemoryLimitExceeded)
	}
	need := int64(len(buf)) + int64(len(src))
	if maxBytes >= 0 {
		if need > maxBytes {
			return nil, fmt.Errorf("%w: entropy stream needs at least %d bytes, limit is %d",
				ErrMemoryLimitExceeded, need, dec.mem.limit)
		}
		if int64(cap(buf)) < need {
			newCap := int64(cap(buf)) * 2
			if newCap < 1024 {
				newCap = 1024
			}
			if newCap < need {
				newCap = need
			}
			if newCap > maxBytes {
				newCap = maxBytes
			}
			if newCap > maxInt {
				newCap = maxInt
			}
			grown := make([]byte, len(buf), int(newCap))
			copy(grown, buf)
			buf = grown
		}
	}
	return append(buf, src...), nil
}

func (dec *Decoder) appendScanPair(buf []byte, maxBytes int64, b0, b1 byte) ([]byte, error) {
	if maxBytes < 0 {
		maxInt := int64(int(^uint(0) >> 1))
		if int64(len(buf)) > maxInt-2 {
			return nil, fmt.Errorf("%w: entropy stream exceeds maximum slice length", ErrMemoryLimitExceeded)
		}
		return append(buf, b0, b1), nil
	}
	var pair [2]byte
	pair[0] = b0
	pair[1] = b1
	return dec.appendScanSlice(buf, maxBytes, pair[:])
}

func (dec *Decoder) readScanDataBuffered(br *bufio.Reader, buf []byte, maxBytes int64) ([]byte, error) {
	maxFill := dec.maxFillBytes()
	var skippedFF int64
	for {
		if err := dec.checkContext(); err != nil {
			return nil, err
		}
		n := br.Buffered()
		if n == 0 {
			_, err := br.Peek(1)
			n = br.Buffered()
			if n == 0 {
				if err == io.EOF {
					return buf, nil
				}
				return nil, err
			}
		}
		avail, err := br.Peek(n)
		if len(avail) == 0 {
			if err == io.EOF {
				return buf, nil
			}
			return nil, err
		}

		pos := 0
		for pos < len(avail) {
			idx := bytes.IndexByte(avail[pos:], 0xFF)
			if idx < 0 {
				var aerr error
				buf, aerr = dec.appendScanSlice(buf, maxBytes, avail[pos:])
				if aerr != nil {
					_, _ = br.Discard(pos)
					return nil, aerr
				}
				pos = len(avail)
				break
			}
			if idx > 0 {
				var aerr error
				buf, aerr = dec.appendScanSlice(buf, maxBytes, avail[pos:pos+idx])
				if aerr != nil {
					_, _ = br.Discard(pos)
					return nil, aerr
				}
				pos += idx
			}
			pos++ // consume the 0xFF

			for pos < len(avail) && avail[pos] == 0xFF {
				pos++
				skippedFF++
				if skippedFF&255 == 0 {
					if cerr := dec.checkContext(); cerr != nil {
						_, _ = br.Discard(pos)
						return nil, cerr
					}
				}
				if skippedFF > maxFill {
					_, _ = br.Discard(pos)
					return nil, fmt.Errorf("%w: excessive 0xFF fill bytes in entropy stream", ErrMemoryLimitExceeded)
				}
			}

			if pos == len(avail) {
				// 0xFF sits right on the bufio window boundary; resolve via ReadByte.
				_, _ = br.Discard(pos)
				pos = 0
				next, berr := br.ReadByte()
				if berr != nil {
					if berr == io.EOF {
						return buf, nil
					}
					return nil, berr
				}
				for next == 0xFF {
					skippedFF++
					if skippedFF&255 == 0 {
						if cerr := dec.checkContext(); cerr != nil {
							return nil, cerr
						}
					}
					if skippedFF > maxFill {
						return nil, fmt.Errorf("%w: excessive 0xFF fill bytes in entropy stream", ErrMemoryLimitExceeded)
					}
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
					var aerr error
					buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, 0x00)
					if aerr != nil {
						return nil, aerr
					}
				case next >= markerRST0 && next <= markerRST7:
					var aerr error
					buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, next)
					if aerr != nil {
						return nil, aerr
					}
				default:
					dec.p.SetUnreadMarker(int(next))
					return buf, nil
				}
				break
			}

			next := avail[pos]
			pos++
			switch {
			case next == 0x00:
				var aerr error
				buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, 0x00)
				if aerr != nil {
					_, _ = br.Discard(pos)
					return nil, aerr
				}
			case next >= markerRST0 && next <= markerRST7:
				var aerr error
				buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, next)
				if aerr != nil {
					_, _ = br.Discard(pos)
					return nil, aerr
				}
			default:
				_, _ = br.Discard(pos)
				dec.p.SetUnreadMarker(int(next))
				return buf, nil
			}
		}
		if pos > 0 {
			_, _ = br.Discard(pos)
		}
	}
}

func (dec *Decoder) readScanDataUnbuffered(src io.Reader, buf []byte, maxBytes int64) ([]byte, error) {
	maxFill := dec.maxFillBytes()
	var skippedFF int64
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
			var aerr error
			buf, aerr = dec.appendScanSlice(buf, maxBytes, scratch[:])
			if aerr != nil {
				return nil, aerr
			}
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
			skippedFF++
			if skippedFF&255 == 0 {
				if cerr := dec.checkContext(); cerr != nil {
					return nil, cerr
				}
			}
			if skippedFF > maxFill {
				return nil, fmt.Errorf("%w: excessive 0xFF fill bytes in entropy stream", ErrMemoryLimitExceeded)
			}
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
			var aerr error
			buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, 0x00)
			if aerr != nil {
				return nil, aerr
			}
		case next >= markerRST0 && next <= markerRST7:
			var aerr error
			buf, aerr = dec.appendScanPair(buf, maxBytes, 0xFF, next)
			if aerr != nil {
				return nil, aerr
			}
		default:
			dec.p.SetUnreadMarker(int(next))
			return buf, nil
		}
	}
}
