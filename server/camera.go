package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// bv-camera (camera/, in Rust) reads a camera's video without holding a frame back. ffmpeg waits for the next
// frame to know that one is complete, twice, and takes ten times the CPU. It still reads the cameras that
// bv-camera cannot, encodes formats that players do not know, and turns telephone sound into AAC.

const cameraReader = "bv-camera"

// errReader means that another program may still read this camera.
var errReader = errors.New("this camera needs ffmpeg")

const maxFrame = 16 << 20

func (s *stream) readCamera(ctx context.Context, addr string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addr, err := forPlayer(ctx, addr)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, cameraReader)
	cmd.Stdin = strings.NewReader(addr + "\n") // not an argument: those are for everyone on the machine to see
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: %v", errReader, err)
	}
	err = s.serveCamera(ctx, bufio.NewReaderSize(io.TeeReader(out, s.tally), 256<<10))
	cancelled := ctx.Err() != nil
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		cancel() // it still runs, and what it sent was no good
		cmd.Wait()
		if cancelled {
			return err
		}
		return fmt.Errorf("%w: %v", errReader, err)
	}
	cmd.Wait()
	why := lastWords(stderr.String(), 500)
	switch cmd.ProcessState.ExitCode() {
	case 2:
		return fmt.Errorf("%w: %s", errCameraAuth, why)
	case 3:
		return fmt.Errorf("%w: %s", errCameraUnreachable, why)
	}
	return fmt.Errorf("%w: %s", errReader, why)
}

// serveCamera passes on what bv-camera writes.
func (s *stream) serveCamera(ctx context.Context, in *bufio.Reader) error {
	line, err := in.ReadBytes('\n')
	if err != nil {
		return err
	}
	var about struct {
		Video, Audio, Config string
		Rate, Channels       int
	}
	if err := json.Unmarshal(line, &about); err != nil {
		return err
	}
	var config *mpeg4audio.AudioSpecificConfig
	convert := false
	switch about.Audio {
	case "aac":
		raw, _ := hex.DecodeString(about.Config)
		config = &mpeg4audio.AudioSpecificConfig{}
		if config.Unmarshal(raw) != nil {
			config = nil // the picture matters more
		}
	case "pcma", "pcmu":
		config, convert = &mpeg4audio.AudioSpecificConfig{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 44100, ChannelConfig: 1, ChannelCount: 1}, true
	}
	out, err := s.outlet(about.Video == "h265", config)
	if err != nil {
		return err
	}
	defer out.close()

	var phone *phoneSound
	defer func() {
		if phone != nil {
			phone.close()
		}
	}()
	// A camera tells when to show a frame. Players also need when to decode it, which differs with B-frames.
	dts264, dts265 := h264.NewDTSExtractor(), h265.NewDTSExtractor()
	var head [13]byte
	for {
		if _, err := io.ReadFull(in, head[:]); err != nil {
			return err
		}
		at, size := int64(binary.BigEndian.Uint64(head[1:])), binary.BigEndian.Uint32(head[9:])
		if size > maxFrame {
			return fmt.Errorf("a frame of %d bytes", size)
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(in, data); err != nil {
			return err
		}
		switch {
		case head[0] == 'V':
			var frame h264.AVCC // H.265 is packed the same way
			if frame.Unmarshal(data) != nil {
				continue
			}
			var dts int64
			if about.Video == "h265" {
				dts, err = dts265.Extract(frame, at)
			} else {
				dts, err = dts264.Extract(frame, at)
			}
			if err != nil {
				dts = at // before the first whole picture, or a camera that numbers its frames oddly
			}
			if err := out.picture(at, dts, frame); err != nil {
				return err
			}
		case convert && s.listened():
			if phone == nil {
				if phone, err = newPhoneSound(ctx, about.Audio, about.Rate, about.Channels, out); err != nil {
					return err
				}
			}
			phone.write(at, data)
		case convert:
			if phone != nil {
				go phone.close() // it waits for the converter, and the pictures must not
				phone = nil
			}
		case config != nil:
			if err := out.sound(at, [][]byte{data}); err != nil {
				return err
			}
		}
	}
}

// phoneSound turns the telephone sound (G.711) of many cameras into AAC, the only kind that players take.
type phoneSound struct {
	in      io.WriteCloser
	chunks  chan []byte
	start   chan int64 // the time of the first sound
	silence byte
	rate    int64 // bytes a second
	begun   bool
	next    int64 // where the sound so far ends
	done    chan struct{}
}

func newPhoneSound(ctx context.Context, kind string, rate, channels int, out *outlet) (*phoneSound, error) {
	format, silence := "alaw", byte(0xd5)
	if kind == "pcmu" {
		format, silence = "mulaw", 0xff
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-probesize", "32", "-analyzeduration", "0", "-fflags", "nobuffer",
		"-f", format, "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "-i", "pipe:0",
		"-c:a", "aac", "-ac", "1", "-ar", "44100", "-f", "adts", "-flush_packets", "1", "pipe:1")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	aac, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &phoneSound{in: in, chunks: make(chan []byte, 100), start: make(chan int64, 1), silence: silence, rate: int64(max(1, rate*channels)), done: make(chan struct{})}
	go func() { // a converter that hangs must not stop the picture
		defer spoke.Caught()
		for chunk := range p.chunks {
			if _, err := in.Write(chunk); err != nil {
				break
			}
		}
		in.Close()
		for range p.chunks {
		}
	}()
	go func() {
		defer spoke.Caught()
		defer close(p.done)
		defer cmd.Wait()
		read := bufio.NewReader(aac)
		var start int64
		for n := int64(0); ; n++ {
			frame, err := readADTS(read)
			if err != nil {
				return
			}
			if n == 0 {
				start = <-p.start
			}
			out.sound(start+n*mpeg4audio.SamplesPerAccessUnit*videoRate/44100, [][]byte{frame})
		}
	}()
	return p, nil
}

// write takes sound for a time. The converter only counts, so gaps are filled to keep it next to the picture.
func (p *phoneSound) write(at int64, data []byte) {
	if !p.begun {
		p.begun, p.next = true, at
		p.start <- at
	}
	if gap := at - p.next; gap > videoRate/10 {
		missing := min(gap, 60*videoRate) * p.rate / videoRate
		quiet := make([]byte, missing)
		for i := range quiet {
			quiet[i] = p.silence
		}
		data = append(quiet, data...)
		p.next = at - missing*videoRate/p.rate
	}
	select {
	case p.chunks <- data:
		p.next += int64(len(data)) * videoRate / p.rate
	default: // it cannot keep up; the gap is filled later
	}
}

func (p *phoneSound) close() {
	close(p.chunks)
	select {
	case <-p.done:
	case <-time.After(time.Second): // the context ends it
	}
}

// readADTS returns the next bare AAC frame.
func readADTS(r *bufio.Reader) ([]byte, error) {
	head, err := r.Peek(7)
	if err != nil {
		return nil, err
	}
	size := int(head[3]&3)<<11 | int(head[4])<<3 | int(head[5])>>5
	skip := 7
	if head[1]&1 == 0 {
		skip = 9 // with a checksum
	}
	if head[0] != 0xff || head[1]&0xf0 != 0xf0 || size < skip {
		return nil, errors.New("not AAC")
	}
	frame := make([]byte, size)
	if _, err := io.ReadFull(r, frame); err != nil {
		return nil, err
	}
	return frame[skip:], nil
}
