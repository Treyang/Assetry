package capture

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"math"
	"strconv"
	"strings"
)

// CaptureRect 描述 macOS 截屏记录在文件扩展属性上的屏幕矩形（顶左全局逻辑点 DIP）。
type CaptureRect struct {
	X float32
	Y float32
	W float32
	H float32
}

// Valid 判断截屏区域是否具备可播放飞行动画的合法尺寸（与 Tendedero w > 2 && h > 2 一致）。
func (r CaptureRect) Valid() bool {
	if math.IsNaN(float64(r.X)) || math.IsNaN(float64(r.Y)) || math.IsNaN(float64(r.W)) || math.IsNaN(float64(r.H)) {
		return false
	}
	if math.IsInf(float64(r.X), 0) || math.IsInf(float64(r.Y), 0) || math.IsInf(float64(r.W), 0) || math.IsInf(float64(r.H), 0) {
		return false
	}
	return r.W > 2 && r.H > 2
}

// ParseScreenCaptureGlobalRect 纯 Go 解析 macOS com.apple.metadata:kMDItemScreenCaptureGlobalRect
// 扩展属性载荷（支持标准 bplist00 二进制 plist 与 XML plist 4 元数值数组 [x, y, w, h]）。
func ParseScreenCaptureGlobalRect(data []byte) (CaptureRect, bool) {
	if len(data) == 0 {
		return CaptureRect{}, false
	}
	if len(data) >= 8 && string(data[:8]) == "bplist00" {
		if rect, ok := parseBplist00Rect(data); ok {
			return rect, true
		}
	}
	return parseXMLPlistRect(data)
}

func parseBplist00Rect(data []byte) (CaptureRect, bool) {
	// bplist00 末尾固定 32 字节 trailer。
	if len(data) < 40 {
		return CaptureRect{}, false
	}
	trailer := data[len(data)-32:]
	offsetIntSize := int(trailer[6])
	objectRefSize := int(trailer[7])
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOffset := binary.BigEndian.Uint64(trailer[24:32])

	if offsetIntSize != 1 && offsetIntSize != 2 && offsetIntSize != 4 && offsetIntSize != 8 {
		return CaptureRect{}, false
	}
	if objectRefSize != 1 && objectRefSize != 2 && objectRefSize != 4 && objectRefSize != 8 {
		return CaptureRect{}, false
	}
	if numObjects == 0 || numObjects > 1024 || topObject >= numObjects {
		return CaptureRect{}, false
	}
	trailerStart := uint64(len(data) - 32)
	tableBytes := numObjects * uint64(offsetIntSize)
	if offsetTableOffset < 8 || offsetTableOffset > trailerStart || tableBytes > trailerStart-offsetTableOffset {
		return CaptureRect{}, false
	}

	readUint := func(b []byte, size int) uint64 {
		var v uint64
		for i := 0; i < size; i++ {
			v = (v << 8) | uint64(b[i])
		}
		return v
	}

	objOffset := func(idx uint64) (int, bool) {
		if idx >= numObjects {
			return 0, false
		}
		pos := offsetTableOffset + idx*uint64(offsetIntSize)
		off := readUint(data[pos:pos+uint64(offsetIntSize)], offsetIntSize)
		if off < 8 || off >= offsetTableOffset {
			return 0, false
		}
		return int(off), true
	}

	topOff, ok := objOffset(topObject)
	if !ok {
		return CaptureRect{}, false
	}
	marker := data[topOff]
	// 0xA0..0xAF 为数组；低 4 位等于 4 即 4 元素数组（亦兼容 0xAF 扩展长度）。
	if marker&0xF0 != 0xA0 {
		return CaptureRect{}, false
	}
	elemCount := int(marker & 0x0F)
	refsStart := topOff + 1
	if elemCount == 0x0F {
		n, nextPos, ok := readBplistInt(data, refsStart)
		if !ok || n != 4 {
			return CaptureRect{}, false
		}
		elemCount = int(n)
		refsStart = nextPos
	}
	if elemCount != 4 {
		return CaptureRect{}, false
	}
	if refsStart+4*objectRefSize > int(offsetTableOffset) {
		return CaptureRect{}, false
	}

	var vals [4]float64
	for i := 0; i < 4; i++ {
		ref := readUint(data[refsStart+i*objectRefSize:refsStart+(i+1)*objectRefSize], objectRefSize)
		valOff, ok := objOffset(ref)
		if !ok {
			return CaptureRect{}, false
		}
		v, ok := readBplistNumber(data, valOff, int(offsetTableOffset))
		if !ok {
			return CaptureRect{}, false
		}
		vals[i] = v
	}
	rect := CaptureRect{
		X: float32(vals[0]),
		Y: float32(vals[1]),
		W: float32(vals[2]),
		H: float32(vals[3]),
	}
	if !rect.Valid() {
		return CaptureRect{}, false
	}
	return rect, true
}

func readBplistInt(data []byte, pos int) (int64, int, bool) {
	if pos >= len(data) {
		return 0, 0, false
	}
	m := data[pos]
	if m&0xF0 != 0x10 {
		return 0, 0, false
	}
	size := 1 << (m & 0x0F)
	if size <= 0 || size > 8 || pos+1+size > len(data) {
		return 0, 0, false
	}
	raw := data[pos+1 : pos+1+size]
	var u uint64
	for _, b := range raw {
		u = (u << 8) | uint64(b)
	}
	// bplist00 规范：8 字节整数为有符号补码，1/2/4 字节为无符号。
	if size == 8 {
		return int64(u), pos + 1 + size, true
	}
	return int64(u), pos + 1 + size, true
}

func readBplistNumber(data []byte, pos, limit int) (float64, bool) {
	if pos >= limit || pos >= len(data) {
		return 0, false
	}
	m := data[pos]
	switch m & 0xF0 {
	case 0x10:
		v, next, ok := readBplistInt(data, pos)
		if !ok || next > limit {
			return 0, false
		}
		return float64(v), true
	case 0x20:
		size := 1 << (m & 0x0F)
		if pos+1+size > limit || pos+1+size > len(data) {
			return 0, false
		}
		switch size {
		case 4:
			bits := binary.BigEndian.Uint32(data[pos+1 : pos+5])
			return float64(math.Float32frombits(bits)), true
		case 8:
			bits := binary.BigEndian.Uint64(data[pos+1 : pos+9])
			return math.Float64frombits(bits), true
		default:
			return 0, false
		}
	default:
		return 0, false
	}
}

func parseXMLPlistRect(data []byte) (CaptureRect, bool) {
	if !bytes.Contains(data, []byte("<array>")) {
		return CaptureRect{}, false
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	inArray := false
	var vals []float64
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "array":
				inArray = true
			case "real", "integer":
				if !inArray {
					continue
				}
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return CaptureRect{}, false
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
				if err != nil {
					return CaptureRect{}, false
				}
				vals = append(vals, v)
			}
		case xml.EndElement:
			if t.Name.Local == "array" && inArray {
				inArray = false
			}
		}
	}
	if len(vals) != 4 {
		return CaptureRect{}, false
	}
	rect := CaptureRect{
		X: float32(vals[0]),
		Y: float32(vals[1]),
		W: float32(vals[2]),
		H: float32(vals[3]),
	}
	if !rect.Valid() {
		return CaptureRect{}, false
	}
	return rect, true
}
