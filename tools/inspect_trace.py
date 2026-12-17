"""Check saved traces offline and export an interactive HTML file or Graphviz graph."""

import json, argparse
from pathlib import Path
from evidence import replay, require


def validate(d):
    require(d.get("format") == "sr-evidence/1", "unknown evidence version")
    q = d["request"]
    rows = d["rows"]
    require(q["mode"] in ("Terminal", "Tlc"), "invalid mode")
    require(not d["differences"], "checker discrepancy")
    for backend, name in [("tl", "stateright-tl"), ("upstream", "stateright")]:
        rep = d[backend]
        require(
            rep["backend"] == name and rep["version"] == "stateright/1", "wrong checker"
        )
        require("complete" in rep, "incomplete graph")
        seen = set(q["initial"])
        require(all(0 <= x < len(rows) for x in seen), "root bounds")
        dist = {s: 0 for s in seen}
        order = list(seen)
        edge_count = 0
        for s in order:
            row = rows[s]
            edge_count += len(row["actions"]) + int(
                not row["actions"] or q["mode"] == "Tlc"
            )
            for a in row["actions"]:
                t = a["to"]
                require(0 <= t < len(rows) and a["name"], "bad edge")
                if t not in dist:
                    dist[t] = dist[s] + 1
                    order.append(t)
        g = rep["complete"]
        require(
            g["states"] == len(dist) == len(rows)
            and g["edges"] == edge_count
            and g["depth"] == max(dist.values()),
            "graph mismatch",
        )
        for query, x in zip(q["queries"], rep["results"], strict=True):
            v = x["verdict"]
            require(
                (v == "Inconclusive" and x.get("reason"))
                or v
                in (
                    ("Witness", "Unreachable")
                    if query["kind"] == "reach"
                    else ("Verified", "Violated")
                ),
                "bad verdict",
            )
            require(("trace" in x) == (v in ("Witness", "Violated")), "trace presence")
            replay(q, rows, query, x)
    for a, b in zip(d["tl"]["results"], d["upstream"]["results"]):
        require(
            a["verdict"] == b["verdict"]
            or "Inconclusive" in [a["verdict"], b["verdict"]],
            "disagreement",
        )


def dot(d):
    yield 'digraph model { rankdir=LR; node [shape=circle,fontname="Helvetica"];'
    highlighted = {}
    for x in d["tl"]["results"]:
        if x["verdict"] != "Violated":
            continue
        t = x["trace"]
        s = t["start"]
        for part, col in [("prefix", "#bc4c19"), ("cycle", "#9b2474")]:
            for h in t[part]:
                highlighted[s, h["slot"]] = col
                s = h["to"]
    for i, row in enumerate(d["rows"]):
        if i in d["request"]["initial"]:
            yield f"{i} [shape=doublecircle];"
        for k, e in enumerate(row["actions"]):
            col = highlighted.get((i, k), "#597486")
            label = json.dumps(str(k) + " " + e["name"], ensure_ascii=False)
            yield f'{i} -> {e["to"]} [label={label},color="{col}"];'
        if not row["actions"] or d["request"]["mode"] == "Tlc":
            yield f'{i} -> {i} [style=dashed,label="stutter"];'
    yield "}"


def html(data):
    template = (Path(__file__).resolve().parent / "viewer.html").read_text()
    return template.replace(
        "/*EVIDENCE*/null", json.dumps(data).replace("<", "\\u003c")
    )


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("file", type=Path)
    ap.add_argument("--html", type=Path)
    ap.add_argument("--dot", type=Path)
    args = ap.parse_args()
    d = json.loads(args.file.read_text())
    validate(d)
    for b in ["tl", "upstream"]:
        for i, r in enumerate(d[b]["results"]):
            print(b, i, r["verdict"], r.get("reason", ""))
    if args.dot:
        args.dot.write_text("\n".join(dot(d)) + "\n")
    if args.html:
        args.html.write_text(html(d))
