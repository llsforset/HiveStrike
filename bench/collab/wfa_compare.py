"""Offline comparison for completed local WFA office batches. No model calls."""

import argparse
import csv
import hashlib
import json
import sys
from pathlib import Path


def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate JSON key")
    return obj


def read(path):
    return json.loads(path.read_bytes(), object_pairs_hook=unique)


def summarize(root, inputs):
    batch = root / "batch"
    state = read(batch / "state.json")
    policy = state["Policy"]
    seed = policy.get("OfficeSeed")
    if not seed:
        raise ValueError(f"{root} is not a seeded office batch")
    docs = state["Documents"]
    events = [json.loads(line) for line in (root / "visits.ndjson").read_text().splitlines()]
    first = {e["task"]: e for e in events if e["visit"] == 1}
    if (len(events) != sum(d["Visit"] for d in docs)
            or len(first) != len(docs)
            or any(d["State"] in ("queued", "writing", "paused") for d in docs)):
        raise ValueError(f"{root} has incomplete visits")
    paired = passed = fixed = harmed = missed = 0
    for doc in docs:
        task = doc["ID"]
        grade = batch / "grade" / task
        work = root / "data/workspaces" / task
        protected = read(grade / "protected.json")
        for name, digest in protected.items():
            if hashlib.sha256((work / name).read_bytes()).hexdigest() != digest:
                raise ValueError(f"{root} {task} source changed: {name}")
        expected = read(grade / "expected.json")
        fingerprint = (protected, expected)
        if inputs.setdefault((seed, task), fingerprint) != fingerprint:
            raise ValueError(f"different inputs or labels for seed {seed} {task}")
        if policy["Mode"] != "adaptive":
            continue
        folder = batch / "workers" / (task + "_v1_writer")
        if not (folder / "merge.json").exists():
            continue
        draft = read(folder / "draft-cells.json")
        final = read(folder / "merge.json")["report"]["decisions"]
        if set(final) != set(expected) or not draft.keys() <= expected.keys():
            raise ValueError(f"{folder} invalid coverage")
        right = sum(final[key] == val for key, val in expected.items())
        if abs(100 * right / len(expected) - first[task]["score"]) > 0.01:
            raise ValueError(f"{folder} grade mismatch")
        paired += 1
        passed += draft == expected
        for key, val in expected.items():
            before = draft.get(key) == val
            after = final[key] == val
            fixed += int(not before and after)
            harmed += int(before and not after)
            missed += int(not after)
    return dict(
        batch=root.name, seed=seed, mode=policy["Mode"], helpers=policy["PerDoc"]-1,
        docs=len(docs), paired=paired, draft_pass=passed if paired else "",
        first_pass=sum(e["state"] == "accepted" for e in first.values()),
        final_pass=sum(d["State"] == "accepted" for d in docs),
        fixed=fixed if paired else "", regressed=harmed if paired else "",
        remaining=missed if paired else "", visits=len(events),
        first_tokens=sum(e["tokens"] for e in first.values()),
        all_tokens=sum(d["Tokens"] for d in docs),
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directories", type=Path, nargs="+",
                        help="WFA -keep-dir containing visits.ndjson and batch/state.json")
    args = parser.parse_args()
    inputs = {}
    try:
        rows = [summarize(folder, inputs) for folder in args.directories]
    except (OSError, ValueError, TypeError, KeyError) as err:
        parser.error(str(err))
    writer = csv.DictWriter(sys.stdout, fieldnames=list(rows[0]))
    writer.writeheader()
    writer.writerows(rows)


if __name__ == "__main__":
    main()
