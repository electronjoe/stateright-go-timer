package rtshim

import (
	"fmt"
	"sync"
)

// ThreadStatus represents the scheduling state of a simulated runtime goroutine.
type ThreadStatus int

const (
	ThreadNotStarted ThreadStatus = iota
	ThreadReady
	ThreadWaitingLock
	ThreadWaitingChan
	ThreadDone
	ThreadThrown
)

func (s ThreadStatus) String() string {
	switch s {
	case ThreadNotStarted:
		return "not_started"
	case ThreadReady:
		return "ready"
	case ThreadWaitingLock:
		return "wait_lock"
	case ThreadWaitingChan:
		return "wait_chan"
	case ThreadDone:
		return "done"
	case ThreadThrown:
		return "thrown"
	default:
		return fmt.Sprintf("status(%d)", int(s))
	}
}

// Mutex is a deterministic cooperative lock substituting runtime.mutex.
type Mutex struct {
	Name  string
	Owner *Thread
}

// HChan models the minimal Go 1.23 timer channel (dataqsiz=1) interacting with
// runtime/time.go via sendTime, timerchandrain, and chanrecv.
type HChan struct {
	Lock           Mutex
	Dataqsiz       uint
	Qcount         uint
	Buf            uintptr
	RecvQ          []*Thread
	SendsDelivered int
	ValuesConsumed int
	DrainedCount   int
}

// Thread represents one deterministically scheduled goroutine executing verbatim
// runtime/time.go code.
type Thread struct {
	ID       int
	Name     string
	Status   ThreadStatus
	Point    string
	WaitLock *Mutex
	WaitChan *HChan

	// Channel receive handoff.
	RecvVal uintptr
	RecvOK  bool

	// Optional typed result captured by caller wrapper.
	BoolResult  bool
	HasBoolRes  bool
	IntResult   int64
	ThrowReason string

	fn       func()
	resumeCh chan struct{}
	started  bool
}

type abortSentinel struct{}
type throwSentinel struct{ msg string }

// Scheduler runs simulated goroutines strictly one at a time, yielding at every
// lock acquisition, channel operation, or explicit seam point so Stateright can
// exhaustively explore all concurrency interleavings deterministically.
type Scheduler struct {
	Now            int64
	AsyncTimerChan bool
	YieldEnabled   bool // disabled during initial setup before exploration begins
	ThrowMsg       string

	Threads []*Thread

	yieldCh chan struct{}
	aborted bool
	wg      sync.WaitGroup
}

// Package-level active pointers are strictly accessed by whichever single
// goroutine currently holds the cooperative turn token (or by the controller
// when all worker goroutines are paused).
var (
	activeSched  *Scheduler
	activeThread *Thread
)

// NewScheduler creates a fresh deterministic scheduler at virtual time now.
func NewScheduler(now int64) *Scheduler {
	return &Scheduler{
		Now:     now,
		yieldCh: make(chan struct{}),
	}
}

// Active returns the currently executing Scheduler (used by runtime bridge calls).
func Active() *Scheduler {
	return activeSched
}

// ActiveThread returns the currently executing Thread (nil during setup).
func ActiveThread() *Thread {
	return activeThread
}

// SetSetupContext installs s as the active scheduler during synchronous setup
// (before cooperative threads are stepped).
func (s *Scheduler) SetSetupContext() {
	activeSched = s
	activeThread = nil
	s.YieldEnabled = false
}

// ClearSetupContext restores cooperative mode after setup completes.
func (s *Scheduler) ClearSetupContext() {
	activeSched = s
	activeThread = nil
	s.YieldEnabled = true
}

// AddThread registers a new goroutine that can be stepped by Stateright.
// The goroutine is not spawned until its first Step() (lazy start) or Spawn().
func (s *Scheduler) AddThread(name string, fn func()) *Thread {
	t := &Thread{
		ID:       len(s.Threads),
		Name:     name,
		Status:   ThreadReady,
		Point:    "init",
		fn:       fn,
		resumeCh: make(chan struct{}),
	}
	s.Threads = append(s.Threads, t)
	return t
}

// RunnableIDs returns the thread IDs currently eligible to take a step.
func (s *Scheduler) RunnableIDs() []int {
	if s.ThrowMsg != "" {
		return nil
	}
	var out []int
	for _, t := range s.Threads {
		if t.Status == ThreadReady {
			out = append(out, t.ID)
		}
	}
	return out
}

// Step advances thread tid by one cooperative quantum (to its next yield point,
// lock block, channel park, throw, or completion).
func (s *Scheduler) Step(tid int) error {
	if tid < 0 || tid >= len(s.Threads) {
		return fmt.Errorf("rtshim: invalid thread id %d", tid)
	}
	t := s.Threads[tid]
	if t.Status != ThreadReady {
		return fmt.Errorf("rtshim: thread %d (%s) not ready (status=%s, point=%s)", tid, t.Name, t.Status, t.Point)
	}

	activeSched = s
	activeThread = t

	if !t.started {
		t.started = true
		s.wg.Add(1)
		go func(thr *Thread) {
			defer s.wg.Done()
			defer func() {
				if r := recover(); r != nil {
					switch v := r.(type) {
					case abortSentinel:
						// Clean cooperative unwind requested by Abort().
						return
					case throwSentinel:
						thr.Status = ThreadThrown
						thr.ThrowReason = v.msg
						thr.Point = "throw:" + v.msg
						s.ThrowMsg = v.msg
						activeThread = nil
						s.yieldCh <- struct{}{}
						return
					default:
						panic(r)
					}
				}
				thr.Status = ThreadDone
				thr.Point = "done"
				activeThread = nil
				s.yieldCh <- struct{}{}
			}()
			thr.fn()
		}(t)
		<-s.yieldCh
		return nil
	}

	t.resumeCh <- struct{}{}
	<-s.yieldCh
	return nil
}

// Abort cleanly unwinds and joins all live goroutines in this scheduler so
// replay-based exploration never leaks goroutines.
func (s *Scheduler) Abort() {
	if s.aborted {
		return
	}
	s.aborted = true
	for _, t := range s.Threads {
		if t.started && t.Status != ThreadDone && t.Status != ThreadThrown {
			close(t.resumeCh)
		}
	}
	s.wg.Wait()
	if activeSched == s {
		activeSched = nil
		activeThread = nil
	}
}

// yield pauses the active thread and hands control back to the scheduler.
func (s *Scheduler) yield(status ThreadStatus, point string, waitLock *Mutex, waitChan *HChan) {
	t := activeThread
	if t == nil || !s.YieldEnabled {
		return
	}
	t.Status = status
	t.Point = point
	t.WaitLock = waitLock
	t.WaitChan = waitChan
	activeThread = nil
	s.yieldCh <- struct{}{}

	_, ok := <-t.resumeCh
	if !ok || s.aborted {
		panic(abortSentinel{})
	}
	activeSched = s
	activeThread = t
}

// YieldPoint inserts an explicit cooperative interleaving point (e.g., before
// timerchandrain or sendTime).
func (s *Scheduler) YieldPoint(point string) {
	if s == nil || !s.YieldEnabled || activeThread == nil {
		return
	}
	s.yield(ThreadReady, point, nil, nil)
}

// Lock acquires m deterministically. If m is held, the thread blocks in
// ThreadWaitingLock until the owner releases m. If m is free and YieldEnabled,
// the thread yields before taking ownership so other threads may race for m.
func (s *Scheduler) Lock(m *Mutex) {
	if m.Name == "" {
		m.Name = "mutex"
	}
	t := activeThread
	if s == nil || !s.YieldEnabled || t == nil {
		if m.Owner != nil {
			s.Throw("deadlock: lock held during setup: " + m.Name)
		}
		m.Owner = t
		return
	}

	for {
		if m.Owner == t {
			s.Throw("recursive lock on " + m.Name)
		}
		if m.Owner != nil {
			s.yield(ThreadWaitingLock, "wait_lock:"+m.Name, m, nil)
			continue
		}
		// Offer a preemption point right before acquiring an uncontended lock.
		s.yield(ThreadReady, "lock:"+m.Name, nil, nil)
		if m.Owner == nil {
			m.Owner = t
			t.WaitLock = nil
			return
		}
		// Another thread acquired m while we yielded; loop to block on it.
	}
}

// Unlock releases m and wakes any threads waiting on m.
func (s *Scheduler) Unlock(m *Mutex) {
	t := activeThread
	if s != nil && s.YieldEnabled && t != nil {
		if m.Owner != t {
			s.Throw("unlock of unowned mutex " + m.Name)
		}
	}
	m.Owner = nil
	if s == nil {
		return
	}
	for _, thr := range s.Threads {
		if thr.Status == ThreadWaitingLock && thr.WaitLock == m {
			thr.Status = ThreadReady
			thr.WaitLock = nil
		}
	}
}

// AssertLockHeld verifies m is held by the active thread.
func (s *Scheduler) AssertLockHeld(m *Mutex) {
	if s != nil && s.YieldEnabled && activeThread != nil && m.Owner != activeThread {
		s.Throw("assertLockHeld failed on " + m.Name)
	}
}

// Throw aborts execution with a Go runtime fatal throw message.
func (s *Scheduler) Throw(msg string) {
	if activeThread == nil {
		if s != nil {
			s.ThrowMsg = msg
		}
		panic(throwSentinel{msg: msg})
	}
	panic(throwSentinel{msg: msg})
}

// SendTimeNonBlocking implements time.sendTime's non-blocking send onto a
// Go 1.23 timer channel (dataqsiz=1), waking a blocked receiver if present or
// buffering seq if the buffer is empty.
func (s *Scheduler) SendTimeNonBlocking(c *HChan, seq uintptr) {
	s.Lock(&c.Lock)
	if len(c.RecvQ) > 0 {
		w := c.RecvQ[0]
		c.RecvQ = c.RecvQ[1:]
		w.RecvVal = seq
		w.RecvOK = true
		w.Status = ThreadReady
		w.WaitChan = nil
		c.SendsDelivered++
	} else if c.Qcount < c.Dataqsiz {
		c.Buf = seq
		c.Qcount++
		c.SendsDelivered++
	}
	s.Unlock(&c.Lock)
}

// TimerChanDrain implements runtime/chan.go's timerchandrain(c).
func (s *Scheduler) TimerChanDrain(c *HChan) bool {
	s.YieldPoint("timerchandrain")
	if c.Qcount == 0 {
		return false
	}
	s.Lock(&c.Lock)
	any := false
	if c.Qcount > 0 {
		any = true
		c.Qcount = 0
		c.Buf = 0
		c.DrainedCount++
	}
	s.Unlock(&c.Lock)
	return any
}

// ChanRecv implements runtime/chan.go's chanrecv(c, block) for a timer channel,
// calling maybeRunChan outside c.Lock and blockTimerChan/unblockTimerChan on park/wake.
func (s *Scheduler) ChanRecv(c *HChan, block bool, maybeRun func(), blockTimer func(), unblockTimer func()) (uintptr, bool) {
	if maybeRun != nil {
		maybeRun()
	}
	s.Lock(&c.Lock)
	if c.Qcount > 0 {
		val := c.Buf
		c.Qcount--
		c.Buf = 0
		c.ValuesConsumed++
		s.Unlock(&c.Lock)
		return val, true
	}
	if !block {
		s.Unlock(&c.Lock)
		return 0, false
	}
	t := activeThread
	t.RecvVal = 0
	t.RecvOK = false
	c.RecvQ = append(c.RecvQ, t)
	if blockTimer != nil {
		blockTimer()
	}
	// Atomically unlock c.Lock and park (matching gopark(chanparkcommit, &c.lock)).
	s.Unlock(&c.Lock)
	s.yield(ThreadWaitingChan, "park:chanrecv", nil, c)
	// Woken by SendTimeNonBlocking.
	c.ValuesConsumed++
	if unblockTimer != nil {
		unblockTimer()
	}
	return t.RecvVal, t.RecvOK
}
