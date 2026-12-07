// Package dds reconstructs linear CryEngine DX10 texture streams.
package dds

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const headerSize = 148
const splitFlag = 0x200000

var errLegacy = errors.New("legacy DDS")

var blockBytes = map[uint32]int64{
	71: 8, 72: 8, 74: 16, 75: 16, 77: 16, 78: 16,
	80: 8, 81: 8, 83: 16, 84: 16, 95: 16, 96: 16, 98: 16, 99: 16,
}
var pixelBytes = map[uint32]int64{28: 4, 29: 4, 41: 4, 65: 1}

type texture struct {
	topLevelPart          string
	alphaParts            int
	missingMips           []string
	faces                 int
	path                  string
	header                [headerSize]byte
	width, height, format uint32
	sizes                 []int64
	streamed              int
}

func readTexture(path string) (*texture, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	t := &texture{path: path, faces: 1}
	var raw bytes.Buffer
	meta, err := ParseMeta(io.TeeReader(io.LimitReader(f, headerSize), &raw))
	if err != nil {
		return nil, err
	}
	copy(t.header[:], raw.Bytes())
	h := meta.Header
	if h.Size != 124 || h.PixelFormat.Size != 32 {
		return nil, fmt.Errorf("invalid DDS header")
	}
	cry := h.Reserved2 == 0x43525946
	flags := uint32(0)
	if cry {
		flags = h.Reserved1[1]
	}
	if meta.HeaderDxt10 == nil {
		if flags&splitFlag != 0 || h.Caps2&0xFE00 != 0 || h.Depth > 1 {
			return nil, fmt.Errorf("streamed, cube and volume legacy DDS layouts are unsupported")
		}
		return nil, errLegacy
	}
	dx := meta.HeaderDxt10
	t.width, t.height, t.format = h.Width, h.Height, dx.DxgiFormat
	mips := max(uint32(1), h.MipMapCount)
	if t.width == 0 || t.height == 0 || t.width > 16384 || t.height > 16384 || mips > 15 {
		return nil, fmt.Errorf("unsupported dimensions or mip count")
	}
	if dx.ResourceDimension != 3 || h.Depth > 1 {
		return nil, fmt.Errorf("only 2D textures and single cubemaps are supported")
	}
	if dx.MiscFlag&4 != 0 {
		t.faces = 6
	}
	// CryEngine writes the face count into arraySize for a single cube.
	if dx.ArraySize != 1 && !(cry && t.faces == 6 && dx.ArraySize == 6) {
		return nil, fmt.Errorf("unsupported texture array size %d", dx.ArraySize)
	}
	if t.faces == 6 && (t.width != t.height || h.Caps2&0xFE00 != 0xFE00) {
		return nil, fmt.Errorf("incomplete or nonsquare cubemap")
	}
	if t.faces == 1 && h.Caps2&0xFE00 != 0 {
		return nil, fmt.Errorf("inconsistent cubemap flags")
	}
	if flags&0x80000 != 0 {
		return nil, fmt.Errorf("tiled texture requires untiling")
	}
	if blockBytes[t.format] == 0 && pixelBytes[t.format] == 0 {
		return nil, fmt.Errorf("unsupported DXGI format %d", t.format)
	}
	persistent := min(mips, max(uint32(3), uint32(t.header[116])))
	if flags&splitFlag != 0 {
		t.streamed = int(mips - persistent)
	}
	for mip := uint32(0); mip < mips; mip++ {
		w, h := int64(max(uint32(1), t.width>>mip)), int64(max(uint32(1), t.height>>mip))
		size := ((w + 3) / 4) * ((h + 3) / 4) * blockBytes[t.format]
		if pixels := pixelBytes[t.format]; pixels != 0 {
			size = w * h * pixels
		}
		t.sizes = append(t.sizes, size)
	}
	t.detectParentNumberedAlpha()
	return t, nil
}

func (t *texture) get(offset int) uint32 {
	return binary.LittleEndian.Uint32(t.header[offset:])
}

func (t *texture) normalized(preview, singleFace bool) []byte {
	header := t.header
	clear(header[32:76])
	clear(header[116:128])
	put := func(offset int, value uint32) { binary.LittleEndian.PutUint32(header[offset:], value) }
	put(140, 1)
	put(28, uint32(len(t.sizes)))
	if pixels := pixelBytes[t.format]; pixels != 0 {
		put(8, (t.get(8)|8)&^0x80000)
		put(20, t.width*uint32(pixels))
	}
	if t.topLevelPart != "" {
		put(28, 1)
		put(8, binary.LittleEndian.Uint32(header[8:])&^0x20000)
		put(108, 0x1000)
	}
	if preview && t.format == 65 {
		put(128, 61)
	} // A8 bytes viewed as R8 grayscale.
	if singleFace {
		put(112, 0)
		put(136, 0)
	}
	return header[:]
}

func (t *texture) retain() bool {
	return t.format == 95 || t.format == 96 || t.format == 41
}
