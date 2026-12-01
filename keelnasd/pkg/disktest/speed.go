// Package disktest reads a disk to see whether it is sound before it is used or passed through
// to a guest (check the hardware before passing a disk through, from the web page,
// also on a host booted from the ISO without installing). Read only: nothing on the disk changes.
//
// Speed: sequential reads at the start, middle and end (a hard disk's outer tracks are faster),
// random 4 KiB reads one at a time (a hard disk's seek time; a slow or erratic sector shows as a
// long one) and 32 at a time (an SSD's IOPS). Verdict (verdict.go): SMART, the self-test and the
// numbers read as "ok", "warn" or "bad", each with why.
package disktest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Speed is what the read tests measured.
type Speed struct {
	// SeqMBs: sequential read MB/s (10^6 bytes) at the start, the middle and the end
	SeqMBs [3]float64 `json:"seq_mbs"`
	// RandQD1: random 4 KiB reads one at a time: IOPS and latency in microseconds
	RandQD1IOPS float64 `json:"rand_qd1_iops"`
	LatAvgUs    float64 `json:"lat_avg_us"`
	LatP99Us    float64 `json:"lat_p99_us"`
	LatMaxUs    float64 `json:"lat_max_us"`
	// RandQD32IOPS: random 4 KiB reads 32 at a time
	RandQD32IOPS float64 `json:"rand_qd32_iops"`
	// ReadErrors: reads that failed (each one a sector the disk could not read)
	ReadErrors int      `json:"read_errors"`
	Errors     []string `json:"errors,omitempty"` // the first few, with their offsets
}

// Options say how much to read; the zero value is the defaults below.
type Options struct {
	SeqBytes  int64         // per place (start, middle, end); default 1 GiB
	RandTime  time.Duration // each random test; default 10 s
	BlockSize int           // the sequential reads' size; default 1 MiB
}

const (
	defSeq   = 1 << 30
	defRand  = 10 * time.Second
	defBlock = 1 << 20
	small    = 4096 // random reads: 4 KiB, aligned (sector sizes are 512 or 4096)
	maxErrs  = 8
)

// Progress gets the stage ("seq", "rand1", "rand32") and how far it is (0..1).
type Progress func(stage string, frac float64)

// Measure reads the disk at path (its raw device, e.g. /dev/ada0) of size bytes.
func Measure(ctx context.Context, path string, size int64, o Options, p Progress) (Speed, error) {
	var s Speed
	if o.SeqBytes <= 0 {
		o.SeqBytes = defSeq
	}
	if o.RandTime <= 0 {
		o.RandTime = defRand
	}
	if o.BlockSize <= 0 {
		o.BlockSize = defBlock
	}
	if p == nil {
		p = func(string, float64) {}
	}
	if size < int64(o.BlockSize)*4 {
		return s, fmt.Errorf("%s: %d bytes, too small to measure", path, size)
	}
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	var mu sync.Mutex
	readErr := func(off int64, err error) {
		mu.Lock()
		defer mu.Unlock()
		s.ReadErrors++
		if len(s.Errors) < maxErrs {
			s.Errors = append(s.Errors, fmt.Sprintf("byte %d: %v", off, err))
		}
	}
	// sequential: start, middle, end
	seq := min(o.SeqBytes, size/3) &^ int64(o.BlockSize-1)
	starts := [3]int64{0, (size/2 - seq/2) &^ int64(o.BlockSize-1), (size - seq) &^ int64(o.BlockSize-1)}
	buf := alignedBuf(o.BlockSize)
	defer freeBuf(buf)
	for i, at := range starts {
		t0 := time.Now()
		var done int64
		for done < seq {
			if ctx.Err() != nil {
				return s, ctx.Err()
			}
			n, err := f.ReadAt(buf, at+done)
			if err != nil && !(errors.Is(err, io.EOF) && n > 0) {
				readErr(at+done, err)
				n = len(buf) // go on past it
			}
			done += int64(n)
			p("seq", (float64(i)+float64(done)/float64(seq))/3)
		}
		s.SeqMBs[i] = float64(done) / time.Since(t0).Seconds() / 1e6
	}
	// random 4 KiB, one at a time
	blocks := size / small
	rnd := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))
	one := alignedBuf(small)
	defer freeBuf(one)
	var lat []float64
	t0 := time.Now()
	for time.Since(t0) < o.RandTime {
		if ctx.Err() != nil {
			return s, ctx.Err()
		}
		off := rnd.Int64N(blocks) * small
		t := time.Now()
		if _, err := f.ReadAt(one, off); err != nil {
			readErr(off, err)
			continue
		}
		lat = append(lat, float64(time.Since(t).Microseconds()))
		p("rand1", min(1, time.Since(t0).Seconds()/o.RandTime.Seconds()))
	}
	if len(lat) > 0 {
		s.RandQD1IOPS = float64(len(lat)) / time.Since(t0).Seconds()
		var sum float64
		for _, v := range lat {
			sum += v
		}
		s.LatAvgUs = sum / float64(len(lat))
		slices.Sort(lat)
		s.LatP99Us = lat[min(len(lat)-1, len(lat)*99/100)]
		s.LatMaxUs = lat[len(lat)-1]
	}
	// random 4 KiB, 32 at a time
	var n atomic.Int64
	var wg sync.WaitGroup
	t0 = time.Now()
	stop := t0.Add(o.RandTime)
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func(seed uint64) {
			defer wg.Done()
			r := rand.New(rand.NewPCG(seed, 2))
			b := alignedBuf(small)
			defer freeBuf(b)
			for time.Now().Before(stop) && ctx.Err() == nil {
				off := r.Int64N(blocks) * small
				if _, err := f.ReadAt(b, off); err != nil {
					readErr(off, err)
					continue
				}
				n.Add(1)
			}
		}(uint64(time.Now().UnixNano()) + uint64(w))
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for waiting := true; waiting; {
		select {
		case <-finished:
			waiting = false
		case <-tick.C:
			p("rand32", min(1, time.Since(t0).Seconds()/o.RandTime.Seconds()))
		}
	}
	if ctx.Err() != nil {
		return s, ctx.Err()
	}
	s.RandQD32IOPS = float64(n.Load()) / time.Since(t0).Seconds()
	p("rand32", 1)
	return s, nil
}
