package main

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"math/rand"
	"testing"
)

// screen draws smooth colours plus some text-like noise.
func screen(w, h int) []byte {
	p := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			i := (y*w + x) * 4
			p[i], p[i+1], p[i+2] = byte(x*255/w), byte(y*255/h), 200
		}
	}
	return p
}

// show applies a frame the way the phone does.
func show(t *testing.T, f []byte, pic []byte) (int, int, int) {
	u := func(i int) int { return int(binary.LittleEndian.Uint16(f[i:])) }
	w, h, n := u(8), u(10), u(12)
	at := 18
	for range n {
		x, y, pw, ph, size := u(at), u(at+2), u(at+4), u(at+6), int(binary.LittleEndian.Uint32(f[at+8:]))
		img, err := jpeg.Decode(bytes.NewReader(f[at+12 : at+12+size]))
		if err != nil || img.Bounds().Dx() != pw || img.Bounds().Dy() != ph {
			t.Fatal("bad patch", err, img.Bounds(), pw, ph)
		}
		for j := range ph {
			for i := range pw {
				r, g, b, _ := img.At(i, j).RGBA()
				o := ((y+j)*w + x + i) * 3
				pic[o], pic[o+1], pic[o+2] = byte(r>>8), byte(g>>8), byte(b>>8)
			}
		}
		at += 12 + size
	}
	if at != len(f) {
		t.Fatal("trailing bytes")
	}
	return w, h, n
}

func TestFrames(t *testing.T) {
	for _, c := range [][3]int{{1920, 1080, 1280}, {1920, 1080, 1920}, {2560, 1440, 1280}, {3840, 2160, 960}, {1366, 768, 1280}, {1080, 1920, 960}} {
		w, h, maxW := c[0], c[1], c[2]
		var e encoder
		p := screen(w, h)
		pic := make([]byte, w*h*3)
		f, whole := e.frame(p, w, h, maxW, false, view{})
		if !whole {
			t.Fatal("the first frame must be whole")
		}
		ow, oh, _ := show(t, f, pic)
		check := func(when string) {
			worst := 0
			for y := 2; y < oh-2; y += 3 {
				for x := 2; x < ow-2; x += 3 {
					s := ((y*h/oh)*w + x*w/ow) * 4
					for k := range 3 {
						d := int(pic[(y*ow+x)*3+k]) - int(p[s+2-k])
						worst = max(worst, d, -d)
					}
				}
			}
			if worst > 14 {
				t.Errorf("%v %s: colours off by %d", c, when, worst)
			}
		}
		check("whole")
		if f, _ := e.frame(p, w, h, maxW, false, view{}); f != nil {
			t.Error("sent a frame with no change")
		}
		// Change one block, big enough to compare away from its edges.
		for y := h / 2; y < h/2+90; y++ {
			for x := w / 3; x < w/3+200; x++ {
				p[(y*w+x)*4] = p[(y*w+x)*4] + 6
			}
		}
		f, _ = e.frame(p, w, h, maxW, false, view{})
		if _, _, n := show(t, f, pic); n < 1 || n > 3 {
			t.Error("patches for one small change:", n)
		}
		check("after a change")
		f, _ = e.frame(p, w, h, maxW, false, view{pos: point{5, 5}})
		if len(f) != 18 {
			t.Error("a cursor move alone should be tiny, got", len(f))
		}
	}
}

func benchmark(b *testing.B, whole bool) {
	p := screen(1920, 1080)
	for range 300000 {
		p[rand.Intn(len(p))] = 0
	}
	var e encoder
	e.frame(p, 1920, 1080, 1280, true, view{})
	for i := range b.N {
		p[(500*1920+700)*4] = byte(i)
		p[(530*1920+720)*4] = byte(i)
		e.frame(p, 1920, 1080, 1280, whole, view{})
	}
}
func BenchmarkWhole(b *testing.B) { benchmark(b, true) }
func BenchmarkSmall(b *testing.B) { benchmark(b, false) }
