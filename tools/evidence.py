"""Independent fixed-point evaluation of saved finite paths and infinite lassos."""


def require(ok, message):
    if not ok:
        raise ValueError(message)


def replay(request, rows, query, result):
    trace = result.get("trace")
    if trace is None:
        require(result["verdict"] not in ("Violated", "Witness"), "missing trace")
        return
    s = trace["start"]
    require(s in request["initial"], "invalid start")
    states = []
    edges = []
    for part in ("prefix", "cycle"):
        entry = s
        for hop in trace[part]:
            states.append(s)
            row = rows[s]["actions"]
            k = hop["slot"]
            if k == -1:
                require(request["mode"] == "Tlc" or not row, "illegal stutter")
                edge = {"name": "", "to": s, "truth": []}
            else:
                require(0 <= k < len(row), "slot")
                edge = row[k]
            require(
                hop["to"] == edge["to"] and hop["action"] == edge["name"],
                "hop mismatch",
            )
            edges.append(edge)
            s = edge["to"]
    require(entry == s, "cycle closure")
    root = query["root"]
    if query["kind"] != "ltl":
        require(not trace["cycle"], "unexpected cycle")
        if query["kind"] == "ctlstar":
            # Only the failing initial vertex is reported. A linear path
            # cannot certify a branching-time violation.
            require(not trace["prefix"] and result["verdict"] == "Violated", "bad CTL* root")
            return
        if query["kind"] == "recover":
            todo = [s]
            seen = {s}
            for v in todo:
                require(root not in rows[v]["truth"], "not a trap")
                for a in rows[v]["actions"]:
                    if a["to"] not in seen:
                        seen.add(a["to"])
                        todo.append(a["to"])
        else:
            require(
                (root in rows[s]["truth"]) == (query["kind"] == "reach"),
                "wrong terminal valuation",
            )
        return
    n = len(states)
    start = len(trace["prefix"])
    require(start < n, "missing loop")
    for a in query["fair"]:
        enabled = [
            any(a["id"] in e["truth"] for e in rows[v]["actions"])
            for v in states[start:]
        ]
        if (any if a["strong"] else all)(enabled):
            require(any(a["id"] in e["truth"] for e in edges[start:]), "unfair cycle")
    universe = set(range(n))

    def pre(x):
        return {i - 1 for i in x if i > 0} | ({n - 1} if start in x else set())

    def until(p, q, greatest=False):
        # Fixed point of q OR (p AND next Z). Each vertex has one successor.
        z = universe if greatest else set()
        while True:
            y = q | (p & pre(z))
            if y == z:
                return y
            z = y

    def always(x):
        return universe - until(universe, universe - x)

    values = []
    for i, node in enumerate(request["nodes"]):
        op = node["op"]
        if op == "state":
            v = {j for j, s in enumerate(states) if i in rows[s]["truth"]}
        elif op in ("exists", "forall"):
            # Mixed batch. Quantified expressions cannot occur below LTL.
            v = set()
        elif op == "step":
            v = {j for j, a in enumerate(edges) if i in a["truth"]}
        else:
            a, b = values[node["left"]], values[node["right"]]
            if op == "not":
                v = universe - a
            elif op == "and":
                v = a & b
            elif op == "or":
                v = a | b
            elif op == "implies":
                v = (universe - a) | b
            elif op == "next":
                v = pre(a)
            elif op == "always":
                v = always(a)
            elif op == "eventually":
                v = until(universe, a)
            elif op == "leads_to":
                v = always((universe - a) | until(universe, b))
            elif op == "release":
                v = universe - until(universe - a, universe - b)
            elif op in ("until", "weak_until"):
                v = until(a, b, op == "weak_until")
            else:
                raise ValueError(op)
        values.append(v)
    require(0 not in values[root], "lasso satisfies property")
