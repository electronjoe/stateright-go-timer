package atomic

// Deterministic single-threaded-turn atomic shims matching Go runtime's
// internal/runtime/atomic types used by src/runtime/time.go.
// Under rtshim's cooperative turn-token scheduler, strictly one simulated
// goroutine executes at a time, so these operations are race-free even under
// `go test -race` while preserving exact Go runtime bit/arithmetic semantics.

type Uint8 struct {
	v uint8
}

func (u *Uint8) Load() uint8    { return u.v }
func (u *Uint8) Store(v uint8)  { u.v = v }
func (u *Uint8) Or(v uint8)     { u.v |= v }
func (u *Uint8) And(v uint8)    { u.v &= v }

type Uint32 struct {
	v uint32
}

func (u *Uint32) Load() uint32   { return u.v }
func (u *Uint32) Store(v uint32) { u.v = v }
func (u *Uint32) Add(d int32) uint32 {
	u.v = uint32(int32(u.v) + d)
	return u.v
}

type Int32 struct {
	v int32
}

func (u *Int32) Load() int32   { return u.v }
func (u *Int32) Store(v int32) { u.v = v }
func (u *Int32) Add(d int32) int32 {
	u.v += d
	return u.v
}

type Int64 struct {
	v int64
}

func (u *Int64) Load() int64   { return u.v }
func (u *Int64) Store(v int64) { u.v = v }
func (u *Int64) CompareAndSwap(old, new int64) bool {
	if u.v == old {
		u.v = new
		return true
	}
	return false
}

type Uintptr struct {
	v uintptr
}

func (u *Uintptr) Load() uintptr   { return u.v }
func (u *Uintptr) Store(v uintptr) { u.v = v }
func (u *Uintptr) CompareAndSwap(old, new uintptr) bool {
	if u.v == old {
		u.v = new
		return true
	}
	return false
}
