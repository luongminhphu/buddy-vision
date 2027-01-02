package spoke

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"testing"
)

func TestAverage(t *testing.T) {
	for _, x := range [][4]int{{1920, 1080, 960, 540}, {2560, 1440, 960, 540}, {101, 57, 40, 22}, {7, 5, 7, 5}, {3, 2, 5, 4}} {
		fw, fh, tw, th := x[0], x[1], x[2], x[3]
		stride := fw + 3
		from, to := make([]uint8, stride*fh), make([]uint8, tw*th)
		for i := range from {
			from[i] = uint8(rand.N(256))
		}
		average(to, tw, tw, th, from, stride, fw, fh)
		for range 200 {
			x, y := rand.N(tw), rand.N(th)
			left, right := float64(x*fw)/float64(tw), float64((x+1)*fw)/float64(tw)
			top, bottom := float64(y*fh)/float64(th), float64((y+1)*fh)/float64(th)
			sum := 0.
			for v := int(top); v < min(fh, int(math.Ceil(bottom))); v++ {
				for u := int(left); u < min(fw, int(math.Ceil(right))); u++ {
					sum += float64(from[v*stride+u]) * (min(right, float64(u+1)) - max(left, float64(u))) * (min(bottom, float64(v+1)) - max(top, float64(v)))
				}
			}
			if want := sum / (right - left) / (bottom - top); math.Abs(want-float64(to[y*tw+x])) > 2 {
				t.Fatalf("%v at %d,%d: %d, not %.1f", [4]int{fw, fh, tw, th}, x, y, to[y*tw+x], want)
			}
		}
	}
}

func TestShrinkHere(t *testing.T) {
	left, right := color.RGBA{200, 40, 40, 255}, color.RGBA{30, 60, 190, 255}
	for _, x := range []struct{ w, h, width, wantW, wantH int }{{2560, 1440, 960, 960, 540}, {704, 576, 960, 704, 576}, {1000, 333, 480, 480, 160}} {
		img := image.NewRGBA(image.Rect(0, 0, x.w, x.h))
		for i := range x.w * x.h {
			if c := left; i%x.w < x.w/2 {
				img.SetRGBA(i%x.w, i/x.w, c)
			} else {
				img.SetRGBA(i%x.w, i/x.w, right)
			}
		}
		var in bytes.Buffer
		jpeg.Encode(&in, img, nil)
		out, err := jpeg.Decode(bytes.NewReader(ShrinkHere(in.Bytes(), x.width, 4)))
		if err != nil || out.Bounds() != image.Rect(0, 0, x.wantW, x.wantH) {
			t.Fatalf("%v: %v %v", x, out, err)
		}
		for at, want := range map[int]color.RGBA{x.wantW / 4: left, x.wantW * 3 / 4: right} {
			r, g, b, _ := out.At(at, x.wantH/2).RGBA()
			for i, d := range []int{int(r>>8) - int(want.R), int(g>>8) - int(want.G), int(b>>8) - int(want.B)} {
				if d < -6 || d > 6 {
					t.Errorf("%v: colour %d at %d is off by %d", x, i, at, d)
				}
			}
		}
	}
	var in bytes.Buffer
	png.Encode(&in, image.NewGray(image.Rect(0, 0, 8, 8)))
	for name, other := range map[string][]byte{"PNG": in.Bytes(), "broken": []byte("\xff\xd8\xff\xe0 picture"), "nothing": nil} {
		if ShrinkHere(other, 960, 4) != nil {
			t.Errorf("%s was not left to ffmpeg", name)
		}
	}
}
