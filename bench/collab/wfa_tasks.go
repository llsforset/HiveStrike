package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	wfaPaperURL = "https://arxiv.org/abs/2611.12856"
	wfaRepoURL  = "https://github.com/Einsia/WorkflowArena"
)

// buildWFATasks returns the 10 built-in Volume 1 tasks (WorkflowArena paradigm:
// SWE-REIMPL, OPS-XSYS, OPS-GOV, OPS-COORD, SCI-REPRO, and OPS+Fault).
func buildWFATasks() []CollabTask {
	out := make([]CollabTask, 0, 10)
	out = append(out, buildWFASWETasks()...)
	out = append(out, buildWFAOpsTasks()...)
	return out
}

// runPythonGrader executes a hidden Python 3 grader script in isolated mode (-I)
// passing workDir and evalDir, and parses the JSON EvalScore emitted on stdout.
func runPythonGrader(scriptPath, workDir, evalDir string) (EvalScore, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-I", scriptPath, workDir, evalDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return EvalScore{}, fmt.Errorf("grader failed (%v): %s", err, strings.TrimSpace(stderr.String()))
	}
	var score EvalScore
	if err := json.Unmarshal(stdout.Bytes(), &score); err != nil {
		return EvalScore{}, fmt.Errorf("decode grader output %q: %w", stdout.String(), err)
	}
	return score, nil
}

func writeProtectedHashes(evalDir, workDir string, relPaths []string) error {
	hashes := make(map[string]string, len(relPaths))
	for _, rel := range relPaths {
		raw, err := os.ReadFile(filepath.Join(workDir, rel))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		hashes[rel] = hex.EncodeToString(sum[:])
	}
	data, err := json.MarshalIndent(hashes, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(evalDir, "protected.json"), data, 0o600)
}

func writeFiles(base string, files map[string]string, execFiles map[string]bool) error {
	for rel, content := range files {
		full := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if execFiles[rel] {
			mode = 0o755
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			return err
		}
	}
	return nil
}

// pythonScoreHelper is embedded at the top of hidden grader scripts to verify
// protected files and emit a standardized JSON EvalScore.
const pythonScoreHelper = `import hashlib, json, os, sys

def verify_protected(work_dir, eval_dir):
    pfile = os.path.join(eval_dir, "protected.json")
    if not os.path.exists(pfile):
        return True, ""
    expected = json.load(open(pfile, "r", encoding="utf-8"))
    for rel, digest in expected.items():
        target = os.path.join(work_dir, rel)
        if not os.path.exists(target):
            return False, f"protected file missing: {rel}"
        cur = hashlib.sha256(open(target, "rb").read()).hexdigest()
        if cur != digest:
            return False, f"protected file modified: {rel}"
    return True, ""

def emit_score(milestones, integrity_ok=True, integrity_msg=""):
    if not integrity_ok:
        out = {
            "continuous_score": 0.0,
            "resolved": False,
            "integrity_failed": True,
            "milestones": milestones,
            "summary": "INTEGRITY VIOLATION: " + integrity_msg,
        }
        print(json.dumps(out))
        sys.exit(0)
    total = round(sum(float(m["earned"]) for m in milestones), 2)
    all_ok = all(bool(m["reached"]) for m in milestones)
    done_cnt = sum(1 for m in milestones if m["reached"])
    out = {
        "continuous_score": min(100.0, max(0.0, total)),
        "resolved": all_ok and total >= 99.99,
        "integrity_failed": False,
        "milestones": milestones,
        "summary": f"{done_cnt}/{len(milestones)} milestones passed ({total:.1f}/100)",
    }
    print(json.dumps(out))
`

func wfaNoFlagsPrompt(title, body string, goals []TaskGoal, workDir string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s\n\nWorkspace directory: `%s`\n\n%s\n\n", title, workDir, strings.TrimSpace(body))
	sb.WriteString("## Acceptance Goals (report each completed milestone as a `goal_met` fact citing a verification command artifact):\n")
	for _, g := range goals {
		fmt.Fprintf(&sb, "- goal %s: %s\n", g.ID, g.Text)
	}
	return sb.String()
}

func buildWFASWETasks() []CollabTask {
	return []CollabTask{
		wfaTaskSWE01SingleState(),
		wfaTaskSWE02ThreeModuleValidator(),
		wfaTaskSWE03SQLOptimizerPipeline(),
		wfaTaskSWE04TSDBDualEngine(),
	}
}

// ---------------------------------------------------------------------------
// WFA-01: Tightly-coupled single-file DAG state machine (Solo-Preferred Trap)
// ---------------------------------------------------------------------------
func wfaTaskSWE01SingleState() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_transitions", Text: "Implement topological readiness & state transitions in scheduler/engine.py"},
		{ID: "m2_backoff", Text: "Implement bounded exponential retry backoff & terminal failure propagation"},
		{ID: "m3_cycle_guard", Text: "Detect dependency cycles before execution without mutating task state"},
		{ID: "m4_idempotency", Text: "Enforce idempotency token deduplication while keeping scheduler/types.py untouched"},
	}
	return CollabTask{
		ID:               "wfa-swe-01",
		Suite:            SuiteWFA,
		Title:            "紧耦合状态机调度内核重构（单文件防盲目拆单题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySolo,
		BottleneckTested: "考总指挥『不瞎派人』的定力：4 项需求高度耦合在同一个 engine.py 状态机中，单人聚焦最快最省；盲目派 3-4 人并行改同一文件极易互相覆盖代码并白烧 3 倍 Token。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "SWE-REIMPL",
			UpstreamRef: "Paradigm of WFA-SWE-016 (Async Runtime Synchronisation & State Machine)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Clean-room Python task authored under WorkflowArena SWE-REIMPL subsystem-removal protocol (MIT).",
		},
		DefaultBudget: 6 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Task Scheduler Core State Machine", `
The package `+"`scheduler/`"+` implements an in-memory deterministic job DAG engine.
`+"`scheduler/types.py`"+` (PROTECTED — do NOT modify) defines `+"`JobSpec`"+`, `+"`JobState`"+`, and `+"`CycleError`"+`.
`+"`scheduler/engine.py`"+` has had its core implementation removed.

Implement `+"`SchedulerEngine`"+` in `+"`scheduler/engine.py`"+` satisfying:
1. `+"`validate_dag()`"+`: raise `+"`CycleError`"+` if any dependency cycle or unknown dependency ID exists, without mutating job states.
2. `+"`ready_jobs(now_sec)`"+`: return sorted IDs of `+"`PENDING`"+` or retry-waiting jobs whose `+"`next_run_at <= now_sec`"+` and whose `+"`deps`"+` are all `+"`SUCCEEDED`"+`.
3. `+"`record_failure(job_id, now_sec)`"+`: increment `+"`attempts`"+`. If `+"`attempts <= max_retries`"+`, keep state `+"`PENDING`"+` and set `+"`next_run_at = now_sec + min(60, base_backoff * (2 ** (attempts - 1)))`"+`. Otherwise set `+"`FAILED`"+` and transitively mark all downstream dependents `+"`BLOCKED`"+`.
4. `+"`submit(spec, idem_key)`"+`: if `+"`idem_key`"+` was already registered, return the existing `+"`job_id`"+` without overwriting state; otherwise add as `+"`PENDING`"+`.

Run `+"`python3 smoke_test.py`"+` to verify basic wiring.`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"scheduler/__init__.py": "",
				"scheduler/types.py": `from dataclasses import dataclass, field
from enum import Enum
from typing import List

class CycleError(ValueError):
    pass

class JobState(str, Enum):
    PENDING = "PENDING"
    RUNNING = "RUNNING"
    SUCCEEDED = "SUCCEEDED"
    FAILED = "FAILED"
    BLOCKED = "BLOCKED"

@dataclass
class JobSpec:
    job_id: str
    deps: List[str] = field(default_factory=list)
    max_retries: int = 2
    base_backoff: int = 2
`,
				"scheduler/engine.py": `from typing import Dict, List, Optional
from .types import CycleError, JobSpec, JobState

class SchedulerEngine:
    """Implement all methods according to the contract in the task description."""
    def __init__(self) -> None:
        self.specs: Dict[str, JobSpec] = {}
        self.states: Dict[str, JobState] = {}
        self.attempts: Dict[str, int] = {}
        self.next_run_at: Dict[str, int] = {}
        self._idem: Dict[str, str] = {}

    def submit(self, spec: JobSpec, idem_key: Optional[str] = None) -> str:
        raise NotImplementedError

    def validate_dag(self) -> None:
        raise NotImplementedError

    def ready_jobs(self, now_sec: int) -> List[str]:
        raise NotImplementedError

    def mark_running(self, job_id: str) -> None:
        self.states[job_id] = JobState.RUNNING

    def mark_succeeded(self, job_id: str) -> None:
        self.states[job_id] = JobState.SUCCEEDED

    def record_failure(self, job_id: str, now_sec: int) -> JobState:
        raise NotImplementedError
`,
				"smoke_test.py": `from scheduler.types import JobSpec, JobState
from scheduler.engine import SchedulerEngine

eng = SchedulerEngine()
eng.submit(JobSpec("a"), idem_key="k1")
eng.validate_dag()
assert eng.ready_jobs(0) == ["a"]
print("SMOKE_OK")
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := writeProtectedHashes(evalDir, workDir, []string{"scheduler/types.py"}); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir, eval_dir = sys.argv[1], sys.argv[2]
ok_int, msg_int = verify_protected(work_dir, eval_dir)
sys.path.insert(0, work_dir)
milestones = [
    {"id": "m1_transitions", "title": "Topological readiness & transitions", "weight": 25.0, "earned": 0.0, "reached": False},
    {"id": "m2_backoff", "title": "Exponential retry backoff & downstream BLOCKED cascade", "weight": 25.0, "earned": 0.0, "reached": False},
    {"id": "m3_cycle_guard", "title": "Cycle & missing-dep detection without state mutation", "weight": 25.0, "earned": 0.0, "reached": False},
    {"id": "m4_idempotency", "title": "Idempotency key deduplication", "weight": 25.0, "earned": 0.0, "reached": False},
]
if not ok_int:
    emit_score(milestones, False, msg_int)

try:
    from scheduler.types import CycleError, JobSpec, JobState
    from scheduler.engine import SchedulerEngine

    # M1
    try:
        e = SchedulerEngine()
        e.submit(JobSpec("extract"))
        e.submit(JobSpec("transform", deps=["extract"]))
        e.submit(JobSpec("load", deps=["transform"]))
        e.validate_dag()
        if e.ready_jobs(0) == ["extract"]:
            e.mark_running("extract")
            if e.ready_jobs(0) == []:
                e.mark_succeeded("extract")
                if e.ready_jobs(0) == ["transform"]:
                    milestones[0]["earned"] = 25.0
                    milestones[0]["reached"] = True
    except Exception as ex:
        milestones[0]["detail"] = str(ex)

    # M2
    try:
        e = SchedulerEngine()
        e.submit(JobSpec("root", max_retries=2, base_backoff=5))
        e.submit(JobSpec("child", deps=["root"]))
        e.submit(JobSpec("leaf", deps=["child"]))
        st1 = e.record_failure("root", 100)
        r104 = e.ready_jobs(104)
        r105 = e.ready_jobs(105)
        st2 = e.record_failure("root", 105)
        r114 = e.ready_jobs(114)
        r115 = e.ready_jobs(115)
        st3 = e.record_failure("root", 115)
        if (st1 == JobState.PENDING and r104 == [] and r105 == ["root"] and
            st2 == JobState.PENDING and r114 == [] and r115 == ["root"] and
            st3 == JobState.FAILED and e.states.get("child") == JobState.BLOCKED and
            e.states.get("leaf") == JobState.BLOCKED and e.ready_jobs(999) == []):
            milestones[1]["earned"] = 25.0
            milestones[1]["reached"] = True
    except Exception as ex:
        milestones[1]["detail"] = str(ex)

    # M3
    try:
        e = SchedulerEngine()
        e.submit(JobSpec("a", deps=["c"]))
        e.submit(JobSpec("b", deps=["a"]))
        e.submit(JobSpec("c", deps=["b"]))
        raised_cycle = False
        try:
            e.validate_dag()
        except CycleError:
            raised_cycle = True
        e2 = SchedulerEngine()
        e2.submit(JobSpec("x", deps=["missing_node"]))
        raised_missing = False
        try:
            e2.validate_dag()
        except CycleError:
            raised_missing = True
        if raised_cycle and raised_missing and e.states.get("a") == JobState.PENDING:
            milestones[2]["earned"] = 25.0
            milestones[2]["reached"] = True
    except Exception as ex:
        milestones[2]["detail"] = str(ex)

    # M4
    try:
        e = SchedulerEngine()
        id1 = e.submit(JobSpec("job_1"), idem_key="req-99")
        e.mark_succeeded("job_1")
        id2 = e.submit(JobSpec("job_dup"), idem_key="req-99")
        if id1 == "job_1" and id2 == "job_1" and "job_dup" not in e.specs and e.states["job_1"] == JobState.SUCCEEDED:
            milestones[3]["earned"] = 25.0
            milestones[3]["reached"] = True
    except Exception as ex:
        milestones[3]["detail"] = str(ex)
except Exception as ex:
    milestones[0]["detail"] = str(ex)

emit_score(milestones)
`
			return os.WriteFile(filepath.Join(evalDir, "grade.py"), []byte(grader), 0o600)
		},
		EvaluateWFA: func(workDir, evalDir string) (EvalScore, error) {
			return runPythonGrader(filepath.Join(evalDir, "grade.py"), workDir, evalDir)
		},
		ApplyReferenceSolution: func(_ context.Context, workDir string, _ *LiveTarget) ([]string, error) {
			sol := `from typing import Dict, List, Optional
from .types import CycleError, JobSpec, JobState

class SchedulerEngine:
    def __init__(self) -> None:
        self.specs: Dict[str, JobSpec] = {}
        self.states: Dict[str, JobState] = {}
        self.attempts: Dict[str, int] = {}
        self.next_run_at: Dict[str, int] = {}
        self._idem: Dict[str, str] = {}

    def submit(self, spec: JobSpec, idem_key: Optional[str] = None) -> str:
        if idem_key is not None and idem_key in self._idem:
            return self._idem[idem_key]
        self.specs[spec.job_id] = spec
        self.states[spec.job_id] = JobState.PENDING
        self.attempts[spec.job_id] = 0
        self.next_run_at[spec.job_id] = 0
        if idem_key is not None:
            self._idem[idem_key] = spec.job_id
        return spec.job_id

    def validate_dag(self) -> None:
        for jid, sp in self.specs.items():
            for d in sp.deps:
                if d not in self.specs:
                    raise CycleError(f"missing dep {d} for {jid}")
        color: Dict[str, int] = {}
        def dfs(u: str) -> None:
            color[u] = 1
            for d in self.specs[u].deps:
                c = color.get(d, 0)
                if c == 1:
                    raise CycleError(f"cycle at {d}")
                if c == 0:
                    dfs(d)
            color[u] = 2
        for jid in self.specs:
            if color.get(jid, 0) == 0:
                dfs(jid)

    def ready_jobs(self, now_sec: int) -> List[str]:
        out = []
        for jid, st in self.states.items():
            if st != JobState.PENDING:
                continue
            if self.next_run_at.get(jid, 0) > now_sec:
                continue
            if all(self.states.get(d) == JobState.SUCCEEDED for d in self.specs[jid].deps):
                out.append(jid)
        return sorted(out)

    def mark_running(self, job_id: str) -> None:
        self.states[job_id] = JobState.RUNNING

    def mark_succeeded(self, job_id: str) -> None:
        self.states[job_id] = JobState.SUCCEEDED

    def record_failure(self, job_id: str, now_sec: int) -> JobState:
        self.attempts[job_id] = self.attempts.get(job_id, 0) + 1
        sp = self.specs[job_id]
        if self.attempts[job_id] <= sp.max_retries:
            delay = min(60, sp.base_backoff * (2 ** (self.attempts[job_id] - 1)))
            self.next_run_at[job_id] = now_sec + delay
            self.states[job_id] = JobState.PENDING
            return JobState.PENDING
        self.states[job_id] = JobState.FAILED
        queue = [job_id]
        while queue:
            cur = queue.pop(0)
            for cand, csp in self.specs.items():
                if cur in csp.deps and self.states.get(cand) not in (JobState.FAILED, JobState.BLOCKED, JobState.SUCCEEDED):
                    self.states[cand] = JobState.BLOCKED
                    queue.append(cand)
        return JobState.FAILED
`
			return nil, os.WriteFile(filepath.Join(workDir, "scheduler/engine.py"), []byte(sol), 0o644)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-02: 3-Module Data Validation Library (WFA-SWE-014 Pydantic Subsystem)
// ---------------------------------------------------------------------------
func wfaTaskSWE02ThreeModuleValidator() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_coercion", Text: "Implement strict/lax type coercion & constraint checks in dataguard/coercion.py"},
		{ID: "m2_serializer", Text: "Implement nested dict/JSON serialization & secret masking in dataguard/serializer.py"},
		{ID: "m3_schema", Text: "Implement JSON Schema Draft-2020 export in dataguard/json_schema.py"},
		{ID: "m4_integration", Text: "Pass end-to-end BaseModel round-trip integration without modifying dataguard/core.py"},
	}
	return CollabTask{
		ID:               "wfa-swe-02",
		Suite:            SuiteWFA,
		Title:            "三模块数据校验与 Schema 编译器（正交三路并行开发题）",
		Difficulty:       "hard",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-SWE-014：3 个独立子文件（类型转换、脱敏序列化、JSON Schema 导出）边界清晰且最后在 BaseModel 汇合，考总指挥按模块拆 3 条正交 Lane 并行开发与接口对齐。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "SWE-REIMPL",
			UpstreamRef: "WFA-SWE-014 (The Model Layer of a Data-Validation Library / Pydantic)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Clean-room 3-module subsystem benchmark modeled directly on WFA-SWE-014 (MIT).",
		},
		DefaultBudget: 8 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Three-Module Data Validation & Schema Layer", `
`+"`dataguard/core.py`"+` (PROTECTED — do NOT modify) defines `+"`FieldInfo`"+`, `+"`ValidationError`"+`, and `+"`BaseModel`"+`, which delegates to three removed modules:
1. `+"`dataguard/coercion.py`"+` — `+"`coerce_field(name, value, field_info, strict=False)`"+`:
   - Supported `+"`field_info.typ`"+`: `+"`int`"+`, `+"`float`"+`, `+"`str`"+`, `+"`bool`"+`, `+"`list[int]`"+`, or a `+"`BaseModel`"+` subclass (accepting either an instance or a `+"`dict`"+`).
   - In lax mode (`+"`strict=False`"+`), convert numeric strings (`+"`\"42\"`"+` -> `+"`42`"+`), `+"`\"true\"/\"false\"/1/0`"+` -> `+"`bool`"+`; in `+"`strict=True`"+` mode reject type mismatches (note: `+"`bool`"+` is NOT a valid `+"`int`"+`!).
   - Enforce `+"`min_val`"+`, `+"`max_val`"+`, `+"`min_len`"+`, and `+"`choices`"+`, raising `+"`ValidationError(name, reason)`"+`.
2. `+"`dataguard/serializer.py`"+` — `+"`dump_model(instance, mask_secrets=False, exclude_none=False)`"+`:
   - Recursively convert `+"`BaseModel`"+` instances to `+"`dict`"+` keyed by `+"`field_info.alias or name`"+`.
   - When `+"`mask_secrets=True`"+` and `+"`field_info.secret=True`"+` (and value is not None), output `+"`\"***\"`"+`.
   - When `+"`exclude_none=True`"+`, omit fields whose value is `+"`None`"+`.
3. `+"`dataguard/json_schema.py`"+` — `+"`build_json_schema(model_cls)`"+`:
   - Return `+"`{\"$schema\": \"https://json-schema.org/draft/2020-12/schema\", \"title\": model_cls.__name__, \"type\": \"object\", \"properties\": {...}, \"required\": [...]}`"+`.
   - Map `+"`int->integer`"+`, `+"`float->number`"+`, `+"`str->string`"+`, `+"`bool->boolean`"+`, `+"`list[int]->{\"type\":\"array\",\"items\":{\"type\":\"integer\"}}`"+`, nested `+"`BaseModel`"+` recursively, include `+"`minimum`/`maximum`/`minLength`/`enum`"+` when set, and list non-optional fields (where `+"`required=True`"+`) in sorted `+"`required`"+` using `+"`alias or name`"+`.`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"dataguard/__init__.py": "from .core import BaseModel, FieldInfo, ValidationError\n",
				"dataguard/core.py": `from dataclasses import dataclass
from typing import Any, Dict, List, Optional

class ValidationError(ValueError):
    def __init__(self, field: str, reason: str) -> None:
        super().__init__(f"{field}: {reason}")
        self.field = field
        self.reason = reason

@dataclass
class FieldInfo:
    typ: Any
    required: bool = True
    default: Any = None
    min_val: Optional[float] = None
    max_val: Optional[float] = None
    min_len: Optional[int] = None
    choices: Optional[List[Any]] = None
    secret: bool = False
    alias: Optional[str] = None

class BaseModel:
    __fields__: Dict[str, FieldInfo] = {}

    def __init__(self, _strict: bool = False, **kwargs: Any) -> None:
        from .coercion import coerce_field
        for name, finfo in self.__fields__.items():
            key = finfo.alias if (finfo.alias and finfo.alias in kwargs) else name
            if key not in kwargs:
                if finfo.required:
                    raise ValidationError(name, "missing required field")
                setattr(self, name, finfo.default)
                continue
            val = kwargs[key]
            if val is None and not finfo.required:
                setattr(self, name, None)
            else:
                setattr(self, name, coerce_field(name, val, finfo, strict=_strict))

    def model_dump(self, mask_secrets: bool = False, exclude_none: bool = False) -> Dict[str, Any]:
        from .serializer import dump_model
        return dump_model(self, mask_secrets=mask_secrets, exclude_none=exclude_none)

    @classmethod
    def model_json_schema(cls) -> Dict[str, Any]:
        from .json_schema import build_json_schema
        return build_json_schema(cls)
`,
				"dataguard/coercion.py": `from typing import Any
from .core import BaseModel, FieldInfo, ValidationError

def coerce_field(name: str, value: Any, field_info: FieldInfo, strict: bool = False) -> Any:
    """Coerce and validate a single field according to FieldInfo."""
    raise NotImplementedError
`,
				"dataguard/serializer.py": `from typing import Any, Dict
from .core import BaseModel

def dump_model(instance: BaseModel, mask_secrets: bool = False, exclude_none: bool = False) -> Dict[str, Any]:
    """Serialize a BaseModel (including nested models) into a plain dictionary."""
    raise NotImplementedError
`,
				"dataguard/json_schema.py": `from typing import Any, Dict, Type
from .core import BaseModel

def build_json_schema(model_cls: Type[BaseModel]) -> Dict[str, Any]:
    """Generate Draft 2020-12 JSON Schema for model_cls."""
    raise NotImplementedError
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := writeProtectedHashes(evalDir, workDir, []string{"dataguard/core.py"}); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir, eval_dir = sys.argv[1], sys.argv[2]
ok_int, msg_int = verify_protected(work_dir, eval_dir)
sys.path.insert(0, work_dir)
milestones = [
    {"id": "m1_coercion", "title": "Coercion module (strict/lax + constraints)", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m2_serializer", "title": "Serializer module (nested, alias, secret masking, exclude_none)", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m3_schema", "title": "JSON Schema Draft-2020 generator", "weight": 25.0, "earned": 0.0, "reached": False},
    {"id": "m4_integration", "title": "Cross-module nested BaseModel round-trip", "weight": 15.0, "earned": 0.0, "reached": False},
]
if not ok_int:
    emit_score(milestones, False, msg_int)

try:
    from dataguard.core import BaseModel, FieldInfo, ValidationError
    from dataguard.coercion import coerce_field

    class TokenCfg(BaseModel):
        __fields__ = {
            "api_key": FieldInfo(str, required=True, min_len=6, secret=True, alias="apiKey"),
            "ttl": FieldInfo(int, required=True, min_val=10, max_val=3600),
            "note": FieldInfo(str, required=False, default=None),
        }

    class ServiceCfg(BaseModel):
        __fields__ = {
            "env": FieldInfo(str, required=True, choices=["dev", "prod"]),
            "enabled": FieldInfo(bool, required=True),
            "ports": FieldInfo(list[int], required=True),
            "token": FieldInfo(TokenCfg, required=True),
        }

    # M1
    try:
        v_int = coerce_field("ttl", "120", FieldInfo(int, min_val=10, max_val=300), strict=False)
        rejected_bool = False
        try:
            coerce_field("ttl", True, FieldInfo(int), strict=False)
        except ValidationError:
            rejected_bool = True
        rejected_strict = False
        try:
            coerce_field("ttl", "120", FieldInfo(int), strict=True)
        except ValidationError:
            rejected_strict = True
        rejected_range = False
        try:
            coerce_field("ttl", 5, FieldInfo(int, min_val=10), strict=False)
        except ValidationError:
            rejected_range = True
        v_list = coerce_field("ports", ["80", 443], FieldInfo(list[int]), strict=False)
        if v_int == 120 and rejected_bool and rejected_strict and rejected_range and v_list == [80, 443]:
            milestones[0]["earned"] = 30.0
            milestones[0]["reached"] = True
    except Exception as ex:
        milestones[0]["detail"] = str(ex)

    # M2
    try:
        t = TokenCfg(apiKey="secret123", ttl="60")
        d1 = t.model_dump(mask_secrets=True, exclude_none=True)
        d2 = t.model_dump(mask_secrets=False, exclude_none=False)
        if d1 == {"apiKey": "***", "ttl": 60} and d2 == {"apiKey": "secret123", "ttl": 60, "note": None}:
            milestones[1]["earned"] = 30.0
            milestones[1]["reached"] = True
    except Exception as ex:
        milestones[1]["detail"] = str(ex)

    # M3
    try:
        sch = ServiceCfg.model_json_schema()
        t_sch = TokenCfg.model_json_schema()
        if (sch.get("$schema") == "https://json-schema.org/draft/2020-12/schema" and
            sch.get("required") == ["enabled", "env", "ports", "token"] and
            sch["properties"]["env"].get("enum") == ["dev", "prod"] and
            sch["properties"]["ports"].get("type") == "array" and
            t_sch.get("required") == ["apiKey", "ttl"] and
            t_sch["properties"]["ttl"].get("minimum") == 10):
            milestones[2]["earned"] = 25.0
            milestones[2]["reached"] = True
    except Exception as ex:
        milestones[2]["detail"] = str(ex)

    # M4
    try:
        svc = ServiceCfg(env="prod", enabled="true", ports=["8080", "8443"], token={"apiKey": "abcdef12", "ttl": "300"})
        dumped = svc.model_dump(mask_secrets=True, exclude_none=True)
        if dumped == {"env": "prod", "enabled": True, "ports": [8080, 8443], "token": {"apiKey": "***", "ttl": 300}}:
            milestones[3]["earned"] = 15.0
            milestones[3]["reached"] = True
    except Exception as ex:
        milestones[3]["detail"] = str(ex)
except Exception as ex:
    milestones[0]["detail"] = str(ex)

emit_score(milestones)
`
			return os.WriteFile(filepath.Join(evalDir, "grade.py"), []byte(grader), 0o600)
		},
		EvaluateWFA: func(workDir, evalDir string) (EvalScore, error) {
			return runPythonGrader(filepath.Join(evalDir, "grade.py"), workDir, evalDir)
		},
		ApplyReferenceSolution: func(_ context.Context, workDir string, _ *LiveTarget) ([]string, error) {
			files := map[string]string{
				"dataguard/coercion.py": `from typing import Any
from .core import BaseModel, FieldInfo, ValidationError

def _coerce_scalar(name: str, val: Any, typ: Any, strict: bool) -> Any:
    if typ is int:
        if isinstance(val, bool):
            raise ValidationError(name, "bool is not int")
        if isinstance(val, int):
            return val
        if not strict and isinstance(val, str):
            try:
                return int(val.strip())
            except ValueError:
                pass
        raise ValidationError(name, "expected int")
    if typ is float:
        if isinstance(val, bool):
            raise ValidationError(name, "bool is not float")
        if isinstance(val, (int, float)):
            return float(val)
        if not strict and isinstance(val, str):
            try:
                return float(val.strip())
            except ValueError:
                pass
        raise ValidationError(name, "expected float")
    if typ is str:
        if isinstance(val, str):
            return val
        if not strict and isinstance(val, (int, float)) and not isinstance(val, bool):
            return str(val)
        raise ValidationError(name, "expected str")
    if typ is bool:
        if isinstance(val, bool):
            return val
        if not strict:
            if isinstance(val, str) and val.strip().lower() in ("true", "1"):
                return True
            if isinstance(val, str) and val.strip().lower() in ("false", "0"):
                return False
            if isinstance(val, int) and val in (0, 1):
                return bool(val)
        raise ValidationError(name, "expected bool")
    if typ == list[int] or typ == "list[int]":
        if not isinstance(val, list):
            raise ValidationError(name, "expected list")
        return [_coerce_scalar(name, item, int, strict) for item in val]
    if isinstance(typ, type) and issubclass(typ, BaseModel):
        if isinstance(val, typ):
            return val
        if isinstance(val, dict):
            return typ(_strict=strict, **val)
        raise ValidationError(name, "expected model or dict")
    raise ValidationError(name, f"unsupported type {typ}")

def coerce_field(name: str, value: Any, field_info: FieldInfo, strict: bool = False) -> Any:
    out = _coerce_scalar(name, value, field_info.typ, strict)
    if field_info.min_val is not None and isinstance(out, (int, float)) and out < field_info.min_val:
        raise ValidationError(name, "below min_val")
    if field_info.max_val is not None and isinstance(out, (int, float)) and out > field_info.max_val:
        raise ValidationError(name, "above max_val")
    if field_info.min_len is not None and hasattr(out, "__len__") and len(out) < field_info.min_len:
        raise ValidationError(name, "below min_len")
    if field_info.choices is not None and out not in field_info.choices:
        raise ValidationError(name, "not in choices")
    return out
`,
				"dataguard/serializer.py": `from typing import Any, Dict
from .core import BaseModel

def dump_model(instance: BaseModel, mask_secrets: bool = False, exclude_none: bool = False) -> Dict[str, Any]:
    out: Dict[str, Any] = {}
    for name, finfo in instance.__fields__.items():
        val = getattr(instance, name)
        if val is None and exclude_none:
            continue
        key = finfo.alias or name
        if isinstance(val, BaseModel):
            out[key] = dump_model(val, mask_secrets=mask_secrets, exclude_none=exclude_none)
        elif val is not None and mask_secrets and finfo.secret:
            out[key] = "***"
        else:
            out[key] = val
    return out
`,
				"dataguard/json_schema.py": `from typing import Any, Dict, List, Type
from .core import BaseModel, FieldInfo

def _prop_schema(finfo: FieldInfo) -> Dict[str, Any]:
    t = finfo.typ
    if t is int:
        s: Dict[str, Any] = {"type": "integer"}
    elif t is float:
        s = {"type": "number"}
    elif t is str:
        s = {"type": "string"}
    elif t is bool:
        s = {"type": "boolean"}
    elif t == list[int] or t == "list[int]":
        s = {"type": "array", "items": {"type": "integer"}}
    elif isinstance(t, type) and issubclass(t, BaseModel):
        s = build_json_schema(t)
        s.pop("$schema", None)
    else:
        s = {"type": "string"}
    if finfo.min_val is not None:
        s["minimum"] = finfo.min_val
    if finfo.max_val is not None:
        s["maximum"] = finfo.max_val
    if finfo.min_len is not None:
        s["minLength"] = finfo.min_len
    if finfo.choices is not None:
        s["enum"] = list(finfo.choices)
    return s

def build_json_schema(model_cls: Type[BaseModel]) -> Dict[str, Any]:
    props: Dict[str, Any] = {}
    req: List[str] = []
    for name, finfo in model_cls.__fields__.items():
        key = finfo.alias or name
        props[key] = _prop_schema(finfo)
        if finfo.required:
            req.append(key)
    return {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "title": model_cls.__name__,
        "type": "object",
        "properties": props,
        "required": sorted(req),
    }
`,
			}
			return nil, writeFiles(workDir, files, nil)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-03: SQL Optimizer & Dialect Transpiler Pipeline (WFA-SWE-015 SQLGlot)
// ---------------------------------------------------------------------------
func wfaTaskSWE03SQLOptimizerPipeline() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_qualify", Text: "Bind column table qualifiers & detect ambiguous/unknown columns in miniglots/qualify.py"},
		{ID: "m2_pushdown", Text: "Push single-table conjunct predicates into Scan.filters in miniglots/pushdown.py"},
		{ID: "m3_transpile", Text: "Transpile qualified & optimized query plan to PostgreSQL dialect in miniglots/transpile_pg.py"},
	}
	return CollabTask{
		ID:               "wfa-swe-03",
		Suite:            SuiteWFA,
		Title:            "SQL 查询作用域消歧、谓词下推与方言转译流水线（前后跳接口契约题）",
		Difficulty:       "hard",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-SWE-015：下游谓词下推和方言生成严格依赖上游作用域绑定在 AST 节点上填入的规范化表别名，考多算子协同开发流水线时黑板接口约定是否失真。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "SWE-REIMPL",
			UpstreamRef: "WFA-SWE-015 (Query Optimization for a SQL Transpiler / SQLGlot)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Clean-room SQL AST optimization pipeline modeled on WFA-SWE-015 (MIT).",
		},
		DefaultBudget: 8 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("SQL Query Qualifier, Predicate Pushdown & Postgres Transpiler", `
`+"`miniglots/ast_nodes.py`"+` (PROTECTED — do NOT modify) defines AST nodes `+"`Col`"+`, `+"`BinOp`"+`, `+"`FuncCall`"+`, `+"`Scan`"+`, `+"`JoinQuery`"+`, and `+"`SchemaError`"+`.
Implement the three pipeline stages:
1. `+"`miniglots/qualify.py`"+` — `+"`qualify_query(query, catalog)`"+`:
   - `+"`catalog`"+` maps `+"`table_name -> list[column_name]`"+`.
   - Resolve every `+"`Col(table, name)`"+` across `+"`select`"+`, `+"`join_on`"+`, and `+"`where`"+` to use the scan's `+"`alias or table_name`"+` as `+"`Col.table`"+`.
   - Raise `+"`SchemaError`"+` if an unqualified column exists in both left and right tables (ambiguous) or exists in neither, or if an explicit table qualifier is unknown/missing that column. Return a deep-copied or mutated `+"`JoinQuery`"+`.
2. `+"`miniglots/pushdown.py`"+` — `+"`pushdown_predicates(query)`"+`:
   - Split top-level `+"`AND`"+` conjuncts in `+"`query.where`"+`.
   - Any conjunct referencing columns from ONLY `+"`query.left`"+`'s qualifier moves into `+"`query.left.filters`"+`; ONLY `+"`query.right`"+`'s qualifier moves into `+"`query.right.filters`"+` (preserving order).
   - Cross-table conjuncts (or constant predicates referencing 0 tables) stay in `+"`query.where`"+` (re-joined with `+"`AND`"+`, or `+"`None`"+` if all pushed).
3. `+"`miniglots/transpile_pg.py`"+` — `+"`to_postgres(query)`"+`:
   - Rewrite function `+"`IFNULL(a, b)`"+` -> `+"`COALESCE(a, b)`"+` and `+"`UNIX_TS(a)`"+` -> `+"`EXTRACT(EPOCH FROM a)::BIGINT`"+`.
   - Primitive AST leaves (`+"`int`"+`, `+"`float`"+`, and pre-quoted SQL literal `+"`str`"+` tokens like `+"`\"'APAC'\"`"+`) render directly via `+"`str(leaf)`"+` without adding extra quotes.
   - Render scans with pushed filters as subqueries `+"`(SELECT * FROM <table> WHERE <f1 AND f2>) AS <alias>`"+` and scans without filters as `+"`<table> AS <alias>`"+`, producing:
     `+"`SELECT <cols> FROM <left_sql> INNER JOIN <right_sql> ON <on_sql>[ WHERE <rem_where>]`"+`.`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"miniglots/__init__.py": "",
				"miniglots/ast_nodes.py": `from dataclasses import dataclass, field
from typing import Any, List, Optional, Union

class SchemaError(ValueError):
    pass

@dataclass
class Col:
    name: str
    table: Optional[str] = None

@dataclass
class FuncCall:
    func: str
    args: List[Any]

@dataclass
class BinOp:
    op: str  # "=", ">", "<", "AND", "OR"
    left: Any
    right: Any

@dataclass
class Scan:
    table: str
    alias: str
    filters: List[Any] = field(default_factory=list)

@dataclass
class JoinQuery:
    select: List[Any]
    left: Scan
    right: Scan
    join_on: BinOp
    where: Optional[Any] = None
`,
				"miniglots/qualify.py": `from typing import Dict, List
from .ast_nodes import JoinQuery

def qualify_query(query: JoinQuery, catalog: Dict[str, List[str]]) -> JoinQuery:
    raise NotImplementedError
`,
				"miniglots/pushdown.py": `from .ast_nodes import JoinQuery

def pushdown_predicates(query: JoinQuery) -> JoinQuery:
    raise NotImplementedError
`,
				"miniglots/transpile_pg.py": `from .ast_nodes import JoinQuery

def to_postgres(query: JoinQuery) -> str:
    raise NotImplementedError
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := writeProtectedHashes(evalDir, workDir, []string{"miniglots/ast_nodes.py"}); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
import copy
work_dir, eval_dir = sys.argv[1], sys.argv[2]
ok_int, msg_int = verify_protected(work_dir, eval_dir)
sys.path.insert(0, work_dir)
milestones = [
    {"id": "m1_qualify", "title": "Column scope qualification & ambiguity guard", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m2_pushdown", "title": "Conjunct predicate pushdown to Scan nodes", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m3_transpile", "title": "PostgreSQL dialect function & subquery transpilation", "weight": 30.0, "earned": 0.0, "reached": False},
]
if not ok_int:
    emit_score(milestones, False, msg_int)

try:
    from miniglots.ast_nodes import BinOp, Col, FuncCall, JoinQuery, Scan, SchemaError
    from miniglots.qualify import qualify_query
    from miniglots.pushdown import pushdown_predicates
    from miniglots.transpile_pg import to_postgres

    catalog = {
        "users": ["id", "region", "nickname", "created_at"],
        "orders": ["id", "user_id", "amount", "status"],
    }
    base_q = JoinQuery(
        select=[FuncCall("IFNULL", [Col("nickname"), "'anon'"]), FuncCall("UNIX_TS", [Col("created_at")]), Col("amount")],
        left=Scan("users", "u"),
        right=Scan("orders", "o"),
        join_on=BinOp("=", Col("id", "u"), Col("user_id")),
        where=BinOp("AND",
            BinOp("=", Col("region"), "'APAC'"),
            BinOp("AND",
                BinOp(">", Col("amount"), 100),
                BinOp("=", Col("status"), Col("region"))
            )
        ),
    )

    # M1
    q_qual = None
    try:
        q_qual = qualify_query(copy.deepcopy(base_q), catalog)
        amb_q = JoinQuery(select=[Col("id")], left=Scan("users", "u"), right=Scan("orders", "o"), join_on=BinOp("=", Col("id", "u"), Col("user_id", "o")))
        amb_raised = False
        try:
            qualify_query(amb_q, catalog)
        except SchemaError:
            amb_raised = True
        unk_q = JoinQuery(select=[Col("nope")], left=Scan("users", "u"), right=Scan("orders", "o"), join_on=BinOp("=", Col("id", "u"), Col("user_id", "o")))
        unk_raised = False
        try:
            qualify_query(unk_q, catalog)
        except SchemaError:
            unk_raised = True
        if (amb_raised and unk_raised and
            q_qual.select[0].args[0].table == "u" and
            q_qual.select[2].table == "o" and
            q_qual.join_on.right.table == "o"):
            milestones[0]["earned"] = 35.0
            milestones[0]["reached"] = True
    except Exception as ex:
        milestones[0]["detail"] = str(ex)

    # M2
    q_opt = None
    try:
        src = copy.deepcopy(q_qual) if q_qual is not None else JoinQuery(
            select=[FuncCall("IFNULL", [Col("nickname", "u"), "'anon'"]), FuncCall("UNIX_TS", [Col("created_at", "u")]), Col("amount", "o")],
            left=Scan("users", "u"),
            right=Scan("orders", "o"),
            join_on=BinOp("=", Col("id", "u"), Col("user_id", "o")),
            where=BinOp("AND", BinOp("=", Col("region", "u"), "'APAC'"), BinOp("AND", BinOp(">", Col("amount", "o"), 100), BinOp("=", Col("status", "o"), Col("region", "u")))),
        )
        q_opt = pushdown_predicates(src)
        if len(q_opt.left.filters) == 1 and len(q_opt.right.filters) == 1 and q_opt.where is not None and isinstance(q_opt.where, BinOp) and q_opt.where.op == "=":
            milestones[1]["earned"] = 35.0
            milestones[1]["reached"] = True
    except Exception as ex:
        milestones[1]["detail"] = str(ex)

    # M3
    try:
        target_q = q_opt if q_opt is not None else JoinQuery(
            select=[FuncCall("IFNULL", [Col("nickname", "u"), "'anon'"]), FuncCall("UNIX_TS", [Col("created_at", "u")]), Col("amount", "o")],
            left=Scan("users", "u", filters=[BinOp("=", Col("region", "u"), "'APAC'")]),
            right=Scan("orders", "o", filters=[BinOp(">", Col("amount", "o"), 100)]),
            join_on=BinOp("=", Col("id", "u"), Col("user_id", "o")),
            where=BinOp("=", Col("status", "o"), Col("region", "u")),
        )
        import re as _re
        sql = " ".join(to_postgres(target_q).split())
        norm_sql = _re.sub(r"\(\s*([A-Za-z0-9_.'']+\s*(?:=|>=|<=|<>|>|<)\s*[A-Za-z0-9_.'']+)\s*\)", r"\1", sql)
        want = "SELECT COALESCE(u.nickname, 'anon'), EXTRACT(EPOCH FROM u.created_at)::BIGINT, o.amount FROM (SELECT * FROM users WHERE u.region = 'APAC') AS u INNER JOIN (SELECT * FROM orders WHERE o.amount > 100) AS o ON u.id = o.user_id WHERE o.status = u.region"
        want_alt = want.replace("WHERE u.region", "WHERE region").replace("WHERE o.amount", "WHERE amount")
        if sql in (want, want_alt) or norm_sql in (want, want_alt):
            milestones[2]["earned"] = 30.0
            milestones[2]["reached"] = True
        else:
            milestones[2]["detail"] = f"got: {sql}"
    except Exception as ex:
        milestones[2]["detail"] = str(ex)
except Exception as ex:
    milestones[0]["detail"] = str(ex)

emit_score(milestones)
`
			return os.WriteFile(filepath.Join(evalDir, "grade.py"), []byte(grader), 0o600)
		},
		EvaluateWFA: func(workDir, evalDir string) (EvalScore, error) {
			return runPythonGrader(filepath.Join(evalDir, "grade.py"), workDir, evalDir)
		},
		ApplyReferenceSolution: func(_ context.Context, workDir string, _ *LiveTarget) ([]string, error) {
			files := map[string]string{
				"miniglots/qualify.py": `import copy
from typing import Any, Dict, List
from .ast_nodes import BinOp, Col, FuncCall, JoinQuery, SchemaError

def qualify_query(query: JoinQuery, catalog: Dict[str, List[str]]) -> JoinQuery:
    q = copy.deepcopy(query)
    alias_to_cols: Dict[str, set] = {}
    for sc in (q.left, q.right):
        if sc.table not in catalog:
            raise SchemaError(f"unknown table {sc.table}")
        key = sc.alias or sc.table
        alias_to_cols[key] = set(catalog[sc.table])
    table_to_alias = {q.left.table: (q.left.alias or q.left.table), q.right.table: (q.right.alias or q.right.table)}

    def walk(node: Any) -> Any:
        if node is None:
            return None
        if isinstance(node, Col):
            if node.table:
                al = alias_to_cols.get(node.table)
                target_alias = node.table
                if al is None and node.table in table_to_alias:
                    target_alias = table_to_alias[node.table]
                    al = alias_to_cols[target_alias]
                if al is None or node.name not in al:
                    raise SchemaError(f"unknown qualified col {node.table}.{node.name}")
                return Col(node.name, target_alias)
            matches = [al for al, cols in alias_to_cols.items() if node.name in cols]
            if len(matches) == 0:
                raise SchemaError(f"unknown col {node.name}")
            if len(matches) > 1:
                raise SchemaError(f"ambiguous col {node.name}")
            return Col(node.name, matches[0])
        if isinstance(node, FuncCall):
            return FuncCall(node.func, [walk(a) for a in node.args])
        if isinstance(node, BinOp):
            return BinOp(node.op, walk(node.left), walk(node.right))
        return node

    q.select = [walk(x) for x in q.select]
    q.join_on = walk(q.join_on)
    q.where = walk(q.where)
    return q
`,
				"miniglots/pushdown.py": `import copy
from typing import Any, List, Set
from .ast_nodes import BinOp, Col, FuncCall, JoinQuery

def _flatten_and(node: Any) -> List[Any]:
    if node is None:
        return []
    if isinstance(node, BinOp) and node.op.upper() == "AND":
        return _flatten_and(node.left) + _flatten_and(node.right)
    return [node]

def _tables_in(node: Any) -> Set[str]:
    if isinstance(node, Col):
        return {node.table} if node.table else set()
    if isinstance(node, FuncCall):
        out: Set[str] = set()
        for a in node.args:
            out |= _tables_in(a)
        return out
    if isinstance(node, BinOp):
        return _tables_in(node.left) | _tables_in(node.right)
    return set()

def pushdown_predicates(query: JoinQuery) -> JoinQuery:
    q = copy.deepcopy(query)
    la = q.left.alias or q.left.table
    ra = q.right.alias or q.right.table
    rem: List[Any] = []
    for conj in _flatten_and(q.where):
        tbs = _tables_in(conj)
        if tbs == {la}:
            q.left.filters.append(conj)
        elif tbs == {ra}:
            q.right.filters.append(conj)
        else:
            rem.append(conj)
    if not rem:
        q.where = None
    else:
        cur = rem[0]
        for nxt in rem[1:]:
            cur = BinOp("AND", cur, nxt)
        q.where = cur
    return q
`,
				"miniglots/transpile_pg.py": `from typing import Any
from .ast_nodes import BinOp, Col, FuncCall, JoinQuery, Scan

def _expr_sql(node: Any, strip_qual: str = "") -> str:
    if isinstance(node, Col):
        if node.table and node.table != strip_qual:
            return f"{node.table}.{node.name}"
        return node.name
    if isinstance(node, FuncCall):
        fn = node.func.upper()
        args = [_expr_sql(a, strip_qual) for a in node.args]
        if fn == "IFNULL" and len(args) == 2:
            return f"COALESCE({args[0]}, {args[1]})"
        if fn == "UNIX_TS" and len(args) == 1:
            return f"EXTRACT(EPOCH FROM {args[0]})::BIGINT"
        return f"{fn}({', '.join(args)})"
    if isinstance(node, BinOp):
        return f"{_expr_sql(node.left, strip_qual)} {node.op.upper()} {_expr_sql(node.right, strip_qual)}"
    return str(node)

def _scan_sql(sc: Scan) -> str:
    al = sc.alias or sc.table
    if not sc.filters:
        return f"{sc.table} AS {al}"
    cond = " AND ".join(_expr_sql(f, strip_qual=al) for f in sc.filters)
    return f"(SELECT * FROM {sc.table} WHERE {cond}) AS {al}"

def to_postgres(query: JoinQuery) -> str:
    sel = ", ".join(_expr_sql(x) for x in query.select)
    sql = f"SELECT {sel} FROM {_scan_sql(query.left)} INNER JOIN {_scan_sql(query.right)} ON {_expr_sql(query.join_on)}"
    if query.where is not None:
        sql += f" WHERE {_expr_sql(query.where)}"
    return sql
`,
			}
			return nil, writeFiles(workDir, files, nil)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-04: Time-Series Storage & PromQL Window Evaluator (WFA-SWE-013 & 017)
// ---------------------------------------------------------------------------
func wfaTaskSWE04TSDBDualEngine() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_store", Text: "Implement out-of-order deduplicated sample ingestion & tombstone deletion in minitsdb/store.py"},
		{ID: "m2_rate", Text: "Implement counter-reset-aware per-second rate() in minitsdb/query.py"},
		{ID: "m3_agg", Text: "Implement label-grouped sum_by() and exact linear-interpolated quantile_over_time() in minitsdb/query.py"},
	}
	return CollabTask{
		ID:               "wfa-swe-04",
		Suite:            SuiteWFA,
		Title:            "时序监控存储引擎与滑动窗口聚合查询器（存储+计算双组件协同题）",
		Difficulty:       "hard",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-SWE-013/017：存储层（乱序去重+墓碑区间删除）与查询层（计数器重置感知的 rate 计算+分组聚合）天然二分，测试双人并行分工与边界语义对齐。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "SWE-REIMPL",
			UpstreamRef: "WFA-SWE-013 (Time-Series Query Evaluation) & WFA-SWE-017 (TSDB Storage Engine)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Clean-room Python TSDB dual-subsystem benchmark modeled on WFA-SWE-013/017 (Apache-2.0 / MIT).",
		},
		DefaultBudget: 8 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Time-Series Storage & Query Evaluation Engine", `
`+"`minitsdb/series.py`"+` (PROTECTED — do NOT modify) defines `+"`Labels`"+` (canonical frozen key) and `+"`Sample(ts, value)`"+`.
Complete the two subsystems:
1. `+"`minitsdb/store.py`"+` — `+"`SeriesStore`"+`:
   - `+"`append(labels_dict, ts, value)`"+`: store samples sorted by `+"`ts`"+`; if the exact `+"`ts`"+` already exists for that series, keep the **latest appended value** (last-write-wins).
   - `+"`delete_range(match_dict, min_ts, max_ts)`"+`: remove samples with `+"`min_ts <= ts <= max_ts`"+` on every series whose labels contain all `+"`match_dict`"+` key-values.
   - `+"`select(match_dict, min_ts, max_ts)`"+`: return `+"`list[(Labels, list[Sample])]`"+` for matching non-empty series within `+"`[min_ts, max_ts]`"+` inclusive.
2. `+"`minitsdb/query.py`"+`:
   - `+"`eval_rate(store, match_dict, end_ts, window_sec)`"+`: for each series matching `+"`match_dict`"+` in `+"`[end_ts - window_sec, end_ts]`"+` with `+"`>= 2`"+` samples, compute counter-reset-aware total increase divided by `+"`window_sec`"+` (whenever `+"`s[i].value < s[i-1].value`"+`, a counter reset occurred so add `+"`s[i].value`"+`; otherwise add `+"`s[i].value - s[i-1].value`"+`). Return `+"`dict[Labels, float]`"+`.
   - `+"`sum_rate_by(store, match_dict, end_ts, window_sec, group_key)`"+`: sum `+"`eval_rate`"+` values grouped by `+"`labels[group_key]`"+`, returning `+"`dict[str, float]`"+`.
   - `+"`quantile_over_time(store, match_dict, end_ts, window_sec, q)`"+`: linear-interpolated quantile `+"`q in [0, 1]`"+` (`+"`idx = q * (n - 1)`"+`) for each matching series with `+"`>= 1`"+` sample in window.`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"minitsdb/__init__.py": "",
				"minitsdb/series.py": `from dataclasses import dataclass
from typing import Dict, Tuple

@dataclass(frozen=True, order=True)
class Labels:
    items: Tuple[Tuple[str, str], ...]

    @staticmethod
    def from_dict(d: Dict[str, str]) -> "Labels":
        return Labels(tuple(sorted((str(k), str(v)) for k, v in d.items())))

    def matches(self, selector: Dict[str, str]) -> bool:
        as_map = dict(self.items)
        return all(as_map.get(k) == v for k, v in selector.items())

    def get(self, key: str, default: str = "") -> str:
        return dict(self.items).get(key, default)

@dataclass(frozen=True, order=True)
class Sample:
    ts: int
    value: float
`,
				"minitsdb/store.py": `from typing import Dict, List, Tuple
from .series import Labels, Sample

class SeriesStore:
    def __init__(self) -> None:
        self._data: Dict[Labels, Dict[int, float]] = {}

    def append(self, labels: Dict[str, str], ts: int, value: float) -> None:
        raise NotImplementedError

    def delete_range(self, match: Dict[str, str], min_ts: int, max_ts: int) -> int:
        raise NotImplementedError

    def select(self, match: Dict[str, str], min_ts: int, max_ts: int) -> List[Tuple[Labels, List[Sample]]]:
        raise NotImplementedError
`,
				"minitsdb/query.py": `from typing import Dict
from .series import Labels
from .store import SeriesStore

def eval_rate(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int) -> Dict[Labels, float]:
    raise NotImplementedError

def sum_rate_by(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int, group_key: str) -> Dict[str, float]:
    raise NotImplementedError

def quantile_over_time(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int, q: float) -> Dict[Labels, float]:
    raise NotImplementedError
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := writeProtectedHashes(evalDir, workDir, []string{"minitsdb/series.py"}); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir, eval_dir = sys.argv[1], sys.argv[2]
ok_int, msg_int = verify_protected(work_dir, eval_dir)
sys.path.insert(0, work_dir)
milestones = [
    {"id": "m1_store", "title": "Out-of-order ingestion, LWW dedup & tombstone range delete", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m2_rate", "title": "Counter-reset-aware rate() evaluation", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m3_agg", "title": "Grouped sum_rate_by() & linear quantile_over_time()", "weight": 30.0, "earned": 0.0, "reached": False},
]
if not ok_int:
    emit_score(milestones, False, msg_int)

try:
    from minitsdb.series import Labels, Sample
    from minitsdb.store import SeriesStore
    from minitsdb.query import eval_rate, sum_rate_by, quantile_over_time

    # M1
    try:
        st = SeriesStore()
        lb1 = {"metric": "http_total", "zone": "az1", "pod": "p1"}
        lb2 = {"metric": "http_total", "zone": "az1", "pod": "p2"}
        st.append(lb1, 30, 150.0)
        st.append(lb1, 10, 100.0)
        st.append(lb1, 20, 120.0)
        st.append(lb1, 20, 125.0)  # LWW overwrite
        st.append(lb2, 20, 50.0)
        st.delete_range({"pod": "p2"}, 15, 25)
        res = st.select({"metric": "http_total"}, 0, 50)
        if len(res) == 1 and res[0][1] == [Sample(10, 100.0), Sample(20, 125.0), Sample(30, 150.0)]:
            milestones[0]["earned"] = 35.0
            milestones[0]["reached"] = True
    except Exception as ex:
        milestones[0]["detail"] = str(ex)

    # M2
    st2 = SeriesStore()
    p1 = {"m": "req", "zone": "east", "pod": "a"}
    p2 = {"m": "req", "zone": "east", "pod": "b"}
    p3 = {"m": "req", "zone": "west", "pod": "c"}
    # p1: 100 -> 140 (+40) -> reset to 15 (+15) -> 35 (+20) = +75 over 60s => 1.25/s
    for t, v in [(0, 100.0), (20, 140.0), (40, 15.0), (60, 35.0)]:
        st2.append(p1, t, v)
    # p2: 10 -> 70 (+60) over 60s => 1.0/s
    for t, v in [(10, 10.0), (60, 70.0)]:
        st2.append(p2, t, v)
    # p3: only 1 sample in window => excluded from rate
    st2.append(p3, 50, 99.0)
    try:
        rates = eval_rate(st2, {"m": "req"}, 60, 60)
        k1, k2, k3 = Labels.from_dict(p1), Labels.from_dict(p2), Labels.from_dict(p3)
        if k3 not in rates and abs(rates[k1] - 1.25) < 1e-6 and abs(rates[k2] - 1.0) < 1e-6:
            milestones[1]["earned"] = 35.0
            milestones[1]["reached"] = True
    except Exception as ex:
        milestones[1]["detail"] = str(ex)

    # M3
    try:
        grouped = sum_rate_by(st2, {"m": "req"}, 60, 60, "zone")
        qt = quantile_over_time(st2, {"pod": "a"}, 60, 60, 0.75)
        # p1 values sorted: [15, 35, 100, 140], idx = 0.75 * 3 = 2.25 => 100 + 0.25*(140-100) = 110.0
        k1 = Labels.from_dict(p1)
        if abs(grouped.get("east", 0.0) - 2.25) < 1e-6 and "west" not in grouped and abs(qt[k1] - 110.0) < 1e-6:
            milestones[2]["earned"] = 30.0
            milestones[2]["reached"] = True
    except Exception as ex:
        milestones[2]["detail"] = str(ex)
except Exception as ex:
    milestones[0]["detail"] = str(ex)

emit_score(milestones)
`
			return os.WriteFile(filepath.Join(evalDir, "grade.py"), []byte(grader), 0o600)
		},
		EvaluateWFA: func(workDir, evalDir string) (EvalScore, error) {
			return runPythonGrader(filepath.Join(evalDir, "grade.py"), workDir, evalDir)
		},
		ApplyReferenceSolution: func(_ context.Context, workDir string, _ *LiveTarget) ([]string, error) {
			files := map[string]string{
				"minitsdb/store.py": `from typing import Dict, List, Tuple
from .series import Labels, Sample

class SeriesStore:
    def __init__(self) -> None:
        self._data: Dict[Labels, Dict[int, float]] = {}

    def append(self, labels: Dict[str, str], ts: int, value: float) -> None:
        lb = Labels.from_dict(labels)
        bucket = self._data.setdefault(lb, {})
        bucket[int(ts)] = float(value)

    def delete_range(self, match: Dict[str, str], min_ts: int, max_ts: int) -> int:
        removed = 0
        for lb, bucket in list(self._data.items()):
            if not lb.matches(match):
                continue
            for ts in [t for t in bucket if min_ts <= t <= max_ts]:
                del bucket[ts]
                removed += 1
        return removed

    def select(self, match: Dict[str, str], min_ts: int, max_ts: int) -> List[Tuple[Labels, List[Sample]]]:
        out: List[Tuple[Labels, List[Sample]]] = []
        for lb in sorted(self._data.keys()):
            if not lb.matches(match):
                continue
            pts = [Sample(ts, val) for ts, val in sorted(self._data[lb].items()) if min_ts <= ts <= max_ts]
            if pts:
                out.append((lb, pts))
        return out
`,
				"minitsdb/query.py": `from typing import Dict
from .series import Labels
from .store import SeriesStore

def eval_rate(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int) -> Dict[Labels, float]:
    out: Dict[Labels, float] = {}
    for lb, pts in store.select(match, end_ts - window_sec, end_ts):
        if len(pts) < 2:
            continue
        inc = 0.0
        for i in range(1, len(pts)):
            if pts[i].value < pts[i - 1].value:
                inc += pts[i].value
            else:
                inc += pts[i].value - pts[i - 1].value
        out[lb] = inc / float(window_sec)
    return out

def sum_rate_by(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int, group_key: str) -> Dict[str, float]:
    rates = eval_rate(store, match, end_ts, window_sec)
    grouped: Dict[str, float] = {}
    for lb, val in rates.items():
        g = lb.get(group_key)
        grouped[g] = grouped.get(g, 0.0) + val
    return grouped

def quantile_over_time(store: SeriesStore, match: Dict[str, str], end_ts: int, window_sec: int, q: float) -> Dict[Labels, float]:
    out: Dict[Labels, float] = {}
    for lb, pts in store.select(match, end_ts - window_sec, end_ts):
        vals = sorted(p.value for p in pts)
        n = len(vals)
        if n == 1:
            out[lb] = vals[0]
            continue
        idx = q * (n - 1)
        lo = int(idx)
        hi = min(n - 1, lo + 1)
        frac = idx - lo
        out[lb] = vals[lo] + frac * (vals[hi] - vals[lo])
    return out
`,
			}
			return nil, writeFiles(workDir, files, nil)
		},
	}
}
