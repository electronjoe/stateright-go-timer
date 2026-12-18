"""Export bounded graph paths as JSONL histories for stateright-history."""

import argparse
import json
from pathlib import Path
import subprocess
import sys

from evidence import require
from inspect_trace import validate


def graph(data):
    if data["format"] == "sr-evidence/1":
        validate(data)
        initial = data["request"]["initial"]
    else:
        require(data["format"] == "scout/1", "unsupported graph format")
        require(data["mode"] in ("Terminal", "Tlc"), "unknown mode")
        initial = data["initial"]
    rows = data["rows"]
    require(isinstance(initial, list) and initial, "missing initial states")
    require(isinstance(rows, list), "invalid rows")
    seen = set()
    todo = initial.copy()
    while todo:
        i = todo.pop()
        require(type(i) is int and 0 <= i < len(rows), "invalid state")
        if i in seen:
            continue
        seen.add(i)
        edges = rows[i]["actions"]
        require(isinstance(edges, list), "invalid action list")
        for edge in edges:
            require(isinstance(edge["name"], str) and edge["name"], "unnamed action")
            todo.append(edge["to"])
    require(len(seen) == len(rows), "unreachable rows")
    return initial, rows


def paths(initial, rows, depth):
    """DFS keeps distinct paths to the same state. Do not insert synthetic stutters."""
    for start in initial:
        if not rows[start]["actions"]:
            yield start, [], False
            continue
        stack = [enumerate(rows[start]["actions"])]
        steps = []
        while stack:
            item = next(stack[-1], None)
            if item is None:
                stack.pop()
                if steps:
                    steps.pop()
                continue
            slot, edge = item
            steps.append(dict(slot=slot, action=edge["name"], to=edge["to"]))
            actions = rows[edge["to"]]["actions"]
            if len(steps) == depth or not actions:
                yield start, steps.copy(), bool(actions)
                steps.pop()
            else:
                stack.append(enumerate(actions))


def uint(v):
    require(type(v) is int and 0 <= v < (1 << 64), "expected unsigned 64-bit number")
    return v


def project(mapping, steps):
    """One in-flight request per client. Unresolved operations invalidate the path."""
    kind = mapping["kind"]
    require(kind in ("register", "session", "transactions"), "unknown history kind")
    pending = {}
    ops = []
    history = dict(kind=kind, operations=ops)
    if kind != "transactions":
        history["initial"] = uint(mapping["initial"])
    for time, step in enumerate(steps):
        name = step["action"]
        require(name in mapping["actions"], f"unmapped event {name!r}")
        event = mapping["actions"][name]
        if event is None:
            continue
        require(isinstance(event, dict), "expected object or null")
        if kind == "transactions":
            require(
                event and event.keys() <= {"reads", "writes", "aborted"},
                "expected a transaction summary",
            )
            require(type(event.get("aborted", False)) is bool, "invalid abort flag")
            for record in ("reads", "writes"):
                versions = event.get(record, {})
                require(isinstance(versions, dict), "expected version map")
                for version in versions.values():
                    uint(version)
            ops.append(event)
        elif "invoke" in event:
            client = uint(event["invoke"])
            require(client not in pending, "concurrent calls in one session")
            op = event["op"]
            require(op in ("read", "write"), "unknown invocation")
            call = dict(client=client, start=time, op=op)
            if op == "write":
                call["value"] = uint(event["value"])
            require(len(event) == 2 + (op == "write"), "unexpected invocation fields")
            pending[client] = call
        else:
            client = uint(event["return"])
            require(client in pending, "response without invocation")
            call = pending.pop(client)
            if call["op"] == "read":
                call["value"] = uint(event["value"])
            require(len(event) == 1 + (call["op"] == "read"), "unexpected response fields")
            ops.append(dict(call, end=time))
    return None if pending else history


def run(data, mapping, depth, limit, output, checker=None):
    require(depth > 0 and limit > 0, "positive depth and path limits required")
    initial, rows = graph(data)
    require(isinstance(mapping["actions"], dict), "expected an action map")
    counts = dict(
        paths=0,
        emitted=0,
        pending=0,
        empty=0,
        depth_cut=0,
        path_cut=False,
        violated=0,
        inconclusive=0,
    )

    def emit(batch):
        lines = "".join(json.dumps(entry["history"]) + "\n" for entry in batch)
        if not checker:
            output.write(lines)
            return
        reports = subprocess.run(
            [checker], input=lines, text=True, stdout=subprocess.PIPE, check=True
        ).stdout.splitlines()
        require(len(reports) == len(batch), "wrong number of history reports")
        for entry, line in zip(batch, reports):
            report = json.loads(line)
            verdict = report["verdict"]
            require(verdict in ("Verified", "Violated", "Inconclusive"), "unknown verdict")
            counts["violated"] += verdict == "Violated"
            counts["inconclusive"] += verdict == "Inconclusive"
            print(json.dumps(dict(entry, report=report)), file=output)

    batch = []
    for start, steps, cut in paths(initial, rows, depth):
        if counts["paths"] == limit:
            counts["path_cut"] = True
            break
        counts["paths"] += 1
        counts["depth_cut"] += cut
        history = project(mapping, steps)
        if history is None:
            counts["pending"] += 1
        elif not history["operations"]:
            counts["empty"] += 1
        else:
            batch.append(dict(start=start, steps=steps, depth_cut=cut, history=history))
            counts["emitted"] += 1
            if len(batch) == 64:
                emit(batch)
                batch.clear()
    if batch:
        emit(batch)
    return counts


def status(counts):
    if counts["violated"]:
        return 1
    if not counts["emitted"] or any(
        counts[k] for k in ("depth_cut", "path_cut", "pending", "inconclusive")
    ):
        return 2
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("graph", type=Path)
    parser.add_argument("mapping", type=Path)
    parser.add_argument("--max-paths", type=int, default=1000)
    parser.add_argument("--max-depth", type=int, default=64)
    parser.add_argument("--check", metavar="EXECUTABLE")
    args = parser.parse_args()
    try:
        counts = run(
            json.loads(args.graph.read_text(encoding="utf-8")),
            json.loads(args.mapping.read_text(encoding="utf-8")),
            args.max_depth,
            args.max_paths,
            sys.stdout,
            args.check,
        )
    except (OSError, KeyError, TypeError, ValueError, subprocess.CalledProcessError) as e:
        parser.error(str(e))
    print(json.dumps(counts), file=sys.stderr)
    return status(counts)


if __name__ == "__main__":
    sys.exit(main())
