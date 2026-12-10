package main

// Parallel gzip for .nii.gz output, the way pigz does it.
//
// compress/gzip deflates on one goroutine, and it was most of a conversion:
// measured 2026-12-10 on the sample series, writing .nii.gz took 6–14 times as
// long as writing .nii (a 419-slice CT: 0.9 s uncompressed, 12.6 s
// compressed), the decode pool idle behind a single compressing core.
//
// The stream is cut into blocks deflated independently, on as many cores as
// the run allows, and joined back in order. Each block but the last ends with a
// sync flush — an empty stored block, which byte-aligns the stream without
// ending it — so the joined blocks are one ordinary deflate stream, and the file
// one ordinary gzip member that every reader takes, not the concatenated
// members some readers stop after the first of. Each block is primed with the
// last 32 KiB of the one before (the whole deflate window), so matches reach
// back across a block boundary as they would in one stream; the cost of the
// split is five bytes of sync marker a block. The CRC and length in the
// trailer are of the uncompressed data, computed as it is written.
//
// Output depends only on the data, the level and the block size, never on how
// the blocks were scheduled.

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"runtime/debug"
)

const (
	// niftiGzipBlock is how much is deflated at a time: large enough that the
	// sync markers cost nothing (5 bytes a MiB), small enough to spread a
	// single volume across cores.
	niftiGzipBlock = 1 << 20
	// deflateWindow is how far back a deflate match may reach.
	deflateWindow = 32 << 10
	// niftiGzipLevel is the deflate level a .nii.gz is written at: the
	// fastest. Measured 2026-12-10 on a 209 MB CT volume (4 cores): level 6,
	// dcm2niix's default, 16.1 s on one core and 53.8 % of the size; level 3
	// 10.2 s, 54.5 %; level 1 3.7 s, 58.1 %. Files about 8 % larger for a
	// write about four times as fast, and the contents are the same at any
	// level.
	niftiGzipLevel = flate.BestSpeed
)

// errGzipClosed answers a Write or Close after Close.
var errGzipClosed = errors.New("gzip stream already closed")

type gzipBlock struct {
	done chan struct{}
	out  []byte
	err  error
}

// parallelGzip is an io.WriteCloser writing one gzip member to w. Blocks are
// deflated on goroutines that each hold one of tokens while they work, so the
// compression shares the run's CPU allowance with whatever else holds them; at
// most maxInFlight blocks are queued or in progress, which bounds memory.
// Not safe for concurrent use: one goroutine writes.
type parallelGzip struct {
	w           io.Writer
	level       int
	block       int
	tokens      cpuTokens
	maxInFlight int

	header  bool
	cur     []byte
	tail    []byte // last deflateWindow bytes before cur, the next block's dictionary
	pending []*gzipBlock
	crc     uint32
	size    uint32 // ISIZE: length modulo 2^32
	err     error
}

func newParallelGzip(w io.Writer, level, block int, tokens cpuTokens, maxInFlight int) *parallelGzip {
	return &parallelGzip{w: w, level: level, block: max(block, 1), tokens: tokens, maxInFlight: max(maxInFlight, 1)}
}

func (z *parallelGzip) Write(p []byte) (int, error) {
	if z.err != nil {
		return 0, z.err
	}
	z.crc = crc32.Update(z.crc, crc32.IEEETable, p)
	z.size += uint32(len(p))
	written := 0
	for len(p) > 0 {
		if z.cur == nil {
			z.cur = make([]byte, 0, z.block)
		}
		k := min(len(p), z.block-len(z.cur))
		z.cur = append(z.cur, p[:k]...)
		p = p[k:]
		written += k
		if len(z.cur) == z.block {
			if err := z.submit(false); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

// Close deflates what remains as the final block, writes every block in
// order and the trailer. It does not close w.
func (z *parallelGzip) Close() error {
	if z.err != nil {
		return z.err
	}
	if err := z.submit(true); err != nil {
		return err
	}
	for len(z.pending) > 0 {
		if err := z.writeOldest(); err != nil {
			return err
		}
	}
	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[0:], z.crc)
	binary.LittleEndian.PutUint32(trailer[4:], z.size)
	if _, err := z.w.Write(trailer[:]); err != nil {
		z.err = err
		return err
	}
	z.err = errGzipClosed
	return nil
}

// submit starts deflating the current block, then writes finished blocks
// until no more than maxInFlight remain.
func (z *parallelGzip) submit(final bool) error {
	data, dict := z.cur, z.tail
	z.cur = nil
	// The next block's dictionary: the last window of data before it. A block
	// is never shorter than the window except the final one, which has no
	// successor, so the tail of the current block alone is always enough.
	z.tail = data[max(0, len(data)-deflateWindow):]

	blk := &gzipBlock{done: make(chan struct{})}
	go func() {
		defer close(blk.done)
		defer func() {
			if r := recover(); r != nil {
				blk.err = fmt.Errorf("compression: panic: %v\n%s", r, debug.Stack())
			}
		}()
		defer z.tokens.hold()()
		defer lowerWorkerPriority()()
		blk.out, blk.err = deflateBlock(data, dict, z.level, final)
	}()
	z.pending = append(z.pending, blk)
	for len(z.pending) >= z.maxInFlight {
		if err := z.writeOldest(); err != nil {
			return err
		}
	}
	return nil
}

func (z *parallelGzip) writeOldest() error {
	blk := z.pending[0]
	z.pending = z.pending[1:]
	<-blk.done
	if blk.err != nil {
		z.err = blk.err
		return blk.err
	}
	if !z.header {
		// ID1 ID2, CM = deflate, no flags, no time, no extra flags, OS unknown —
		// what compress/gzip writes for an unnamed stream.
		if _, err := z.w.Write([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 255}); err != nil {
			z.err = err
			return err
		}
		z.header = true
	}
	if _, err := z.w.Write(blk.out); err != nil {
		z.err = err
		return err
	}
	return nil
}

// deflateBlock deflates one block primed with dict. A final block ends the
// stream; any other ends with a sync flush, leaving it byte-aligned and open.
func deflateBlock(data, dict []byte, level int, final bool) ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(len(data)/2 + 64)
	fw, err := flate.NewWriterDict(&buf, level, dict)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if final {
		err = fw.Close()
	} else {
		err = fw.Flush()
	}
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
