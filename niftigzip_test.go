package main

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"io"
	"math/rand"
	"testing"
)

// gzipTestData is part repetitive, part noise, so blocks both find matches
// (including ones reaching back into the previous block) and fail to.
func gzipTestData(n int) []byte {
	r := rand.New(rand.NewSource(7))
	b := make([]byte, n)
	for i := range b {
		switch (i / 5000) % 3 {
		case 0:
			b[i] = byte(i % 251)
		case 1:
			b[i] = byte(r.Intn(256))
		default:
			b[i] = byte(i / 5000)
		}
	}
	return b
}

func parallelGzipBytes(t *testing.T, data []byte, block, chunk, tokens int) []byte {
	t.Helper()
	var out bytes.Buffer
	z := newParallelGzip(&out, flate.DefaultCompression, block, newCPUTokens(tokens), 3)
	for p := data; len(p) > 0; {
		k := min(chunk, len(p))
		if n, err := z.Write(p[:k]); err != nil || n != k {
			t.Fatalf("write %d: %d, %v", k, n, err)
		}
		p = p[k:]
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestParallelGzipRoundTrip: the output is one gzip member (a reader told not
// to look for a second finds nothing after it) that decompresses — CRC and
// length checked by the reader — to exactly what was written, for lengths
// around the block size and the deflate window, written in pieces of every
// shape.
func TestParallelGzipRoundTrip(t *testing.T) {
	const block = 40 << 10 // a little over the deflate window
	for _, n := range []int{0, 1, deflateWindow - 1, block - 1, block, block + 1, 3*block + 12345} {
		data := gzipTestData(n)
		for _, chunk := range []int{1 << 30, block, 999} {
			gz := parallelGzipBytes(t, data, block, chunk, 4)
			br := bytes.NewReader(gz)
			zr, err := gzip.NewReader(br)
			if err != nil {
				t.Fatalf("n=%d chunk=%d: %v", n, chunk, err)
			}
			zr.Multistream(false)
			got, err := io.ReadAll(zr)
			if err != nil {
				t.Fatalf("n=%d chunk=%d: %v", n, chunk, err)
			}
			if !bytes.Equal(got, data) {
				t.Fatalf("n=%d chunk=%d: decompressed %d bytes differ from the %d written", n, chunk, len(got), n)
			}
			if br.Len() != 0 {
				t.Fatalf("n=%d chunk=%d: %d bytes after the first member", n, chunk, br.Len())
			}
		}
	}
}

// TestParallelGzipDeterministic: the bytes depend on the data, never on how
// many cores deflated it or how it was handed over.
func TestParallelGzipDeterministic(t *testing.T) {
	data := gzipTestData(9*niftiGzipBlock/4 + 77)
	want := parallelGzipBytes(t, data, niftiGzipBlock, 1<<30, 1)
	for _, tokens := range []int{2, 8} {
		if got := parallelGzipBytes(t, data, niftiGzipBlock, 4097, tokens); !bytes.Equal(got, want) {
			t.Fatalf("%d tokens: output differs from one token's", tokens)
		}
	}
}

// TestParallelGzipCompressesLikeOneStream: priming each block with the one
// before keeps the ratio within a sliver of compress/gzip's single stream.
func TestParallelGzipCompressesLikeOneStream(t *testing.T) {
	data := gzipTestData(5 * niftiGzipBlock)
	var one bytes.Buffer
	zw := gzip.NewWriter(&one)
	zw.Write(data)
	zw.Close()
	got := len(parallelGzipBytes(t, data, niftiGzipBlock, 1<<30, 4))
	if limit := one.Len() + one.Len()/100; got > limit {
		t.Fatalf("parallel output %d bytes, single stream %d", got, one.Len())
	}
}

// TestParallelGzipWriteAfterClose: a late write is an error, not a corrupt
// file.
func TestParallelGzipWriteAfterClose(t *testing.T) {
	var out bytes.Buffer
	z := newParallelGzip(&out, flate.DefaultCompression, 1024, newCPUTokens(2), 2)
	z.Write([]byte("abc"))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := z.Write([]byte("x")); err == nil {
		t.Fatal("write after close succeeded")
	}
}
