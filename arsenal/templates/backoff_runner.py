#!/usr/bin/env python3
"""Reusable rate-aware staged job runner with exponential backoff and cursor resume.

Distinguishes confirmed negative responses from transient timeouts/resets/429s
and persists progress to workspace/jobs/<job_id>.json so operators can resume
cleanly across turns or slice rotations without repeating completed inputs.
"""

from __future__ import annotations

import json
import os
import random
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Callable, Iterable, Literal

Outcome = Literal["hit", "rejected", "ambiguous", "ratelimit"]


@dataclass
class JobState:
    job_id: str
    stage: int = 1
    cursor: int = 0
    hits: list[str] | None = None
    ambiguous: list[str] | None = None
    status: str = "running"  # running | paused_ratelimit | completed

    def to_dict(self) -> dict:
        return {
            "job_id": self.job_id,
            "stage": self.stage,
            "cursor": self.cursor,
            "hits": self.hits or [],
            "ambiguous": self.ambiguous or [],
            "status": self.status,
            "updated_at": int(time.time()),
        }


def load_job_state(path: Path, job_id: str) -> JobState:
    if path.exists():
        raw = json.loads(path.read_text(encoding="utf-8"))
        return JobState(
            job_id=job_id,
            stage=int(raw.get("stage", 1)),
            cursor=int(raw.get("cursor", 0)),
            hits=list(raw.get("hits", [])),
            ambiguous=list(raw.get("ambiguous", [])),
            status=str(raw.get("status", "running")),
        )
    return JobState(job_id=job_id, hits=[], ambiguous=[])


def save_job_state(path: Path, st: JobState) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(st.to_dict(), indent=2), encoding="utf-8")
    os.replace(tmp, path)


def run_staged_job(
    job_id: str,
    items: Iterable[str],
    probe_fn: Callable[[str], Outcome],
    jobs_dir: str = "jobs",
    rate_per_sec: float = 2.0,
    max_consecutive_backoff: int = 4,
    max_items: int = 200,
) -> JobState:
    """Iterate items conservatively from saved cursor with backoff + jitter."""
    state_path = Path(jobs_dir) / f"{job_id}.json"
    st = load_job_state(state_path, job_id)
    st.status = "running"
    item_list = list(items)
    min_interval = 1.0 / max(rate_per_sec, 0.1)
    consecutive_backoff = 0
    processed = 0

    for idx in range(st.cursor, len(item_list)):
        if processed >= max_items:
            break
        candidate = item_list[idx]
        t0 = time.monotonic()
        outcome = probe_fn(candidate)
        processed += 1

        if outcome == "hit":
            st.hits.append(candidate)
            st.cursor = idx + 1
            consecutive_backoff = 0
        elif outcome == "rejected":
            st.cursor = idx + 1
            consecutive_backoff = 0
        elif outcome in ("ambiguous", "ratelimit"):
            st.ambiguous.append(candidate)
            consecutive_backoff += 1
            if consecutive_backoff >= max_consecutive_backoff:
                st.status = "paused_ratelimit"
                save_job_state(state_path, st)
                return st
            delay = min(30.0, (2.0 ** consecutive_backoff) + random.uniform(0.2, 1.0))
            time.sleep(delay)
            continue

        if processed % 10 == 0:
            save_job_state(state_path, st)
        elapsed = time.monotonic() - t0
        if elapsed < min_interval:
            time.sleep(min_interval - elapsed)

    if st.cursor >= len(item_list):
        st.status = "completed"
    save_job_state(state_path, st)
    return st
