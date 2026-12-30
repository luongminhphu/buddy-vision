package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"os/exec"
	"strconv"
)

// shrink bounds what is sent: camera pictures reach 4K, which costs more and can pass API limits.
// A higher quality number makes a smaller and rougher picture, as ffmpeg counts it.
func shrink(ctx context.Context, picture []byte, width, quality int) ([]byte, error) {
	if small := shrinkHere(picture, width, quality); small != nil {
		return small, nil
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", "pipe:0", "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", width), "-frames:v", "1", "-q:v", strconv.Itoa(quality), "-f", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(picture)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("shrink picture: %w: %s", err, stderr.String())
	}
	return out.Bytes(), nil
}

const maxHere = 50_000_000 // pixels; a header may claim any size

// shrinkHere spares the start of ffmpeg, which takes as long as the work. It returns nil for what only ffmpeg reads: other
// kinds of pictures, and those of cameras that are careless about JPEG.
func shrinkHere(picture []byte, width, quality int) []byte {
	size, err := jpeg.DecodeConfig(bytes.NewReader(picture))
	if err != nil || size.Width*size.Height > maxHere {
		return nil
	}
	whole, err := jpeg.Decode(bytes.NewReader(picture))
	from, ok := whole.(*image.YCbCr)
	if err != nil || !ok {
		return nil
	}
	w := min(width, size.Width)
	h := max(2, (size.Height*w+size.Width)/(2*size.Width)*2) // even, as ffmpeg makes it
	to := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	average(to.Y, to.YStride, w, h, from.Y, from.YStride, size.Width, size.Height)
	// The colours have fewer dots than the picture, in a way that differs between cameras.
	colours := from.COffset(size.Width-1, size.Height-1)
	cw, ch := colours%from.CStride+1, colours/from.CStride+1
	average(to.Cb, to.CStride, (w+1)/2, h/2, from.Cb, from.CStride, cw, ch)
	average(to.Cr, to.CStride, (w+1)/2, h/2, from.Cr, from.CStride, cw, ch)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, to, &jpeg.Options{Quality: max(40, 91-4*quality)}); err != nil { // about as large as ffmpeg's
		return nil
	}
	return out.Bytes()
}

// average gives each dot the mean of the area that it covers in the larger plane.
func average(to []uint8, toStride, tw, th int, from []uint8, stride, fw, fh int) {
	const one = 256 // the weight of a dot that is covered whole
	type part struct{ first, last, head, tail int }
	split := func(n, of, size int) part { // of the dots 0 to size, those under dot n
		a, b := n*size*one/of, (n+1)*size*one/of
		p := part{a / one, (b - 1) / one, one - a%one, (b-1)%one + 1}
		if p.first == p.last {
			p.head, p.tail = b-a, 0
		}
		return p
	}
	columns := make([]part, tw)
	for x := range columns {
		columns[x] = split(x, tw, fw)
	}
	sums, row := make([]uint64, tw), make([]uint32, tw)
	read := -1 // which line of the larger plane row holds: two dots may share one
	for y := range th {
		p := split(y, th, fh)
		clear(sums)
		for line := p.first; line <= p.last; line++ {
			if line != read {
				dots := from[line*stride:][:fw]
				for x, c := range columns {
					sum := uint32(dots[c.first]) * uint32(c.head)
					if c.last > c.first {
						whole := uint32(0)
						for _, d := range dots[c.first+1 : c.last] {
							whole += uint32(d)
						}
						sum += whole*one + uint32(dots[c.last])*uint32(c.tail)
					}
					row[x] = sum
				}
				read = line
			}
			weight := uint64(one)
			if line == p.first {
				weight = uint64(p.head)
			} else if line == p.last {
				weight = uint64(p.tail)
			}
			for x, v := range row {
				sums[x] += uint64(v) * weight
			}
		}
		rows := (p.last-p.first-1)*one + p.head + p.tail
		if p.first == p.last {
			rows = p.head
		}
		for x, c := range columns {
			covers := (c.last-c.first-1)*one + c.head + c.tail
			if c.first == c.last {
				covers = c.head
			}
			area := uint64(covers * rows)
			to[y*toStride+x] = uint8((sums[x] + area/2) / area)
		}
	}
}
