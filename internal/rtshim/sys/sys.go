package sys

import "math/bits"

// PCQuantum matches Go runtime's internal/runtime/sys.PCQuantum.
const PCQuantum = 1

// TrailingZeros8 matches Go runtime's internal/runtime/sys.TrailingZeros8.
func TrailingZeros8(x uint8) int {
	return bits.TrailingZeros8(x)
}
