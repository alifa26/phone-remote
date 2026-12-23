package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"sync"
)

// The picture is handled in horizontal bands. Only the changed part of each band
// is shrunk and compressed, and the bands are done side by side on all cores.
const bandHeight = 96 // a multiple of 16, so JPEG blocks line up and no seams show

type encoder struct {
	last       []byte // the previous screen, BGRA
	w, h       int    // screen size
	outW, outH int    // picture size sent to the phone
	cols, rows []share
	seen       view
}

// view is where the cursor is, and on which screen.
type view struct {
	pos             point
	area            rect
	screen, screens int
}

// share says how one screen row or column is divided over the smaller picture:
// `part` of 256 goes to `to`, the rest to the one after it.
type share struct{ to, part int }

func shares(from, to int) []share {
	s := make([]share, from)
	for i := range s {
		start, end := i*to, (i+1)*to // in units of 1/from of a picture pixel
		at := start / from
		s[i] = share{at, 256}
		if edge := (at + 1) * from; end > edge {
			s[i].part = (edge - start) * 256 / to
		}
	}
	return s
}

type patch struct {
	x, y, w, h int
	jpeg       bytes.Buffer
}

// frame returns the message for the phone, or nil when nothing changed.
//
// All numbers are little endian. Header, uint16 each: cursor x, y, screen width,
// height, picture width, height, number of patches, screen number (from 0),
// number of screens. Then for each patch: x, y,
// width, height (uint16), length (uint32) and a JPEG.
func (e *encoder) frame(pix []byte, w, h, maxW int, whole bool, v view) ([]byte, bool) {
	outW, outH := w, h
	if w > maxW {
		outW, outH = maxW, max(1, h*maxW/w)
	}
	if e.w != w || e.h != h || e.outW != outW || e.outH != outH {
		*e = encoder{last: make([]byte, len(pix)), w: w, h: h, outW: outW, outH: outH, cols: shares(w, outW), rows: shares(h, outH)}
		whole = true
	}

	patches := make([]*patch, (outH+bandHeight-1)/bandHeight)
	var wg sync.WaitGroup
	for i := range patches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			patches[i] = e.band(pix, i*bandHeight, min((i+1)*bandHeight, outH), whole)
		}()
	}
	wg.Wait()
	copy(e.last, pix)

	size, count := 18, 0
	for _, p := range patches {
		if p != nil {
			count++
			size += 12 + p.jpeg.Len()
		}
	}
	if count == 0 && v == e.seen {
		return nil, whole
	}
	e.seen = v

	out := make([]byte, 0, size)
	put := func(vs ...int) {
		for _, v := range vs {
			out = binary.LittleEndian.AppendUint16(out, uint16(min(max(v, 0), 65535)))
		}
	}
	put(int(v.pos.x-v.area.left), int(v.pos.y-v.area.top), w, h, outW, outH, count, v.screen, v.screens)
	for _, p := range patches {
		if p != nil {
			put(p.x, p.y, p.w, p.h)
			out = binary.LittleEndian.AppendUint32(out, uint32(p.jpeg.Len()))
			out = append(out, p.jpeg.Bytes()...)
		}
	}
	return out, whole
}

// band compresses the changed part of picture rows y0 to y1, or returns nil.
func (e *encoder) band(pix []byte, y0, y1 int, whole bool) *patch {
	// Screen rows and columns that feed this part of the picture.
	top, bottom := y0*e.h/e.outH, min((y1*e.h+e.outH-1)/e.outH, e.h)
	left, right := 0, e.w
	if !whole {
		left, right = e.w, 0
		stride := e.w * 4
		for y := top; y < bottom; y++ {
			a, b := pix[y*stride:(y+1)*stride], e.last[y*stride:(y+1)*stride]
			if bytes.Equal(a, b) {
				continue
			}
			for x := 0; x < left; x++ {
				if [4]byte(a[x*4:]) != [4]byte(b[x*4:]) {
					left = x
				}
			}
			for x := e.w - 1; x >= right; x-- {
				if [4]byte(a[x*4:]) != [4]byte(b[x*4:]) {
					right = x + 1
				}
			}
		}
		if left >= right {
			return nil
		}
	}
	x0 := left * e.outW / e.w &^ 15 // whole JPEG blocks
	x1 := min(((right*e.outW+e.w-1)/e.w+15)&^15, e.outW)
	p := &patch{x: x0, y: y0, w: x1 - x0, h: y1 - y0}
	img := image.NewRGBA(image.Rect(0, 0, p.w, p.h))
	if e.outW == e.w {
		for y := range p.h {
			src := pix[((y0+y)*e.w+x0)*4:]
			dst := img.Pix[y*img.Stride : (y+1)*img.Stride]
			for i := 0; i < len(dst); i += 4 {
				dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 255
			}
		}
	} else {
		e.shrink(img, pix, x0, y0, top, bottom)
	}
	jpeg.Encode(&p.jpeg, img, &jpeg.Options{Quality: 70})
	return p
}

// shrink averages screen pixels into img, whose corner is at x0, y0 of the picture.
func (e *encoder) shrink(img *image.RGBA, pix []byte, x0, y0, top, bottom int) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	left, right := x0*e.w/e.outW, min(((x0+w)*e.w+e.outW-1)/e.outW, e.w)
	sums := make([]uint32, w*h*3)
	line := make([]uint32, (w+2)*3) // one spare pixel at each end
	for y := top; y < bottom; y++ {
		clear(line)
		src := pix[(y*e.w+left)*4 : (y*e.w+right)*4]
		for i, c := range e.cols[left:right] {
			px := src[i*4 : i*4+4]
			b, g, r := uint32(px[0]), uint32(px[1]), uint32(px[2])
			at := (c.to - x0 + 1) * 3
			part := uint32(c.part)
			l := line[at : at+3]
			l[0] += r * part
			l[1] += g * part
			l[2] += b * part
			if part < 256 {
				rest := 256 - part
				l = line[at+3 : at+6]
				l[0] += r * rest
				l[1] += g * rest
				l[2] += b * rest
			}
		}
		row := e.rows[y]
		add := func(to, part int) {
			if to < y0 || to >= y0+h || part == 0 {
				return
			}
			out := sums[(to-y0)*w*3 : (to-y0+1)*w*3]
			for i := range out {
				out[i] += line[i+3] >> 4 * uint32(part) >> 4
			}
		}
		add(row.to, row.part)
		add(row.to+1, 256-row.part)
	}
	// Each sum is value * 256 * (screen pixels per picture pixel).
	scale := uint64(float64(1<<24) / 256 * float64(e.outW) * float64(e.outH) / float64(e.w) / float64(e.h))
	for i, j := 0, 0; i < len(sums); i, j = i+3, j+4 {
		d := img.Pix[j : j+4]
		d[0] = uint8(min((uint64(sums[i])*scale+1<<23)>>24, 255))
		d[1] = uint8(min((uint64(sums[i+1])*scale+1<<23)>>24, 255))
		d[2] = uint8(min((uint64(sums[i+2])*scale+1<<23)>>24, 255))
		d[3] = 255
	}
}
