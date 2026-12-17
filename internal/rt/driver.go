package rt

import "github.com/electronjoe/stateright-go-timer/internal/rtshim"

// RevisionMeta documents one verbatim upstream golang/go src/runtime/time.go snapshot.
type RevisionMeta struct {
	Name        string // Short identifier: go1230, cl611496, cl617497, cl620136, cl621616
	Label       string // Human-readable label
	Commit      string // Upstream golang/go commit SHA
	UpstreamRef string // File path in upstream/
	Notes       string // Brief description of what changed in this revision
}

// TimerSnapshot captures all observable runtime/time.go and channel state at a
// Stateright state boundary (used for canonical state keys, invariants, and traces).
type TimerSnapshot struct {
	When           int64
	Period         int64
	Seq            uintptr
	State          uint8
	AState         uint8
	Blocked        uint32
	IsSending      int32
	HeapLen        int
	Zombies        int32
	ChanQCount     uint
	ChanBufSeq     uintptr
	SendsDelivered int
	ValuesConsumed int
	DrainedCount   int
	MuOwner        string
	SendLockOwner  string
	ChanLockOwner  string
	HeapLockOwner  string
	ThrowMsg       string
}

// Instance is one isolated execution of a verbatim upstream runtime/time.go revision
// attached to a deterministic cooperative Scheduler.
type Instance interface {
	Meta() RevisionMeta
	Sched() *rtshim.Scheduler

	// Setup helpers (called with YieldEnabled=false before cooperative stepping).
	CreateChanTimer(when, period int64)
	SeedTimerIntoHeap() // Calls blockTimerChan to place the timer in P's 4-ary heap.

	// Operations executed by cooperatively stepped threads (calling verbatim runtime/time.go).
	Stop() bool
	Reset(when, period int64) bool
	MaybeRunChan()
	CheckTimers(now int64) (rnow, pollUntil int64, ran bool)
	ChanRecv(block bool) (uintptr, bool)
	BlockTimerChan()
	UnblockTimerChan()

	// Observability.
	Snapshot() TimerSnapshot
}

// Factory constructs a fresh isolated Instance for a given revision.
type Factory struct {
	Meta RevisionMeta
	New  func(sched *rtshim.Scheduler) Instance
}
