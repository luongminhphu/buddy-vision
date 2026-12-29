// Puts the kernel to work the way Buddy Vision's server does: many goroutines, timers, garbage, and another program that
// is asked over pipes, as server/faces.go asks bv-face.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

func must(err error) {
	if err != nil {
		fmt.Println("FAILED:", err)
		os.Exit(1)
	}
}

func check(ok bool, what string, more ...any) {
	if !ok {
		must(fmt.Errorf(what, more...))
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "echo" { // the other end of the pipes
		_, err := io.Copy(os.Stdout, os.Stdin)
		must(err)
		return
	}
	start := time.Now()
	fmt.Printf("%d processors, %s\n", runtime.NumCPU(), runtime.Version())
	work()
	timers()
	mistakes()
	children()
	fmt.Printf("together: all fine after %d ms\n", time.Since(start).Milliseconds())
	if len(os.Args) > 1 {
		faces(os.Args[1:])
	}
}

// work keeps every processor busy, with much garbage and many hands reaching for the same things.
func work() {
	want := sha256.Sum256(bytes.Repeat([]byte{7}, 1<<16))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var sum, sent int
	line := make(chan int)
	for i := range 64 {
		wg.Go(func() {
			for range 5 {
				check(sha256.Sum256(bytes.Repeat([]byte{7}, 1<<16)) == want, "a wrong sum in %d", i)
				mu.Lock()
				sum++
				mu.Unlock()
				line <- 1
			}
		})
	}
	go func() { wg.Wait(); close(line) }()
	for n := range line {
		sent += n
	}
	check(sum == 320 && sent == 320, "%d and %d of 320", sum, sent)
	// One that never pauses must not stop the garbage from being collected: this needs signals.
	var stop atomic.Bool
	for range runtime.NumCPU() + 1 {
		go func() {
			for x := 1; !stop.Load(); {
				for range 1 << 30 {
					x = x*3 + 1
				}
				runtime.KeepAlive(x)
			}
		}()
	}
	for range 3 {
		runtime.GC()
	}
	stop.Store(true)
}

func timers() {
	var late atomic.Int64
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			want := time.Duration(i%10+1) * 10 * time.Millisecond
			start := time.Now()
			time.Sleep(want)
			got := time.Since(start)
			check(got >= want, "slept %v of %v", got, want)
			late.Store(max(late.Load(), int64(got-want)))
		})
	}
	wg.Wait()
	fmt.Printf("timers: at most %.1f ms late\n", float64(late.Load())/1e6)
}

func mistakes() {
	defer func() { check(recover() != nil, "following a null pointer went unnoticed") }()
	var p *[4]int
	fmt.Println(p[len(os.Args)%4])
}

func children() {
	big := bytes.Repeat([]byte("Buddy Vision "), 100_000)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 3 {
				cmd := exec.Command(os.Args[0], "echo")
				cmd.Stdin = bytes.NewReader(big[:len(big)-i])
				out, err := cmd.Output()
				must(err)
				check(bytes.Equal(out, big[:len(big)-i]), "a child gave back %d bytes of %d", len(out), len(big)-i)
			}
		})
	}
	wg.Wait()
	// One that hangs is stopped.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "echo")
	in, err := cmd.StdinPipe()
	must(err)
	defer in.Close()
	err = cmd.Run()
	check(err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded), "a child that hangs: %v", err)
	_, err = exec.Command("not/here").Output()
	check(errors.Is(err, os.ErrNotExist), "a program that is missing: %v", err)
}

// faces asks bv-face: <bv-face> <models> <picture> <how many at a time>. Meanwhile this program goes on with its own.
func faces(args []string) {
	picture, err := os.ReadFile(args[2])
	must(err)
	many := 1
	fmt.Sscan(args[3], &many)
	var beats atomic.Int64
	var worst time.Duration
	go func() {
		for last := time.Now(); ; beats.Add(1) {
			time.Sleep(10 * time.Millisecond)
			worst, last = max(worst, time.Since(last)-10*time.Millisecond), time.Now()
		}
	}()
	start := time.Now()
	var wg sync.WaitGroup
	answers := make([]string, many)
	for i := range many {
		wg.Go(func() {
			cmd := exec.Command(args[0], args[1], "people")
			in, err := cmd.StdinPipe()
			out, err2 := cmd.StdoutPipe()
			must(errors.Join(err, err2, cmd.Start()))
			_, err = in.Write(append(binary.BigEndian.AppendUint32([]byte{3}, uint32(len(picture))), picture...))
			must(err)
			answers[i], err = bufio.NewReader(out).ReadString('\n')
			must(err)
			in.Close()
			must(cmd.Wait())
		})
	}
	wg.Wait()
	check(len(slices.Compact(answers)) == 1, "different answers")
	fmt.Printf("faces: %d at a time in %d ms; this program ran %d times meanwhile, at most %.1f ms late\n%s", many, time.Since(start).Milliseconds(), beats.Load(), float64(worst)/1e6, answers[0])
}
