package capture

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"math"
	"strconv"
	"strings"
)

type CaptureRect struct{ X, Y, W, H float32 }

func (r CaptureRect) Valid() bool {
	for _, v := range []float64{float64(r.X), float64(r.Y), float64(r.W), float64(r.H)} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return r.W > 2 && r.H > 2
}

func ParseScreenCaptureGlobalRect(data []byte) (CaptureRect, bool) {
	if len(data) >= 8 && string(data[:8]) == "bplist00" {
		if r, ok := parseBplist00Rect(data); ok {
			return r, true
		}
	}
	return parseXMLPlistRect(data)
}

func readBEUint(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v
}

func parseBplist00Rect(data []byte) (CaptureRect, bool) {
	if len(data) < 40 {
		return CaptureRect{}, false
	}
	tr := data[len(data)-32:]
	offSz, refSz := int(tr[6]), int(tr[7])
	numObj, topObj, offTbl := binary.BigEndian.Uint64(tr[8:16]), binary.BigEndian.Uint64(tr[16:24]), binary.BigEndian.Uint64(tr[24:32])
	validSz := func(s int) bool { return s == 1 || s == 2 || s == 4 || s == 8 }
	tStart := uint64(len(data) - 32)
	if !validSz(offSz) || !validSz(refSz) || numObj == 0 || numObj > 1024 || topObj >= numObj || offTbl < 8 || offTbl > tStart || numObj*uint64(offSz) > tStart-offTbl {
		return CaptureRect{}, false
	}
	objOff := func(idx uint64) (int, bool) {
		if idx >= numObj {
			return 0, false
		}
		p := offTbl + idx*uint64(offSz)
		off := readBEUint(data[p : p+uint64(offSz)])
		return int(off), off >= 8 && off < offTbl
	}
	topOff, ok := objOff(topObj)
	if !ok || data[topOff]&0xF0 != 0xA0 {
		return CaptureRect{}, false
	}
	cnt, refs := int(data[topOff]&0x0F), topOff+1
	if cnt == 0x0F {
		n, next, ok := readBplistInt(data, refs)
		if !ok || n != 4 {
			return CaptureRect{}, false
		}
		cnt, refs = int(n), next
	}
	if cnt != 4 || refs+4*refSz > int(offTbl) {
		return CaptureRect{}, false
	}
	var vals [4]float64
	for i := range 4 {
		valOff, ok := objOff(readBEUint(data[refs+i*refSz : refs+(i+1)*refSz]))
		if !ok {
			return CaptureRect{}, false
		}
		if vals[i], ok = readBplistNumber(data, valOff, int(offTbl)); !ok {
			return CaptureRect{}, false
		}
	}
	r := CaptureRect{X: float32(vals[0]), Y: float32(vals[1]), W: float32(vals[2]), H: float32(vals[3])}
	return r, r.Valid()
}

func readBplistInt(data []byte, pos int) (int64, int, bool) {
	if pos >= len(data) || data[pos]&0xF0 != 0x10 {
		return 0, 0, false
	}
	sz := 1 << (data[pos] & 0x0F)
	if sz <= 0 || sz > 8 || pos+1+sz > len(data) {
		return 0, 0, false
	}
	return int64(readBEUint(data[pos+1 : pos+1+sz])), pos + 1 + sz, true
}

func readBplistNumber(data []byte, pos, limit int) (float64, bool) {
	if pos >= limit || pos >= len(data) {
		return 0, false
	}
	switch data[pos] & 0xF0 {
	case 0x10:
		v, next, ok := readBplistInt(data, pos)
		return float64(v), ok && next <= limit
	case 0x20:
		sz := 1 << (data[pos] & 0x0F)
		if pos+1+sz > min(limit, len(data)) {
			return 0, false
		}
		if sz == 4 {
			return float64(math.Float32frombits(binary.BigEndian.Uint32(data[pos+1 : pos+5]))), true
		}
		if sz == 8 {
			return math.Float64frombits(binary.BigEndian.Uint64(data[pos+1 : pos+9])), true
		}
	}
	return 0, false
}

func parseXMLPlistRect(data []byte) (CaptureRect, bool) {
	if !bytes.Contains(data, []byte("<array>")) {
		return CaptureRect{}, false
	}
	dec, inArr := xml.NewDecoder(bytes.NewReader(data)), false
	var vals []float64
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "array" {
				inArr = true
			} else if inArr && (t.Name.Local == "real" || t.Name.Local == "integer") {
				var text string
				if dec.DecodeElement(&text, &t) != nil {
					return CaptureRect{}, false
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
				if err != nil {
					return CaptureRect{}, false
				}
				vals = append(vals, v)
			}
		case xml.EndElement:
			if t.Name.Local == "array" {
				inArr = false
			}
		}
	}
	if len(vals) != 4 {
		return CaptureRect{}, false
	}
	r := CaptureRect{X: float32(vals[0]), Y: float32(vals[1]), W: float32(vals[2]), H: float32(vals[3])}
	return r, r.Valid()
}
