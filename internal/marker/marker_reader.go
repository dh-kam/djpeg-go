package marker

import (
	"encoding/binary"
	"github.com/dh-kam/djpeg-go/internal/domain"
	"io"
)

// markerReader holds the private state for JPEG marker reading.
// Ported from jdmarker.c my_marker_reader.
type markerReader struct {
	// Public state
	SawSOI           bool
	SawSOF           bool
	DiscardedBytes   int
	NextRestartNum   int
	lastSOSWasPseudo bool

	// Application-overridable marker processing
	processCOM  markerProcessor
	processAPPn [16]markerProcessor

	// Limit on marker data length to save
	lengthLimitCOM  uint
	lengthLimitAPPn [16]uint

	// Status of COM/APPn marker saving
	curMarker *SavedMarker
	bytesRead uint

	// Internal read buffer

	scratch [4]byte
}

// markerProcessor is the function signature for processing a marker.
// Returns error on failure, nil on success.
type markerProcessor func(d *Decompressor) error

// MarkerDataProcessor handles the payload bytes of an APPn or COM marker.
type MarkerDataProcessor func(markerCode int, originalLength uint, data []byte) error

// readBytes reads exactly n bytes from the source.
// Returns the bytes or an error (io.ErrUnexpectedEOF if partial).
func (mr *markerReader) readBytes(d *Decompressor, n int) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	if d.Src == nil {
		return nil, ErrBadState
	}
	result := make([]byte, n)
	read, err := io.ReadFull(d.Src, result)
	if err != nil {
		return result[:read], err
	}
	return result, nil
}

// readByte reads one byte from the source.
func (mr *markerReader) readByte(d *Decompressor) (byte, error) {
	if d.br != nil {
		return d.br.ReadByte()
	}
	if d.Src == nil {
		return 0, ErrBadState
	}
	_, err := io.ReadFull(d.Src, mr.scratch[:1])
	return mr.scratch[0], err
}

// readUint16 reads a big-endian uint16 from the source.
func (mr *markerReader) readUint16(d *Decompressor) (uint16, error) {
	if d.br != nil {
		b0, err := d.br.ReadByte()
		if err != nil {
			return 0, err
		}
		b1, err := d.br.ReadByte()
		if err != nil {
			if err == io.EOF {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
		return uint16(b0)<<8 | uint16(b1), nil
	}
	if d.Src == nil {
		return 0, ErrBadState
	}
	_, err := io.ReadFull(d.Src, mr.scratch[:2])
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(mr.scratch[:2]), nil
}

// skipBytes skips n bytes from the source, checking context periodically.
func (mr *markerReader) skipBytes(d *Decompressor, n int64) error {
	if n <= 0 {
		return nil
	}
	if d.Src == nil {
		return ErrBadState
	}
	const chunk = 4096
	if d.br != nil {
		for n > 0 {
			if err := d.checkContext(); err != nil {
				return err
			}
			step := n
			if step > chunk {
				step = chunk
			}
			if _, err := d.br.Discard(int(step)); err != nil {
				return err
			}
			n -= step
		}
		return nil
	}
	for n > 0 {
		if err := d.checkContext(); err != nil {
			return err
		}
		step := n
		if step > chunk {
			step = chunk
		}
		if _, err := io.CopyN(io.Discard, d.Src, step); err != nil {
			return err
		}
		n -= step
	}
	return nil
}

// getSOI processes an SOI marker.
func getSOI(d *Decompressor) error {
	mr := d.marker
	if mr.SawSOI {
		return ErrSOIDuplicate
	}

	// Reset all parameters defined to be reset by SOI
	for i := 0; i < domain.NumArithTbls; i++ {
		d.ArithDCL[i] = 0
		d.ArithDCU[i] = 1
		d.ArithACK[i] = 5
	}
	d.RestartInterval = 0

	// Set initial assumptions
	d.JPEGColorSpace = domain.CSUnknown
	d.ColorTransform = domain.CTNone
	d.CCIR601Sampling = false

	d.SawJFIFMarker = false
	d.JFIFMajorVersion = 1
	d.JFIFMinorVersion = 1
	d.DensityUnit = 0
	d.XDensity = 1
	d.YDensity = 1
	d.SawAdobeMarker = false
	d.AdobeTransform = 0

	mr.SawSOI = true
	return nil
}

// getSOF processes a SOFn marker.
func getSOF(d *Decompressor, isBaseline, isProg, isArith bool) error {
	mr := d.marker
	if mr.SawSOF {
		return ErrSOFDuplicate
	}

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 8
	if length < 0 {
		return ErrBadLength
	}

	prec, err := mr.readByte(d)
	if err != nil {
		return err
	}

	height, err := mr.readUint16(d)
	if err != nil {
		return err
	}

	width, err := mr.readUint16(d)
	if err != nil {
		return err
	}

	numCompByte, err := mr.readByte(d)
	if err != nil {
		return err
	}
	numComp := int(numCompByte)

	if height == 0 || width == 0 || numComp <= 0 {
		return ErrEmptyImage
	}

	if length != numComp*3 {
		return ErrBadLength
	}

	if numComp > domain.MaxComponents {
		return ErrComponentCount
	}

	var compInfo []ComponentInfo
	if numComp <= len(d.compInfoBuf) {
		clear(d.compInfoBuf[:numComp])
		compInfo = d.compInfoBuf[:numComp]
	} else {
		compInfo = make([]ComponentInfo, numComp)
	}

	for ci := 0; ci < numComp; ci++ {
		c, err := mr.readByte(d)
		if err != nil {
			return err
		}

		// Check for duplicate component IDs; create fake ID if needed
		id := int(c)
		for i := 0; i < ci; i++ {
			if id == compInfo[i].ComponentID {
				// Find max ID so far and add 1
				maxID := compInfo[0].ComponentID
				for j := 1; j < ci; j++ {
					if compInfo[j].ComponentID > maxID {
						maxID = compInfo[j].ComponentID
					}
				}
				id = maxID + 1
				break
			}
		}
		compInfo[ci].ComponentID = id
		compInfo[ci].ComponentIndex = ci

		sampling, err := mr.readByte(d)
		if err != nil {
			return err
		}
		hSamp := int(sampling >> 4)
		vSamp := int(sampling & 0x0F)
		if hSamp <= 0 || hSamp > domain.MaxSampFactor || vSamp <= 0 || vSamp > domain.MaxSampFactor {
			return ErrBadSampling
		}
		compInfo[ci].HSampFactor = hSamp
		compInfo[ci].VSampFactor = vSamp

		qtbl, err := mr.readByte(d)
		if err != nil {
			return err
		}
		if int(qtbl) >= domain.NumQuantTbls {
			return ErrBadDQTIndex
		}
		compInfo[ci].QuantTblNo = int(qtbl)
	}

	d.IsBaselineFlag = isBaseline
	d.ProgressiveMode = isProg
	d.ArithCodeFlag = isArith
	d.DataPrecision = int(prec)
	d.ImageHeight = int(height)
	d.ImageWidth = int(width)
	d.NumComponents = numComp
	d.CompInfo = compInfo
	mr.SawSOF = true
	return nil
}

// getSOS processes a SOS marker.
func getSOS(d *Decompressor) error {
	mr := d.marker

	if !mr.SawSOF {
		return ErrSOFBeforeSOS
	}

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}

	n, err := mr.readByte(d)
	if err != nil {
		return err
	}
	numComps := int(n)

	if int(l) != numComps*2+6 || numComps > domain.MaxCompsInScan ||
		(numComps == 0 && !d.ProgressiveMode) {
		return ErrBadLength
	}

	var curComps [domain.MaxCompsInScan]*ComponentInfo
	var dcTbls [domain.MaxCompsInScan]int
	var acTbls [domain.MaxCompsInScan]int

	for i := 0; i < numComps; i++ {
		c, err := mr.readByte(d)
		if err != nil {
			return err
		}
		cid := int(c)

		// Detect duplicate component IDs in this scan
		for ci := 0; ci < i; ci++ {
			if cid == curComps[ci].ComponentID {
				maxID := curComps[0].ComponentID
				for j := 1; j < i; j++ {
					if curComps[j].ComponentID > maxID {
						maxID = curComps[j].ComponentID
					}
				}
				cid = maxID + 1
				break
			}
		}

		// Find the matching component from SOF
		var found *ComponentInfo
		for ci := 0; ci < d.NumComponents && ci < len(d.CompInfo); ci++ {
			if cid == d.CompInfo[ci].ComponentID {
				found = &d.CompInfo[ci]
				break
			}
		}
		if found == nil {
			return ErrBadComponentID
		}

		tdta, err := mr.readByte(d)
		if err != nil {
			return err
		}
		dcTbl := int(tdta >> 4)
		acTbl := int(tdta & 0x0F)
		if d.ArithCodeFlag {
			if dcTbl >= domain.NumArithTbls || acTbl >= domain.NumArithTbls {
				return ErrDACIndex
			}
		} else {
			if dcTbl >= domain.NumHuffTbls || acTbl >= domain.NumHuffTbls {
				return ErrBadDHTIndex
			}
		}
		curComps[i] = found
		dcTbls[i] = dcTbl
		acTbls[i] = acTbl
	}

	// Collect the additional scan parameters Ss, Se, Ah/Al
	ss, err := mr.readByte(d)
	if err != nil {
		return err
	}

	se, err := mr.readByte(d)
	if err != nil {
		return err
	}

	ahal, err := mr.readByte(d)
	if err != nil {
		return err
	}

	mr.lastSOSWasPseudo = (numComps == 0)
	if numComps > 0 || d.inputCtl == nil || d.inputCtl.inheaders != 0 {
		d.CompsInScan = numComps
		d.CurCompInfo = curComps
		for i := 0; i < numComps; i++ {
			curComps[i].DCTblNo = dcTbls[i]
			curComps[i].ACTblNo = acTbls[i]
		}
		d.Ss = int(ss)
		d.Se = int(se)
		d.Ah = int(ahal >> 4)
		d.Al = int(ahal & 0x0F)
	}

	// Prepare to scan data & restart markers
	mr.NextRestartNum = 0

	// Count another (non-pseudo) SOS marker
	if numComps > 0 {
		d.InputScanNumber++
	}

	return nil
}

// getDHT processes a DHT marker.
func getDHT(d *Decompressor) error {
	mr := d.marker

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 2
	if length < 0 {
		return ErrBadLength
	}

	type stagedHuff struct {
		ac  bool
		idx int
		tbl domain.HuffTable
	}
	var stagedBuf [8]stagedHuff
	staged := stagedBuf[:0]

	for length > 16 {
		index, err := mr.readByte(d)
		if err != nil {
			return err
		}

		var tbl domain.HuffTable
		if d.br != nil {
			for i := 1; i <= 16; i++ {
				b, err := d.br.ReadByte()
				if err != nil {
					return err
				}
				tbl.Bits[i] = b
			}
		} else {
			if d.Src == nil {
				return ErrBadState
			}
			if _, err := io.ReadFull(d.Src, tbl.Bits[1:17]); err != nil {
				if err == io.ErrUnexpectedEOF {
					return io.EOF
				}
				return err
			}
		}
		count := 0
		for i := 1; i <= 16; i++ {
			count += int(tbl.Bits[i])
		}

		length -= 1 + 16

		if count > 256 || count > length {
			return ErrBadHuffTable
		}

		if count > 0 {
			if d.br != nil {
				for i := 0; i < count; i++ {
					v, err := d.br.ReadByte()
					if err != nil {
						return err
					}
					tbl.HuffVal[i] = v
				}
			} else if _, err := io.ReadFull(d.Src, tbl.HuffVal[:count]); err != nil {
				if err == io.ErrUnexpectedEOF {
					return io.EOF
				}
				return err
			}
		}

		length -= count

		ac := index&0x10 != 0
		var idx int
		if ac {
			idx = int(index - 0x10)
		} else {
			idx = int(index)
		}
		if idx < 0 || idx >= domain.NumHuffTbls {
			return ErrBadDHTIndex
		}
		staged = append(staged, stagedHuff{
			ac:  ac,
			idx: idx,
			tbl: tbl,
		})
	}

	if length != 0 {
		return ErrBadLength
	}

	// Commit atomically only after the entire DHT segment validates cleanly.
	for i := range staged {
		s := &staged[i]
		if s.ac {
			d.acHuffStorage[s.idx] = s.tbl
			d.ACHuffTbls[s.idx] = &d.acHuffStorage[s.idx]
		} else {
			d.dcHuffStorage[s.idx] = s.tbl
			d.DCHuffTbls[s.idx] = &d.dcHuffStorage[s.idx]
		}
	}

	return nil
}

// getDQT processes a DQT marker.
func getDQT(d *Decompressor) error {
	mr := d.marker

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 2
	if length < 0 {
		return ErrBadLength
	}

	type stagedQuant struct {
		idx int
		qt  domain.QuantTable
	}
	var stagedBuf [domain.NumQuantTbls]stagedQuant
	staged := stagedBuf[:0]

	for length > 0 {
		length--
		nprec, err := mr.readByte(d)
		if err != nil {
			return err
		}
		prec := int(nprec >> 4)
		n := int(nprec & 0x0F)

		// ITU-T T.81 Table B.5 permits only 8-bit (0) and 16-bit (1) DQT precision.
		if prec > 1 {
			return ErrInvalidPrecision
		}
		if n >= domain.NumQuantTbls {
			return ErrBadDQTIndex
		}

		const count = domain.DCTSize2
		need := count
		if prec != 0 {
			need = count * 2
		}
		if length < need {
			return ErrBadLength
		}

		// Stage into a stack table so truncated or invalid DQT data never
		// corrupts an existing permanent quantization table.
		var qt domain.QuantTable
		if prec != 0 {
			if d.br != nil {
				for i := 0; i < count; i++ {
					v, err := mr.readUint16(d)
					if err != nil {
						return err
					}
					qt.QuantVal[domain.NaturalOrder[i]] = v
				}
			} else {
				var raw [count * 2]byte
				if d.Src == nil {
					return ErrBadState
				}
				if nRead, err := io.ReadFull(d.Src, raw[:]); err != nil {
					if err == io.ErrUnexpectedEOF && nRead%2 == 0 {
						return io.EOF
					}
					return err
				}
				for i := 0; i < count; i++ {
					qt.QuantVal[domain.NaturalOrder[i]] = binary.BigEndian.Uint16(raw[i*2 : i*2+2])
				}
			}
		} else {
			if d.br != nil {
				for i := 0; i < count; i++ {
					v, err := d.br.ReadByte()
					if err != nil {
						return err
					}
					qt.QuantVal[domain.NaturalOrder[i]] = uint16(v)
				}
			} else {
				var raw [count]byte
				if d.Src == nil {
					return ErrBadState
				}
				if _, err := io.ReadFull(d.Src, raw[:]); err != nil {
					if err == io.ErrUnexpectedEOF {
						return io.EOF
					}
					return err
				}
				for i := 0; i < count; i++ {
					qt.QuantVal[domain.NaturalOrder[i]] = uint16(raw[i])
				}
			}
		}
		staged = append(staged, stagedQuant{idx: n, qt: qt})
		length -= need
	}

	if length != 0 {
		return ErrBadLength
	}

	// Commit atomically only after the entire DQT segment validates cleanly.
	for i := range staged {
		s := &staged[i]
		d.quantStorage[s.idx] = s.qt
		d.QuantTbls[s.idx] = &d.quantStorage[s.idx]
	}

	return nil
}

// getDRI processes a DRI marker.
func getDRI(d *Decompressor) error {
	mr := d.marker

	length, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	if length != 4 {
		return ErrBadLength
	}

	tmp, err := mr.readUint16(d)
	if err != nil {
		return err
	}

	d.RestartInterval = uint(tmp)
	return nil
}

// getDAC processes a DAC marker.
func getDAC(d *Decompressor) error {
	mr := d.marker

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 2
	if length < 0 || length%2 != 0 {
		return ErrBadLength
	}

	// Stage DAC updates so an invalid or truncated marker does not leave
	// partial conditioning table changes behind.
	nextDCL := d.ArithDCL
	nextDCU := d.ArithDCU
	nextACK := d.ArithACK

	for length > 0 {
		index, err := mr.readByte(d)
		if err != nil {
			return err
		}
		val, err := mr.readByte(d)
		if err != nil {
			return err
		}
		length -= 2

		if int(index) >= 2*domain.NumArithTbls {
			return ErrDACIndex
		}

		if int(index) >= domain.NumArithTbls { // AC table
			nextACK[int(index)-domain.NumArithTbls] = val
		} else { // DC table
			lVal := val & 0x0F
			uVal := val >> 4
			if lVal > uVal {
				return ErrDACValue
			}
			nextDCL[int(index)] = lVal
			nextDCU[int(index)] = uVal
		}
	}

	d.ArithDCL = nextDCL
	d.ArithDCU = nextDCU
	d.ArithACK = nextACK
	return nil
}

// getLSE processes an LSE marker (JPEG extension marker JPG8 = 0xF8).
func getLSE(d *Decompressor) error {
	mr := d.marker

	if !d.marker.SawSOF {
		return ErrSOFBeforeLSE
	}

	if d.NumComponents < 3 {
		return ErrConversionNotImpl
	}

	length, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	if length != 24 {
		return ErrBadLength
	}

	// Read the LSE parameters directly into stack storage.
	if d.Src == nil {
		return ErrBadState
	}
	var data [22]byte
	if _, err := io.ReadFull(d.Src, data[:]); err != nil {
		return err
	}

	if data[0] != 0x0D { // ID inverse transform specification
		return ErrUnknownMarker
	}

	// MAXTRANS check
	tmp16 := uint16(data[1])<<8 | uint16(data[2])
	if tmp16 != 255 { // MAXJSAMPLE = 255 for 8-bit
		return ErrConversionNotImpl
	}

	if data[3] != 3 { // Nt=3
		return ErrConversionNotImpl
	}

	// Check component IDs match expected ordering
	if int(data[4]) != d.CompInfo[1].ComponentID ||
		int(data[5]) != d.CompInfo[0].ComponentID ||
		int(data[6]) != d.CompInfo[2].ComponentID {
		return ErrConversionNotImpl
	}

	// F1: CENTER1=1, NORM1=0
	if data[7] != 0x80 {
		return ErrConversionNotImpl
	}

	// A(1,1)=0
	tmp16 = uint16(data[8])<<8 | uint16(data[9])
	if tmp16 != 0 {
		return ErrConversionNotImpl
	}

	// A(1,2)=0
	tmp16 = uint16(data[10])<<8 | uint16(data[11])
	if tmp16 != 0 {
		return ErrConversionNotImpl
	}

	// F2: CENTER2=0, NORM2=0
	if data[12] != 0 {
		return ErrConversionNotImpl
	}

	// A(2,1)=1
	tmp16 = uint16(data[13])<<8 | uint16(data[14])
	if tmp16 != 1 {
		return ErrConversionNotImpl
	}

	// A(2,2)=0
	tmp16 = uint16(data[15])<<8 | uint16(data[16])
	if tmp16 != 0 {
		return ErrConversionNotImpl
	}

	// F3: CENTER3=0, NORM3=0
	if data[17] != 0 {
		return ErrConversionNotImpl
	}

	// A(3,1)=1
	tmp16 = uint16(data[18])<<8 | uint16(data[19])
	if tmp16 != 1 {
		return ErrConversionNotImpl
	}

	// A(3,2)=0
	tmp16 = uint16(data[20])<<8 | uint16(data[21])
	if tmp16 != 0 {
		return ErrConversionNotImpl
	}

	d.ColorTransform = domain.CTSubtractGreen
	return nil
}

// examineApp0 examines first few bytes from an APP0 marker.
func examineApp0(d *Decompressor, data []byte, datalen uint, remaining int32) {
	totallen := int32(datalen) + remaining

	if datalen >= 14 && // APP0_DATA_LEN
		data[0] == 0x4A && data[1] == 0x46 && data[2] == 0x49 && data[3] == 0x46 && data[4] == 0 {
		// Found JFIF APP0 marker
		d.SawJFIFMarker = true
		d.JFIFMajorVersion = data[5]
		d.JFIFMinorVersion = data[6]
		d.DensityUnit = data[7]
		d.XDensity = uint16(data[8])<<8 | uint16(data[9])
		d.YDensity = uint16(data[10])<<8 | uint16(data[11])

		if d.JFIFMajorVersion != 1 && d.JFIFMajorVersion != 2 {
			// warning: nonstandard JFIF major version (non-fatal)
		}
	} else if datalen >= 6 &&
		data[0] == 0x4A && data[1] == 0x46 && data[2] == 0x58 && data[3] == 0x58 && data[4] == 0 {
		// Found JFIF "JFXX" extension APP0 marker (just trace)
	} else {
		// Start of APP0 does not match "JFIF" or "JFXX" (just trace)
	}
	_ = totallen
}

// examineApp14 examines first few bytes from an APP14 marker.
func examineApp14(d *Decompressor, data []byte, datalen uint, remaining int32) {
	if datalen >= 12 && // APP14_DATA_LEN
		data[0] == 0x41 && data[1] == 0x64 && data[2] == 0x6F && data[3] == 0x62 && data[4] == 0x65 {
		// Found Adobe APP14 marker
		_ = uint16(data[5])<<8 | uint16(data[6])  // version
		_ = uint16(data[7])<<8 | uint16(data[8])  // flags0
		_ = uint16(data[9])<<8 | uint16(data[10]) // flags1
		transform := data[11]

		d.SawAdobeMarker = true
		d.AdobeTransform = transform
	}
}

// getInterestingAppn processes an APP0 or APP14 marker without saving it.
func getInterestingAppn(d *Decompressor) error {
	mr := d.marker
	const appNDataLen = 14

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 2
	if length < 0 {
		return ErrBadLength
	}

	var numToRead uint
	if length >= appNDataLen {
		numToRead = appNDataLen
	} else if length > 0 {
		numToRead = uint(length)
	} else {
		numToRead = 0
	}

	var b [appNDataLen]byte
	if numToRead > 0 {
		if d.Src == nil {
			return ErrBadState
		}
		if _, err := io.ReadFull(d.Src, b[:numToRead]); err != nil {
			return err
		}
	}
	remaining := int32(length - int(numToRead))

	switch d.UnreadMarker {
	case M_APP0:
		examineApp0(d, b[:numToRead], numToRead, remaining)
	case M_APP14:
		examineApp14(d, b[:numToRead], numToRead, remaining)
	default:
		return ErrUnknownMarker
	}

	// Skip any remaining data
	if remaining > 0 {
		if err := mr.skipBytes(d, int64(remaining)); err != nil {
			return err
		}
	}

	return nil
}

const markerStructOverhead = 64

// saveMarker saves an APPn or COM marker into the marker list.
func saveMarker(d *Decompressor) error {
	mr := d.marker
	curMarker := mr.curMarker
	if curMarker != nil && int(curMarker.Marker) != d.UnreadMarker {
		// Discard stale partial marker if a different marker is now active.
		d.releaseMarkerReservation(int64(curMarker.DataLength) + markerStructOverhead)
		mr.curMarker = nil
		mr.bytesRead = 0
		curMarker = nil
	}

	var dataLength uint
	var data []byte
	var length int32

	if curMarker == nil {
		// Begin reading a marker
		l, err := mr.readUint16(d)
		if err != nil {
			return err
		}
		length = int32(l) - 2
		if length < 0 {
			return ErrBadLength
		}

		var limit uint
		if d.UnreadMarker == M_COM {
			limit = mr.lengthLimitCOM
		} else {
			limit = mr.lengthLimitAPPn[d.UnreadMarker-M_APP0]
		}
		if uint(length) < limit {
			limit = uint(length)
		}

		maxBytes := d.effectiveMaxMarkerBytes()
		needBytes := int64(limit) + markerStructOverhead
		if d.savedMarkers >= MaxSavedMarkers || needBytes > maxBytes-d.savedBytes {
			return ErrMarkerLimit
		}

		curMarker = &SavedMarker{
			Marker:         uint8(d.UnreadMarker),
			OriginalLength: uint(length),
			DataLength:     limit,
		}
		if limit > 0 {
			curMarker.Data = make([]byte, limit)
		}
		d.savedMarkers++
		d.savedBytes += needBytes

		mr.curMarker = curMarker
		mr.bytesRead = 0
		dataLength = limit
		data = curMarker.Data
	} else {
		// Resume reading a marker
		dataLength = curMarker.DataLength
		data = curMarker.Data
	}

	if dataLength > 0 && data != nil {
		bytesRead := mr.bytesRead
		if bytesRead < dataLength {
			if d.Src == nil {
				return ErrBadState
			}
			n, err := io.ReadFull(d.Src, data[bytesRead:dataLength])
			mr.bytesRead = bytesRead + uint(n)
			if err != nil {
				return err
			}
		}
	}

	// Skip any remaining data before publishing the marker so a read error
	// during skipping cannot leave a duplicate marker in d.MarkerList.
	if curMarker != nil {
		length = int32(curMarker.OriginalLength - curMarker.DataLength)
		if length > 0 {
			if err := mr.skipBytes(d, int64(length)); err != nil {
				d.releaseMarkerReservation(int64(curMarker.DataLength) + markerStructOverhead)
				mr.curMarker = nil
				mr.bytesRead = 0
				return err
			}
		}
		// Append new marker in O(1) via tail pointer
		if d.MarkerList == nil {
			d.MarkerList = curMarker
			d.markerTail = curMarker
		} else {
			d.markerTail.Next = curMarker
			d.markerTail = curMarker
		}
		data = curMarker.Data
		switch d.UnreadMarker {
		case M_APP0:
			examineApp0(d, data, curMarker.DataLength, length)
		case M_APP14:
			examineApp14(d, data, curMarker.DataLength, length)
		}
	}

	// Reset to initial state for next marker
	mr.curMarker = nil
	mr.bytesRead = 0
	return nil
}

func (d *Decompressor) effectiveMaxMarkerBytes() int64 {
	if d.MaxMarkerBytes < 0 {
		return 0
	}
	maxBytes := int64(MaxSavedMarkerBytes)
	if d.MaxMarkerBytes > 0 && d.MaxMarkerBytes < maxBytes {
		maxBytes = d.MaxMarkerBytes
	}
	return maxBytes
}

func (d *Decompressor) releaseMarkerReservation(bytes int64) {
	if d.savedMarkers > 0 {
		d.savedMarkers--
	}
	if bytes > 0 {
		d.savedBytes -= bytes
		if d.savedBytes < 0 {
			d.savedBytes = 0
		}
	}
}

// skipVariable skips over an unknown or uninteresting variable-length marker.
func skipVariable(d *Decompressor) error {
	mr := d.marker

	l, err := mr.readUint16(d)
	if err != nil {
		return err
	}
	length := int(l) - 2
	if length < 0 {
		return ErrBadLength
	}

	if length > 0 {
		if err := mr.skipBytes(d, int64(length)); err != nil {
			return err
		}
	}

	return nil
}

func processMarkerData(processor MarkerDataProcessor) markerProcessor {
	return func(d *Decompressor) error {
		mr := d.marker

		l, err := mr.readUint16(d)
		if err != nil {
			return err
		}
		length := int(l) - 2
		if length < 0 {
			return ErrBadLength
		}

		maxBytes := d.effectiveMaxMarkerBytes()
		needBytes := int64(length) + markerStructOverhead
		if d.savedMarkers >= MaxSavedMarkers || needBytes > maxBytes-d.savedBytes-d.processedBytes {
			return ErrMarkerLimit
		}

		data, err := mr.readBytes(d, length)
		if err != nil {
			return err
		}
		d.savedMarkers++
		d.processedBytes += needBytes
		// Preserve built-in JFIF/Adobe metadata inference when callers attach
		// custom APP0/APP14 payload processors.
		switch d.UnreadMarker {
		case M_APP0:
			examineApp0(d, data, uint(len(data)), 0)
		case M_APP14:
			examineApp14(d, data, uint(len(data)), 0)
		}
		return processor(d.UnreadMarker, uint(length), data)
	}
}

// nextMarker finds the next JPEG marker, saves it in d.UnreadMarker.
func nextMarker(d *Decompressor) error {
	mr := d.marker
	var c byte

	for {
		if err := d.checkContext(); err != nil {
			return err
		}
		var err error
		c, err = mr.readByte(d)
		if err != nil {
			return err
		}
		// Skip any non-FF bytes
		for n := 0; c != 0xFF; n++ {
			if n&255 == 255 {
				if err := d.checkContext(); err != nil {
					return err
				}
			}
			mr.DiscardedBytes++
			c, err = mr.readByte(d)
			if err != nil {
				return err
			}
		}
		// Swallow any duplicate FF bytes
		for n := 0; ; n++ {
			if n&255 == 255 {
				if err := d.checkContext(); err != nil {
					return err
				}
			}
			c, err = mr.readByte(d)
			if err != nil {
				return err
			}
			if c != 0xFF {
				break
			}
		}
		if c != 0 {
			break // found a valid marker
		}
		// FF/00 stuffed-zero data sequence, discard and loop
		mr.DiscardedBytes += 2
	}

	if mr.DiscardedBytes != 0 {
		mr.DiscardedBytes = 0
	}

	d.UnreadMarker = int(c)
	return nil
}

// firstMarker reads the initial SOI marker.
func firstMarker(d *Decompressor) error {
	mr := d.marker

	c, err := mr.readByte(d)
	if err != nil {
		return err
	}
	c2, err := mr.readByte(d)
	if err != nil {
		return err
	}
	if c != 0xFF || c2 != M_SOI {
		return ErrNoSOI
	}

	d.UnreadMarker = int(c2)
	return nil
}

// readMarkers reads markers until SOS or EOI.
// Returns JPEGReachedSOS, JPEGReachedEOI, or an error.
func readMarkers(d *Decompressor) (int, error) {
	mr := d.marker

	for {
		if err := d.checkContext(); err != nil {
			return JPEGSuspended, err
		}
		// Collect the marker proper, unless we already did.
		if d.UnreadMarker == 0 {
			if !mr.SawSOI {
				if err := firstMarker(d); err != nil {
					return JPEGSuspended, err
				}
			} else {
				if err := nextMarker(d); err != nil {
					return JPEGSuspended, err
				}
			}
		}

		var err error
		switch d.UnreadMarker {
		case M_SOI:
			err = getSOI(d)

		case M_SOF0: // Baseline
			err = getSOF(d, true, false, false)

		case M_SOF1: // Extended sequential, Huffman
			err = getSOF(d, false, false, false)

		case M_SOF2: // Progressive, Huffman
			err = getSOF(d, false, true, false)

		case M_SOF9: // Extended sequential, arithmetic
			err = getSOF(d, false, false, true)

		case M_SOF10: // Progressive, arithmetic
			err = getSOF(d, false, true, true)

		// Currently unsupported SOFn types
		case M_SOF3, M_SOF5, M_SOF6, M_SOF7, M_JPG,
			M_SOF11, M_SOF13, M_SOF14, M_SOF15:
			d.UnreadMarker = 0
			return JPEGSuspended, ErrSOFUnsupported

		case M_SOS:
			if err = getSOS(d); err != nil {
				d.UnreadMarker = 0
				return JPEGSuspended, err
			}
			d.UnreadMarker = 0
			return JPEGReachedSOS, nil

		case M_EOI:
			d.UnreadMarker = 0
			return JPEGReachedEOI, nil

		case M_DAC:
			err = getDAC(d)

		case M_DHT:
			err = getDHT(d)

		case M_DQT:
			err = getDQT(d)

		case M_DRI:
			err = getDRI(d)

		case M_JPG8:
			err = getLSE(d)

		case M_APP0, M_APP1, M_APP2, M_APP3, M_APP4,
			M_APP5, M_APP6, M_APP7, M_APP8, M_APP9,
			M_APP10, M_APP11, M_APP12, M_APP13, M_APP14, M_APP15:
			err = mr.processAPPn[d.UnreadMarker-M_APP0](d)

		case M_COM:
			err = mr.processCOM(d)

		case M_RST0, M_RST1, M_RST2, M_RST3,
			M_RST4, M_RST5, M_RST6, M_RST7, M_TEM:
			// Parameterless markers, just note them

		case M_DNL: // Ignore DNL
			err = skipVariable(d)

		case M_DHP, M_EXP:
			d.UnreadMarker = 0
			return JPEGSuspended, ErrSOFUnsupported

		default:
			// Reserved markers below M_SOF0 have no length field.
			if d.UnreadMarker < M_SOF0 {
				d.UnreadMarker = 0
				return JPEGSuspended, ErrUnknownMarker
			}
			// Unknown marker, try to skip it
			err = skipVariable(d)
		}

		if err != nil {
			// Clear UnreadMarker unless saveMarker has a resumable partial marker,
			// so retries on non-rewindable io.Reader cannot misparse mid-payload bytes.
			if mr.curMarker == nil {
				d.UnreadMarker = 0
			}
			return JPEGSuspended, err
		}

		// Successfully processed marker, reset state
		d.UnreadMarker = 0
	}
}

// readRestartMarker reads a restart marker.
// Returns true if a marker was consumed, false if suspension.
func readRestartMarker(d *Decompressor) error {
	mr := d.marker

	// Obtain a marker unless we already did
	if d.UnreadMarker == 0 {
		if err := nextMarker(d); err != nil {
			return err
		}
	}

	if d.UnreadMarker == (M_RST0 + mr.NextRestartNum) {
		// Normal case --- swallow the marker
		d.UnreadMarker = 0
	} else {
		// Restart markers are messed up, try to resync
		if err := resyncToRestart(d, mr.NextRestartNum); err != nil {
			return err
		}
	}

	// Update next-restart state
	mr.NextRestartNum = (mr.NextRestartNum + 1) & 7
	return nil
}

// resyncToRestart attempts to resynchronize the restart marker stream.
func resyncToRestart(d *Decompressor, desired int) error {
	marker := d.UnreadMarker

	for {
		action := 1

		if marker < M_SOF0 {
			action = 2 // invalid marker
		} else if marker < M_RST0 || marker > M_RST7 {
			action = 3 // valid non-restart marker
		} else {
			if marker == M_RST0+((desired+1)&7) ||
				marker == M_RST0+((desired+2)&7) {
				action = 3 // one of the next two expected restarts
			} else if marker == M_RST0+((desired-1)&7) ||
				marker == M_RST0+((desired-2)&7) {
				action = 2 // a prior restart, so advance
			} else {
				action = 1 // desired restart or too far away
			}
		}

		switch action {
		case 1:
			// Discard marker and let entropy decoder resume
			d.UnreadMarker = 0
			return nil
		case 2:
			// Scan to the next marker, repeat the decision loop
			if err := nextMarker(d); err != nil {
				return err
			}
			marker = d.UnreadMarker
		case 3:
			// Return without advancing past this marker
			return nil
		}
	}
}

// resetMarkerReader resets marker processing state for a fresh datastream.
func resetMarkerReader(d *Decompressor) {
	mr := d.marker
	d.CompInfo = nil
	d.NumComponents = 0
	d.CompsInScan = 0
	d.CurCompInfo = [domain.MaxCompsInScan]*ComponentInfo{}
	d.MarkerList = nil
	d.markerTail = nil
	d.savedMarkers = 0
	d.savedBytes = 0
	d.InputScanNumber = 0
	d.UnreadMarker = 0
	mr.SawSOI = false
	mr.SawSOF = false
	mr.DiscardedBytes = 0
	mr.curMarker = nil
	mr.bytesRead = 0
}

// initMarkerReader initializes the marker reader module.
func initMarkerReader(d *Decompressor) {
	d.markerStorage = markerReader{}
	mr := &d.markerStorage

	d.marker = mr

	// Initialize COM/APPn processing
	mr.processCOM = skipVariable
	mr.lengthLimitCOM = 0
	for i := 0; i < 16; i++ {
		mr.processAPPn[i] = skipVariable
		mr.lengthLimitAPPn[i] = 0
	}
	mr.processAPPn[0] = getInterestingAppn
	mr.processAPPn[14] = getInterestingAppn

	resetMarkerReader(d)
}

// SaveMarkers controls saving of COM and APPn markers into marker_list.
// markerCode is a marker code such as M_COM or M_APP0..M_APP15.
// lengthLimit is the maximum number of bytes of marker data to save (0 means
// skip the marker data entirely).
func (d *Decompressor) SaveMarkers(markerCode int, lengthLimit uint) {
	if d == nil || d.marker == nil {
		return
	}
	mr := d.marker

	var processor markerProcessor

	if lengthLimit > 0 {
		processor = saveMarker
		// If saving APP0/APP14, save at least enough for internal use
		if markerCode == M_APP0 && lengthLimit < 14 {
			lengthLimit = 14
		} else if markerCode == M_APP14 && lengthLimit < 12 {
			lengthLimit = 12
		}
	} else {
		processor = skipVariable
		if markerCode == M_APP0 || markerCode == M_APP14 {
			processor = getInterestingAppn
		}
	}

	if mr.curMarker != nil && int(mr.curMarker.Marker) == markerCode {
		d.releaseMarkerReservation(int64(mr.curMarker.DataLength) + markerStructOverhead)
		mr.curMarker = nil
		mr.bytesRead = 0
		if d.UnreadMarker == markerCode {
			d.UnreadMarker = 0
		}
	}

	if markerCode == M_COM {
		mr.processCOM = processor
		mr.lengthLimitCOM = lengthLimit
	} else if markerCode >= M_APP0 && markerCode <= M_APP15 {
		mr.processAPPn[markerCode-M_APP0] = processor
		mr.lengthLimitAPPn[markerCode-M_APP0] = lengthLimit
	}
}

// SetMarkerProcessor installs a special processing method for COM or APPn markers.
// Passing nil restores the default handler for that marker.
func (d *Decompressor) SetMarkerProcessor(markerCode int, processor func(d *Decompressor) error) {
	if d == nil || d.marker == nil {
		return
	}
	mr := d.marker
	if mr.curMarker != nil && int(mr.curMarker.Marker) == markerCode {
		d.releaseMarkerReservation(int64(mr.curMarker.DataLength) + markerStructOverhead)
		mr.curMarker = nil
		mr.bytesRead = 0
		if d.UnreadMarker == markerCode {
			d.UnreadMarker = 0
		}
	}
	if processor == nil {
		if markerCode == M_APP0 || markerCode == M_APP14 {
			processor = getInterestingAppn
		} else {
			processor = skipVariable
		}
	}
	if markerCode == M_COM {
		mr.processCOM = processor
	} else if markerCode >= M_APP0 && markerCode <= M_APP15 {
		mr.processAPPn[markerCode-M_APP0] = processor
	}
}

// SetMarkerDataProcessor installs a payload-oriented processing method for COM
// or APPn markers. Passing nil restores the default handler for that marker.
func (d *Decompressor) SetMarkerDataProcessor(markerCode int, processor MarkerDataProcessor) {
	if d == nil || d.marker == nil {
		return
	}
	if processor == nil {
		d.SetMarkerProcessor(markerCode, nil)
		return
	}
	d.SetMarkerProcessor(markerCode, processMarkerData(processor))
}

// readUint32 reads a big-endian uint32 from the source.
func (mr *markerReader) readUint32(d *Decompressor) (uint32, error) {
	if d.Src == nil {
		return 0, ErrBadState
	}
	_, err := io.ReadFull(d.Src, mr.scratch[:4])
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(mr.scratch[:4]), nil
}
