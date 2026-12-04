package decoder

import (
	"io"

	"github.com/dh-kam/djpeg-go/internal/marker"
)

func (dec *Decoder) readAllScanData() error {
	capHint := 0
	if r, ok := dec.d.Src.(interface{ Len() int }); ok {
		capHint = r.Len()
	}
	buf := make([]byte, 0, capHint)
	readBuf := make([]byte, 8192)
	for {
		n, err := io.ReadFull(dec.d.Src, readBuf)
		if n > 0 {
			if err := dec.mem.checkStream(len(buf) + n); err != nil {
				return err
			}
			buf = append(buf, readBuf[:n]...)
		}
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			return err
		}
	}
	end := len(buf)
	i := 0
	for i < len(buf) {
		if buf[i] == 0xFF {
			if i+1 >= len(buf) {
				end = i
				break
			}
			next := buf[i+1]
			if next == 0x00 {
				i += 2
				continue
			}
			if next >= marker.M_RST0 && next <= marker.M_RST7 {
				i += 2
				continue
			}
			if next == 0xFF {
				i++
				continue
			}
			end = i
			break
		}
		i++
	}
	dec.scanData = buf[:end]
	if err := dec.reserveMemory(int64(len(dec.scanData)), "entropy stream"); err != nil {
		return err
	}
	return nil
}

func (dec *Decoder) readScanDataToMarker() error {
	buf := make([]byte, 0, 8192)
	var scratch [1]byte
	for {
		if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				dec.scanData = buf
				return nil
			}
			return err
		}
		c := scratch[0]
		if c != 0xFF {
			var err error
			buf, err = dec.appendScanDataByte(buf, c)
			if err != nil {
				return err
			}
			continue
		}

		if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				buf, err = dec.appendScanDataByte(buf, 0xFF)
				if err != nil {
					return err
				}
				dec.scanData = buf
				return nil
			}
			return err
		}
		next := scratch[0]
		for next == 0xFF {
			if _, err := io.ReadFull(dec.d.Src, scratch[:]); err != nil {
				if err == io.EOF || err == io.ErrUnexpectedEOF {
					dec.scanData = buf
					return nil
				}
				return err
			}
			next = scratch[0]
		}
		switch {
		case next == 0x00:
			var err error
			buf, err = dec.appendScanDataBytes(buf, 0xFF, 0x00)
			if err != nil {
				return err
			}
		case next >= marker.M_RST0 && next <= marker.M_RST7:
			var err error
			buf, err = dec.appendScanDataBytes(buf, 0xFF, next)
			if err != nil {
				return err
			}
		default:
			dec.d.UnreadMarker = int(next)
			dec.scanData = buf
			return nil
		}
	}
}

func (dec *Decoder) appendScanDataByte(buf []byte, b byte) ([]byte, error) {
	if err := dec.mem.checkStream(len(buf) + 1); err != nil {
		return nil, err
	}
	return append(buf, b), nil
}

func (dec *Decoder) appendScanDataBytes(buf []byte, bytes ...byte) ([]byte, error) {
	if err := dec.mem.checkStream(len(buf) + len(bytes)); err != nil {
		return nil, err
	}
	return append(buf, bytes...), nil
}
