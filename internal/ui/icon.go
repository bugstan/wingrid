package ui

// .ico parsing: picks an image by size (the tray uses the system small icon size, notifications and dialogs the large one)
// and decodes 32-bit BMP images to premultiplied BGRA for the popup panel.

import (
	"encoding/binary"
	"errors"

	"github.com/bugstan/wingrid/internal/i18n"
)

// IcoEntry is one image of an .ico file; Data is the image data (a DIB starting with BITMAPINFOHEADER) and can be passed
// to CreateIconFromResourceEx as is.
type IcoEntry struct {
	W, H int
	Data []byte
}

// ParseICO parses the directory of an .ico file.
func ParseICO(b []byte) ([]IcoEntry, error) {
	if len(b) < 6 || binary.LittleEndian.Uint16(b[0:]) != 0 || binary.LittleEndian.Uint16(b[2:]) != 1 {
		return nil, errors.New(i18n.T("not an .ico file", "不是 .ico 文件"))
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	if n == 0 || len(b) < 6+16*n {
		return nil, errors.New(i18n.T("incomplete .ico directory", ".ico 目录不完整"))
	}
	out := make([]IcoEntry, 0, n)
	for i := 0; i < n; i++ {
		e := b[6+16*i:]
		w, h := int(e[0]), int(e[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		size, off := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
		if uint64(off)+uint64(size) > uint64(len(b)) {
			return nil, errors.New(i18n.T(".ico image out of bounds", ".ico 图像越界"))
		}
		out = append(out, IcoEntry{W: w, H: h, Data: b[off : off+size]})
	}
	return out, nil
}

// PickEntry picks the best image for size: the smallest one at least size wide (downscaling is sharper than upscaling),
// or the largest one if all are smaller.
func PickEntry(es []IcoEntry, size int) int {
	best := -1
	for i, e := range es {
		if best < 0 {
			best = i
			continue
		}
		a := es[best].W
		if (e.W >= size && (a < size || e.W < a)) || (a < size && e.W > a) {
			best = i
		}
	}
	return best
}

// DecodeEntry decodes a 32-bit BMP image to premultiplied BGRA (top-down).
func DecodeEntry(e IcoEntry) (pix []uint8, w, h int, err error) {
	d := e.Data
	if len(d) < 40 {
		return nil, 0, 0, errors.New(i18n.T("icon image too short", "图标图像太短"))
	}
	hdr := binary.LittleEndian.Uint32(d[0:])
	w = int(int32(binary.LittleEndian.Uint32(d[4:])))
	h = int(int32(binary.LittleEndian.Uint32(d[8:]))) / 2 // the height includes the AND mask
	bpp := binary.LittleEndian.Uint16(d[14:])
	if bpp != 32 || w <= 0 || h <= 0 {
		return nil, 0, 0, errors.New(i18n.T("only 32-bit icon images are supported", "只支持 32 位图标图像"))
	}
	px := d[hdr:]
	if len(px) < w*h*4 {
		return nil, 0, 0, errors.New(i18n.T("incomplete icon pixels", "图标像素不完整"))
	}
	pix = make([]uint8, w*h*4)
	for y := 0; y < h; y++ {
		src := px[(h-1-y)*w*4:] // BMP rows are bottom-up
		for x := 0; x < w; x++ {
			s := src[x*4 : x*4+4]
			a := uint32(s[3])
			o := (y*w + x) * 4
			pix[o] = uint8((uint32(s[0])*a + 127) / 255)
			pix[o+1] = uint8((uint32(s[1])*a + 127) / 255)
			pix[o+2] = uint8((uint32(s[2])*a + 127) / 255)
			pix[o+3] = s[3]
		}
	}
	return pix, w, h, nil
}

// ResizeBox scales a premultiplied BGRA image to dw x dh by area averaging. Meant for shrinking icons; enlarging gives
// a smoothed nearest-neighbor result.
func ResizeBox(pix []uint8, w, h, dw, dh int) []uint8 {
	out := make([]uint8, dw*dh*4)
	sx, sy := float64(w)/float64(dw), float64(h)/float64(dh)
	for y := 0; y < dh; y++ {
		y0, y1 := float64(y)*sy, float64(y+1)*sy
		for x := 0; x < dw; x++ {
			x0, x1 := float64(x)*sx, float64(x+1)*sx
			var acc [4]float64
			var area float64
			for j := int(y0); j < h && float64(j) < y1; j++ {
				fy := min(y1, float64(j+1)) - max(y0, float64(j))
				for i := int(x0); i < w && float64(i) < x1; i++ {
					f := (min(x1, float64(i+1)) - max(x0, float64(i))) * fy
					if f <= 0 {
						continue
					}
					p := pix[(j*w+i)*4:]
					for n := 0; n < 4; n++ {
						acc[n] += float64(p[n]) * f
					}
					area += f
				}
			}
			for n := 0; n < 4 && area > 0; n++ {
				out[(y*dw+x)*4+n] = clamp8(acc[n] / area)
			}
		}
	}
	return out
}

// IconImage returns a size x size premultiplied BGRA image from .ico bytes (best matching entry, scaled if its size differs).
func IconImage(ico []byte, size int) ([]uint8, error) {
	es, err := ParseICO(ico)
	if err != nil {
		return nil, err
	}
	pix, w, h, err := DecodeEntry(es[PickEntry(es, size)])
	if err != nil {
		return nil, err
	}
	if w == size && h == size {
		return pix, nil
	}
	return ResizeBox(pix, w, h, size, size), nil
}
