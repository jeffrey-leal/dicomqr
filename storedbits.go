package main

// The stored value inside its allocation: BitsStored bits ending at HighBit.
//
// A 16-bit cell holding a 12-bit CT value is not a 16-bit value. The bits
// above it are where overlay planes were once kept, and some scanners still
// write graphics there: a set bit 12 adds 4096 to the pixel, so a voxel under
// a burnt-in label reads as dense bone. A signed 12-bit value has its sign in
// bit 11, not 15, so -100 stored without sign extension reads as 3996. Both
// occur in the sample archives — three JPEG 2000 CT series carry an overlay
// plane in bit 12, and uncompressed CT reformats carry one too (dcm2niix writes
// those bits out as separate _ROI1 files, which is how they were found).
//
// Ported from dicomhdr-java's DicomImageDecoder.StoredBits (review N3), which
// is the same rule the viewer there has applied since. The NIfTI converter is
// its first user here; the viewer's own decoders predate it and keep their own
// handling.

// storedBits extracts the stored value from a raw sample.
type storedBits struct {
	shift     uint
	mask      uint32
	signShift uint
	// width is how many bits the value has after extraction: what decides
	// whether an unsigned 16-bit series fits int16 (see niftiDatatypeFor).
	width int
}

// storedBitsOf is the rule for a sample read straight from the file's bytes.
// A header that does not describe a field inside the allocation is taken, as
// it always was, to mean all of it.
func storedBitsOf(bitsAlloc, bitsStored, highBit, pixelRep int) storedBits {
	if bitsStored < 1 || bitsStored > bitsAlloc || highBit < bitsStored-1 || highBit >= bitsAlloc {
		bitsStored, highBit = bitsAlloc, bitsAlloc-1
	}
	b := storedBits{
		shift: uint(highBit - bitsStored + 1),
		mask:  uint32((uint64(1) << uint(bitsStored)) - 1),
		width: bitsStored,
	}
	if pixelRep == 1 {
		b.signShift = uint(32 - bitsStored)
	}
	return b
}

// storedBitsOfDecoded is the rule for a sample a codec returned. A compressor
// given the whole cell keeps the bits above the value in the codestream, so the
// same field is taken from what comes back — but only where the field starts at
// bit 0 and is narrower than a one- or two-byte allocation: there a sample the
// codec already returned as the value passes through unchanged, signed or not.
// A field that starts higher is left as the codec gave it, since whether a codec
// has already moved it down is not something the header says.
//
// dicomhdr-java's "whole cell" here returns the codec's int unchanged, which in
// Java already carries its sign. Here a decoded sample arrives as the cell's
// two's complement bits (newNativeFromSamples), so the whole cell is read with
// the sign PixelRepresentation states — the same value.
func storedBitsOfDecoded(bitsAlloc, bitsStored, highBit, pixelRep int) storedBits {
	narrower := (bitsAlloc == 8 || bitsAlloc == 16) && bitsStored >= 1 &&
		bitsStored < bitsAlloc && highBit == bitsStored-1
	if narrower {
		return storedBitsOf(bitsAlloc, bitsStored, highBit, pixelRep)
	}
	return storedBitsOf(bitsAlloc, bitsAlloc, bitsAlloc-1, pixelRep)
}

// value is the stored value of one raw sample, sign-extended from its top
// stored bit when the pixel representation is signed.
func (b storedBits) value(raw uint32) int32 {
	v := (raw >> b.shift) & b.mask
	return int32(v<<b.signShift) >> b.signShift
}
