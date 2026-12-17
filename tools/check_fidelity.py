#!/usr/bin/env python3
"""Verifies byte-for-byte logic fidelity between upstream/time_*.go and internal/rt/*/time_upstream.go.

Fails with non-zero exit if ANY line differs outside the strictly whitelisted
packaging header (package name, 3 internal stdlib import paths, and 8 //go:
compiler directives).
"""

from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
import gen_revisions  # noqa: E402


def main() -> int:
    ok = True
    for rev in gen_revisions.REVISIONS:
        up_path = gen_revisions.UPSTREAM / rev["upstream"]
        gen_path = gen_revisions.OUT_ROOT / rev["pkg"] / "time_upstream.go"
        up_lines = up_path.read_text(encoding="utf-8").splitlines()
        gen_lines = gen_path.read_text(encoding="utf-8").splitlines()

        if len(up_lines) != len(gen_lines):
            print(f"FAIL {rev['pkg']}: line count mismatch ({len(up_lines)} vs {len(gen_lines)})")
            ok = False
            continue

        expected_lines = gen_revisions.transform_upstream(
            up_path.read_text(encoding="utf-8"), rev["pkg"]
        ).splitlines()
        if gen_lines != expected_lines:
            print(f"FAIL {rev['pkg']}: generated file drifted from deterministic transform")
            ok = False
            continue

        changed = 0
        for idx, (u, g) in enumerate(zip(up_lines, gen_lines), start=1):
            if u == g:
                continue
            changed += 1
            # Enforce whitelist: only package line, import map, or //go: directives.
            if u == "package runtime" and g == f"package {rev['pkg']}":
                continue
            if u.strip() in gen_revisions.IMPORT_MAP:
                continue
            if gen_revisions.DIRECTIVE_RE.match(u):
                continue
            print(f"FAIL {rev['pkg']}:{idx}: unauthorized diff:\n  upstream:  {u}\n  generated: {g}")
            ok = False

        print(
            f"OK   {rev['pkg']:10s} ({rev['commit'][:10]}): "
            f"{len(up_lines)} lines checked, {changed} packaging-only lines adapted, 0 logic lines changed"
        )
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
