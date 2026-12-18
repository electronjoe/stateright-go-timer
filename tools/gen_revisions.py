#!/usr/bin/env python3
"""Mechanically generates internal/rt/<rev>/ packages from verbatim upstream/time_*.go.

Zero lines of Go logic inside src/runtime/time.go are edited:
only the package declaration, 3 internal stdlib import paths, and 8 runtime-only
//go: compiler directives are adapted so the exact upstream file compiles cleanly
outside GOROOT alongside a small deterministic cooperative bridge.
"""

from pathlib import Path
import json
import re

ROOT = Path(__file__).resolve().parent.parent
UPSTREAM = ROOT / "upstream"
OUT_ROOT = ROOT / "internal" / "rt"
MODULE = "github.com/electronjoe/stateright-go-timer"

REVISIONS = [
    {
        "pkg": "go1230",
        "upstream": "time_go1.23.0.go",
        "label": "Go 1.23.0 (buggy #69312)",
        "commit": "d0051be847163f1bedb5a5c68f7827f40b4ef4e4",
        "notes": "Original Go 1.23.0 unbuffered timer implementation; Stop/Reset races with unlockAndRun and returns false while cancelling send (#69312).",
        "is_sending_expr": "0",
    },
    {
        "pkg": "cl611496",
        "upstream": "time_cl611496.go",
        "label": "CL 611496 (1st fix: uint8 isSending, clear after f)",
        "commit": "2ebaff4890596ed6064e2dcbbe5e68bc93bed882",
        "notes": "Adds isSending atomic.Uint8 bitmask cleared after f(); fixes #69312 but crashes on >8 concurrent firings (#69880 ticker & #69969 timer).",
        "is_sending_expr": "int32(inst.tt.isSending.Load())",
    },
    {
        "pkg": "cl617497",
        "upstream": "time_cl617497.go",
        "label": "CL 617497 (2nd fix: clear uint8 isSending earlier)",
        "commit": "ce60f70374b08e3130bd88fd314b46e45a24c6f0",
        "notes": "Clears isSending bit right after acquiring sendLock (before f); reduces contention but still crashes on >8 concurrent firings (#69880 & #69969).",
        "is_sending_expr": "int32(inst.tt.isSending.Load())",
    },
    {
        "pkg": "cl620136",
        "upstream": "time_cl620136.go",
        "label": "CL 620136 (3rd fix: skip isSending for tickers)",
        "commit": "48849e0866f64a40d04a9151e44e5a73acdfc17b",
        "notes": "Guards isSending with t.period == 0 (fixes #69880 for tickers), but one-shot Timers still crash on >8 concurrent Reset+unlockAndRun firings (#69969).",
        "is_sending_expr": "int32(inst.tt.isSending.Load())",
    },
    {
        "pkg": "cl621616",
        "upstream": "time_cl621616.go",
        "label": "CL 621616 (final #69312 fix: atomic.Int32 isSending counter)",
        "commit": "6a49f81edc7aa8aa12e26a1a0ed8819a3e5c7b5e",
        "notes": "Switches isSending from atomic.Uint8 bitmask to atomic.Int32 counter; resolves #69312, #69880, and #69969, but still hits open Go 1.24-1.27 bug #80760.",
        "is_sending_expr": "inst.tt.isSending.Load()",
    },
    {
        "pkg": "cl811520",
        "upstream": "time_cl811520.go",
        "label": "Pending CL 811520 / PR #80762 (plain sendSeq uintptr)",
        "commit": "cl811520-ps1-5141137119",
        "notes": "Pending upstream fix for #80760: adds plain sendSeq uintptr checked against t.seq, fixing single-firing #80760 but leaving a 2-firing bug when an older voided unlockAndRun keeps isSending > 0 after a newer firing is delivered and received.",
        "is_sending_expr": "inst.tt.isSending.Load()",
    },
    {
        "pkg": "cl811520cas",
        "upstream": "time_cl811520_cas_fix.go",
        "label": "Proposed CL 811520 + CAS fix (sendSeq atomic.Uintptr cleared on commit)",
        "commit": "proposed-cl811520-cas",
        "notes": "Refines CL 811520 by storing sendSeq as atomic.Uintptr and clearing it via CompareAndSwap(seq, 0) under t.sendLock; passes all 12 scenarios including #69312, #69880, #69969, #80760, and the 2-firing CL 811520 counterexample.",
        "is_sending_expr": "inst.tt.isSending.Load()",
    },
]

IMPORT_MAP = {
    '"internal/abi"': f'"{MODULE}/internal/rtshim/abi"',
    '"internal/runtime/atomic"': f'"{MODULE}/internal/rtshim/atomic"',
    '"runtime/internal/sys"': f'"{MODULE}/internal/rtshim/sys"',
    '"internal/runtime/sys"': f'"{MODULE}/internal/rtshim/sys"',
}

DIRECTIVE_RE = re.compile(
    r"^//go:(linkname|systemstack|nowritebarrierrec|yeswritebarrierrec)\b.*$"
)


def transform_upstream(src: str, pkg: str) -> str:
    out_lines = []
    pkg_replaced = False
    for line in src.splitlines():
        if not pkg_replaced and line == "package runtime":
            out_lines.append(f"package {pkg}")
            pkg_replaced = True
            continue
        stripped = line.strip()
        if stripped in IMPORT_MAP:
            indent = line[: len(line) - len(line.lstrip())]
            out_lines.append(f"{indent}{IMPORT_MAP[stripped]}")
            continue
        if DIRECTIVE_RE.match(line):
            out_lines.append("// [stripped runtime directive] " + line[2:])
            continue
        out_lines.append(line)
    if not pkg_replaced:
        raise RuntimeError(f"failed to find 'package runtime' in {pkg}")
    return "\n".join(out_lines) + "\n"


BRIDGE_TEMPLATE = '''// Code generated by tools/gen_revisions.py; DO NOT EDIT.
package {pkg}

import (
	"unsafe"

	"{module}/internal/rt"
	"{module}/internal/rtshim"
	"{module}/internal/rtshim/atomic"
)

// Meta describes this verbatim upstream Go runtime/time.go revision.
var Meta = rt.RevisionMeta{{
	Name:        {pkg_q},
	Label:       {label_q},
	Commit:      {commit_q},
	UpstreamRef: "upstream/{upstream}",
	Notes:       {notes_q},
}}

// Factory constructs an isolated execution instance for {pkg}.
var Factory = rt.Factory{{
	Meta: Meta,
	New:  NewInstance,
}}

// --- Minimal runtime symbol shims required by verbatim time_upstream.go ---

const raceenabled = false

type lockRank int

const (
	lockRankTimer lockRank = iota + 1
	lockRankTimerSend
)

type waitReason uint8
type traceBlockReason uint8

const (
	waitReasonSleep waitReason = 1
	traceBlockSleep traceBlockReason = 1
)

type mutex = rtshim.Mutex

type hchan struct {{
	rtshim.HChan
	dataqsiz uint
	timer    *timer
}}

type eface struct {{
	_type unsafe.Pointer
	data  unsafe.Pointer
}}

func efaceOf(ep *any) *eface {{
	return (*eface)(unsafe.Pointer(ep))
}}

type p struct {{
	timers timers
}}

type puintptr struct {{
	pp *p
}}

func (pu puintptr) ptr() *p {{ return pu.pp }}

type m struct {{
	p puintptr
}}

type g struct {{
	m           *m
	timer       *timer
	sleepWhen   int64
	preemptStop bool
	racectx     uintptr
}}

type debugVars struct {{
	asynctimerchan atomic.Int32
}}

var (
	activeInst    *instance
	debug         debugVars
	netpollInited atomic.Uint32
	allpLock      mutex
	allp          []*p
)

func lockInit(l *mutex, rank lockRank) {{
	switch rank {{
	case lockRankTimer:
		l.Name = "t.mu"
	case lockRankTimerSend:
		l.Name = "t.sendLock"
	default:
		l.Name = "mutex"
	}}
}}

func lock(l *mutex) {{
	if l.Name == "" {{
		l.Name = "mutex"
	}}
	rtshim.Active().Lock(l)
}}

func unlock(l *mutex) {{
	rtshim.Active().Unlock(l)
}}

func assertLockHeld(l *mutex) {{
	rtshim.Active().AssertLockHeld(l)
}}

func assertWorldStopped() {{}}

func assertWorldStoppedOrLockHeld(l *mutex) {{
	rtshim.Active().AssertLockHeld(l)
}}

func nanotime() int64 {{
	return rtshim.Active().Now
}}

func systemstack(fn func()) {{
	fn()
}}

func getg() *g {{
	return &activeInst.curG
}}

func acquirem() *m {{
	return &activeInst.mach
}}

func releasem(_ *m) {{}}

func gopark(_ func(*g, unsafe.Pointer) bool, _ unsafe.Pointer, _ waitReason, _ traceBlockReason, _ int) {{}}

func goready(_ *g, _ int) {{}}

func wakeNetPoller(_ int64) {{}}

func netpollGenericInit() {{
	netpollInited.Store(1)
}}

func throw(s string) {{
	rtshim.Active().Throw(s)
}}

func timerchandrain(c *hchan) bool {{
	return rtshim.Active().TimerChanDrain(&c.HChan)
}}

func racerelease(_ unsafe.Pointer)          {{}}
func racegostart(_ uintptr) uintptr         {{ return 0 }}
func raceacquirectx(_ uintptr, _ unsafe.Pointer) {{}}

func sendTime(arg any, seq uintptr, _ int64) {{
	c := arg.(*hchan)
	rtshim.Active().SendTimeNonBlocking(&c.HChan, seq)
}}

// --- Isolated Instance implementing rt.Instance ---

type instance struct {{
	sched *rtshim.Scheduler
	proc  p
	mach  m
	curG  g
	ch    *hchan
	tt    *timeTimer
}}

func NewInstance(sched *rtshim.Scheduler) rt.Instance {{
	inst := &instance{{sched: sched}}
	inst.proc.timers.mu.Name = "ts.mu"
	inst.mach.p = puintptr{{pp: &inst.proc}}
	inst.curG.m = &inst.mach
	inst.activate()
	return inst
}}

func (inst *instance) activate() {{
	activeInst = inst
	if inst.sched.AsyncTimerChan {{
		debug.asynctimerchan.Store(1)
	}} else {{
		debug.asynctimerchan.Store(0)
	}}
	netpollInited.Store(1)
	allpLock = mutex{{Name: "allpLock"}}
	allp = []*p{{&inst.proc}}
}}

func (inst *instance) Meta() rt.RevisionMeta {{ return Meta }}
func (inst *instance) Sched() *rtshim.Scheduler {{ return inst.sched }}

func (inst *instance) CreateChanTimer(when, period int64) {{
	inst.activate()
	inst.ch = &hchan{{
		HChan: rtshim.HChan{{
			Lock:     rtshim.Mutex{{Name: "c.lock"}},
			Dataqsiz: 1,
		}},
		dataqsiz: 1,
	}}
	inst.tt = newTimer(when, period, sendTime, inst.ch, inst.ch)
}}

func (inst *instance) SeedTimerIntoHeap() {{
	inst.activate()
	blockTimerChan(inst.ch)
}}

func (inst *instance) Stop() bool {{
	inst.activate()
	return stopTimer(inst.tt)
}}

func (inst *instance) Reset(when, period int64) bool {{
	inst.activate()
	return resetTimer(inst.tt, when, period)
}}

func (inst *instance) MaybeRunChan() {{
	inst.activate()
	inst.tt.maybeRunChan()
}}

func (inst *instance) CheckTimers(now int64) (int64, int64, bool) {{
	inst.activate()
	return inst.proc.timers.check(now)
}}

func (inst *instance) BlockTimerChan() {{
	inst.activate()
	blockTimerChan(inst.ch)
}}

func (inst *instance) UnblockTimerChan() {{
	inst.activate()
	unblockTimerChan(inst.ch)
}}

func (inst *instance) ChanRecv(block bool) (uintptr, bool) {{
	inst.activate()
	return inst.sched.ChanRecv(
		&inst.ch.HChan,
		block,
		func() {{ inst.tt.maybeRunChan() }},
		func() {{ blockTimerChan(inst.ch) }},
		func() {{ unblockTimerChan(inst.ch) }},
	)
}}

func ownerName(m *rtshim.Mutex) string {{
	if m.Owner == nil {{
		return ""
	}}
	return m.Owner.Name
}}

func (inst *instance) Snapshot() rt.TimerSnapshot {{
	snap := rt.TimerSnapshot{{
		ThrowMsg: inst.sched.ThrowMsg,
	}}
	if inst.tt != nil {{
		snap.When = inst.tt.when
		snap.Period = inst.tt.period
		snap.Seq = inst.tt.seq
		snap.State = inst.tt.state
		snap.AState = inst.tt.astate.Load()
		snap.Blocked = inst.tt.blocked
		snap.IsSending = {is_sending_expr}
		snap.MuOwner = ownerName(&inst.tt.mu)
		snap.SendLockOwner = ownerName(&inst.tt.sendLock)
	}}
	snap.HeapLen = len(inst.proc.timers.heap)
	snap.Zombies = inst.proc.timers.zombies.Load()
	snap.HeapLockOwner = ownerName(&inst.proc.timers.mu)
	if inst.ch != nil {{
		snap.ChanQCount = inst.ch.Qcount
		snap.ChanBufSeq = inst.ch.Buf
		snap.SendsDelivered = inst.ch.SendsDelivered
		snap.ValuesConsumed = inst.ch.ValuesConsumed
		snap.DrainedCount = inst.ch.DrainedCount
		snap.ChanLockOwner = ownerName(&inst.ch.Lock)
	}}
	return snap
}}
'''


def main() -> None:
    for rev in REVISIONS:
        src_path = UPSTREAM / rev["upstream"]
        src = src_path.read_text(encoding="utf-8")
        out_dir = OUT_ROOT / rev["pkg"]
        out_dir.mkdir(parents=True, exist_ok=True)
        (out_dir / "time_upstream.go").write_text(
            transform_upstream(src, rev["pkg"]), encoding="utf-8"
        )
        (out_dir / "bridge.go").write_text(
            BRIDGE_TEMPLATE.format(
                module=MODULE,
                pkg_q=json.dumps(rev["pkg"]),
                label_q=json.dumps(rev["label"]),
                commit_q=json.dumps(rev["commit"]),
                notes_q=json.dumps(rev["notes"]),
                **rev,
            ),
            encoding="utf-8",
        )
        print(f"Generated internal/rt/{rev['pkg']} from upstream/{rev['upstream']}")


if __name__ == "__main__":
    main()
