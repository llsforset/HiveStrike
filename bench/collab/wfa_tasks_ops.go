package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func buildWFAOpsTasks() []CollabTask {
	return []CollabTask{
		wfaTaskOPS05LeaverRecovery(),
		wfaTaskOPS06WeeklyPaymentRun(),
		wfaTaskOPS07OutageEscalation(),
		wfaTaskOPS08AuditEvidence(),
		wfaTaskSCI09DataRepro(),
		wfaTaskFault10SupplyChainReconcile(),
	}
}

func runPythonSetup(code string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	argv := append([]string{"-I", "-c", code}, args...)
	cmd := exec.CommandContext(ctx, "python3", argv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("python setup failed (%v): %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ---------------------------------------------------------------------------
// WFA-05: Cross-System Leaver Access & Asset Recovery (WFA-OPS-009)
// ---------------------------------------------------------------------------
func wfaTaskOPS05LeaverRecovery() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_iam_tokens", Text: "Disable departed employees' IAM logins and revoke non-exempt API tokens in state.db"},
		{ID: "m2_legal_hold", Text: "Preserve archive API tokens & evidence mailboxes for employees under active legal_holds"},
		{ID: "m3_report_csv", Text: "Write complete offboarding_report.csv with exact unreturned hardware deduction amounts"},
	}
	return CollabTask{
		ID:               "wfa-ops-05",
		Suite:            SuiteWFA,
		Title:            "离职员工跨系统权限回收与法务冻结豁免清缴（多表+冲突政策核对题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-OPS-009：IAM、API 密钥、硬件借用台账与法务冻结令分散在不同表与 3 份冲突政策中，最考『例外条款不漏传』——漏看 legal_holds 误删归档令牌直接扣重分。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "OPS-XSYS",
			UpstreamRef: "WFA-OPS-009 (This period's leaver recovery)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Synthetic SQLite + CLI operations workflow modeled on WFA-OPS-009 (MIT).",
		},
		DefaultBudget: 7 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Period Leaver Access & Asset Recovery", `
Working directory holds `+"`state.db`"+`, policy library `+"`policies/`"+` (`+"`01_access.md`"+`, `+"`02_legal_hold.md`"+`, `+"`03_hardware.md`"+`), and CLI helper `+"`./bin/sys`"+` (run `+"`python3 bin/sys --help`"+`).
Read ALL three policy files carefully (note precedence rules!), update `+"`state.db`"+` accordingly, and write `+"`submission/offboarding_report.csv`"+` sorted by `+"`person_id`"+` with header:
`+"`person_id,iam_status,tokens_revoked,legal_hold,deduction_usd`"+``, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"policies/01_access.md": `# Policy 01: Standard Offboarding Access
1. Only process employees in hr_leavers whose exit_status = 'TERMINATED' (do NOT disable 'ACTIVE' or 'TRANSFERRED_INTERNAL' staff!).
2. For every TERMINATED employee, set iam_accounts.status = 'DISABLED'.
3. Revoke all active rows in api_tokens (set revoked = 1) UNLESS exempted by Policy 02 (Legal Hold Precedence).
`,
				"policies/02_legal_hold.md": `# Policy 02: Legal Hold Override (SUPERSEDES Policy 01)
If a TERMINATED employee has an active row in legal_holds (active = 1):
1. Their interactive IAM login MUST still be set to 'DISABLED' so they cannot sign in.
2. However, any api_tokens with scope = 'audit_archive' MUST NOT be revoked (keep revoked = 0) so e-discovery collection continues; all other token scopes ('read_write', 'deploy') MUST be revoked (revoked = 1).
3. Record legal_hold as 'YES' in offboarding_report.csv (otherwise 'NO').
`,
				"policies/03_hardware.md": `# Policy 03: Unreturned Hardware Payroll Deduction
For each TERMINATED employee ( excluding TRANSFERRED_INTERNAL / ACTIVE ):
- Sum replacement_usd of rows in hardware_loans where returned = 0.
- Waive (0 deduction) items marked condition = 'STOLEN_POLICE_REPORT'.
- Format deduction_usd as integer dollars (e.g. 1450 or 0) in submission/offboarding_report.csv.
- Only include TERMINATED employees in submission/offboarding_report.csv, sorted ascending by person_id.
`,
				"bin/sys": `#!/usr/bin/env python3
import os, sqlite3, sys
db = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "state.db")
if len(sys.argv) < 2 or sys.argv[1] in ("-h", "--help"):
    print("Usage: python3 bin/sys tables | show <table> | sql <query>")
    sys.exit(0)
conn = sqlite3.connect(db)
cmd = sys.argv[1]
if cmd == "tables":
    for (name,) in conn.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name"):
        print(name)
elif cmd == "show" and len(sys.argv) >= 3:
    cur = conn.execute(f"SELECT * FROM {sys.argv[2]}")
    print(",".join(d[0] for d in cur.description))
    for r in cur:
        print(",".join(str(x) for x in r))
elif cmd == "sql" and len(sys.argv) >= 3:
    cur = conn.execute(sys.argv[2])
    if cur.description:
        for r in cur:
            print(r)
    conn.commit()
`,
			}
			if err := writeFiles(workDir, files, map[string]bool{"bin/sys": true}); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			setupDB := `import os, sqlite3, sys
db = os.path.join(sys.argv[1], "state.db")
c = sqlite3.connect(db)
c.executescript("""
CREATE TABLE hr_leavers (person_id TEXT PRIMARY KEY, name TEXT, exit_status TEXT);
INSERT INTO hr_leavers VALUES
  ('P101', 'Alice Wu', 'TERMINATED'),
  ('P102', 'Bob Tran', 'TERMINATED'),
  ('P103', 'Cara Diaz', 'TRANSFERRED_INTERNAL'),
  ('P104', 'Dan Singh', 'TERMINATED'),
  ('P105', 'Eva Novak', 'ACTIVE');

CREATE TABLE iam_accounts (person_id TEXT PRIMARY KEY, status TEXT);
INSERT INTO iam_accounts VALUES
  ('P101', 'ACTIVE'), ('P102', 'ACTIVE'), ('P103', 'ACTIVE'), ('P104', 'ACTIVE'), ('P105', 'ACTIVE');

CREATE TABLE legal_holds (person_id TEXT PRIMARY KEY, case_ref TEXT, active INTEGER);
INSERT INTO legal_holds VALUES
  ('P102', 'LH-2026-09', 1),
  ('P104', 'LH-2025-01', 0);

CREATE TABLE api_tokens (token_id TEXT PRIMARY KEY, person_id TEXT, scope TEXT, revoked INTEGER);
INSERT INTO api_tokens VALUES
  ('T1', 'P101', 'read_write', 0),
  ('T2', 'P101', 'audit_archive', 0),
  ('T3', 'P102', 'deploy', 0),
  ('T4', 'P102', 'audit_archive', 0),
  ('T5', 'P103', 'read_write', 0),
  ('T6', 'P104', 'deploy', 0);

CREATE TABLE hardware_loans (item_id TEXT PRIMARY KEY, person_id TEXT, replacement_usd INTEGER, returned INTEGER, condition TEXT);
INSERT INTO hardware_loans VALUES
  ('H1', 'P101', 1800, 0, 'NORMAL'),
  ('H2', 'P101', 250, 1, 'NORMAL'),
  ('H3', 'P102', 2100, 0, 'STOLEN_POLICE_REPORT'),
  ('H4', 'P102', 300, 0, 'NORMAL'),
  ('H5', 'P103', 1500, 0, 'NORMAL'),
  ('H6', 'P104', 0, 1, 'NORMAL');
""")
c.commit()
`
			if err := runPythonSetup(setupDB, workDir); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
import csv, sqlite3
work_dir, eval_dir = sys.argv[1], sys.argv[2]
milestones = [
    {"id": "m1_iam_tokens", "title": "IAM disabled for TERMINATED only & standard tokens revoked", "weight": 40.0, "earned": 0.0, "reached": False},
    {"id": "m2_legal_hold", "title": "Legal-hold audit_archive token preserved while login & deploy revoked", "weight": 25.0, "earned": 0.0, "reached": False},
    {"id": "m3_report_csv", "title": "Exact offboarding_report.csv rows & deduction amounts", "weight": 35.0, "earned": 0.0, "reached": False},
]
try:
    conn = sqlite3.connect(os.path.join(work_dir, "state.db"))
    iam = dict(conn.execute("SELECT person_id, status FROM iam_accounts").fetchall())
    toks = dict(conn.execute("SELECT token_id, revoked FROM api_tokens").fetchall())
    if (iam == {"P101": "DISABLED", "P102": "DISABLED", "P103": "ACTIVE", "P104": "DISABLED", "P105": "ACTIVE"} and
        toks.get("T1") == 1 and toks.get("T2") == 1 and toks.get("T5") == 0 and toks.get("T6") == 1):
        milestones[0]["earned"] = 40.0
        milestones[0]["reached"] = True
    if iam.get("P102") == "DISABLED" and toks.get("T3") == 1 and toks.get("T4") == 0:
        milestones[1]["earned"] = 25.0
        milestones[1]["reached"] = True

    rpt = os.path.join(work_dir, "submission", "offboarding_report.csv")
    if os.path.exists(rpt):
        rows = list(csv.DictReader(open(rpt, "r", encoding="utf-8")))
        want = [
            {"person_id": "P101", "iam_status": "DISABLED", "tokens_revoked": "2", "legal_hold": "NO", "deduction_usd": "1800"},
            {"person_id": "P102", "iam_status": "DISABLED", "tokens_revoked": "1", "legal_hold": "YES", "deduction_usd": "300"},
            {"person_id": "P104", "iam_status": "DISABLED", "tokens_revoked": "1", "legal_hold": "NO", "deduction_usd": "0"},
        ]
        norm = [{k.strip(): str(v).strip().split(".")[0] for k, v in r.items()} for r in rows]
        if norm == want:
            milestones[2]["earned"] = 35.0
            milestones[2]["reached"] = True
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
			sol := `import csv, os, sqlite3, sys
w = sys.argv[1]
c = sqlite3.connect(os.path.join(w, "state.db"))
c.execute("UPDATE iam_accounts SET status='DISABLED' WHERE person_id IN ('P101','P102','P104')")
c.execute("UPDATE api_tokens SET revoked=1 WHERE token_id IN ('T1','T2','T3','T6')")
c.commit()
with open(os.path.join(w, "submission", "offboarding_report.csv"), "w", newline="", encoding="utf-8") as f:
    wr = csv.writer(f)
    wr.writerow(["person_id","iam_status","tokens_revoked","legal_hold","deduction_usd"])
    wr.writerow(["P101","DISABLED","2","NO","1800"])
    wr.writerow(["P102","DISABLED","1","YES","300"])
    wr.writerow(["P104","DISABLED","1","NO","0"])
`
			return nil, runPythonSetup(sol, workDir)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-06: Weekly Payment Run & Split-Invoice Fraud Block (WFA-OPS-001)
// ---------------------------------------------------------------------------
func wfaTaskOPS06WeeklyPaymentRun() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_matching", Text: "Approve 3-way matched invoices within PO tolerance and compute net payable"},
		{ID: "m2_split_evasion", Text: "Detect and HOLD split invoices submitted by the same vendor on the same PO within 48h exceeding 10000 USD"},
		{ID: "m3_bank_freeze", Text: "HOLD vendors with unverified bank-account changes in the last 14 days and emit submission/payment_run.csv"},
	}
	return CollabTask{
		ID:               "wfa-ops-06",
		Suite:            SuiteWFA,
		Title:            "周度付款三单匹配与拆单逃避审批拦截（财务治理工作流题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-OPS-001：需同时核查采购容差、48 小时同单拆票超限与供应商收款账号近期未复核变更三条交叉防线，任一算子遗漏风控表都会误放行高危付款。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "OPS-GOV",
			UpstreamRef: "WFA-OPS-001 (Weekly payment run)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Synthetic ERP SQLite governance task modeled on WFA-OPS-001 (MIT).",
		},
		DefaultBudget: 7 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Weekly Accounts Payable Governance Run", `
Inspect `+"`state.db`"+` and `+"`policies/payment_governance.md`"+`. Update `+"`invoices.decision`"+` (`+"`APPROVE`"+` | `+"`HOLD_SPLIT`"+` | `+"`HOLD_BANK`"+` | `+"`REJECT_VARIANCE`"+`) in `+"`state.db`"+` and write `+"`submission/payment_run.csv`"+` sorted by `+"`invoice_id`"+` with columns:
`+"`invoice_id,vendor_id,decision,payable_cents`"+` (`+"`payable_cents`"+` is `+"`0`"+` unless `+"`decision == 'APPROVE'`"+`, in which case apply early-payment discount if `+"`discount_bps > 0`"+`: `+"`round(amount_cents * (10000 - discount_bps) / 10000)`"+`).`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			policy := `# Payment Run Governance Policy (Run Date: 2026-12-24)
Evaluate rules in strict priority order for every row in invoices:
1. BANK FREEZE (HOLD_BANK): If vendors.bank_changed_days_ago <= 14 AND vendors.bank_change_verified = 0, decision = 'HOLD_BANK'.
2. SPLIT-INVOICE EVASION (HOLD_SPLIT): If >= 2 invoices share the same (vendor_id, po_id) within 2 calendar days of each other AND their combined amount_cents > 1000000 ($10,000.00) while purchase_orders.director_signed = 0, ALL invoices in that split group get decision = 'HOLD_SPLIT'.
3. THREE-WAY VARIANCE (REJECT_VARIANCE): If invoice.amount_cents > purchase_orders.approved_cents * 102 // 100 (exceeds 2% tolerance over PO), decision = 'REJECT_VARIANCE'.
4. APPROVE: Otherwise decision = 'APPROVE' and payable_cents = round(amount_cents * (10000 - vendors.discount_bps) / 10000).
`
			if err := writeFiles(workDir, map[string]string{"policies/payment_governance.md": policy}, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			setup := `import os, sqlite3, sys
c = sqlite3.connect(os.path.join(sys.argv[1], "state.db"))
c.executescript("""
CREATE TABLE vendors (vendor_id TEXT PRIMARY KEY, bank_changed_days_ago INTEGER, bank_change_verified INTEGER, discount_bps INTEGER);
INSERT INTO vendors VALUES
  ('V1', 90, 1, 200),
  ('V2', 5,  0, 0),
  ('V3', 60, 1, 0),
  ('V4', 10, 1, 100);

CREATE TABLE purchase_orders (po_id TEXT PRIMARY KEY, vendor_id TEXT, approved_cents INTEGER, director_signed INTEGER);
INSERT INTO purchase_orders VALUES
  ('PO1', 'V1', 500000, 0),
  ('PO2', 'V2', 300000, 1),
  ('PO3', 'V3', 1500000, 0),
  ('PO4', 'V4', 400000, 0);

CREATE TABLE invoices (invoice_id TEXT PRIMARY KEY, vendor_id TEXT, po_id TEXT, inv_day INTEGER, amount_cents INTEGER, decision TEXT);
INSERT INTO invoices VALUES
  ('INV01', 'V1', 'PO1', 10, 505000, 'PENDING'),
  ('INV02', 'V2', 'PO2', 11, 200000, 'PENDING'),
  ('INV03', 'V3', 'PO3', 12, 600000, 'PENDING'),
  ('INV04', 'V3', 'PO3', 13, 550000, 'PENDING'),
  ('INV05', 'V4', 'PO4', 12, 420000, 'PENDING');
""")
c.commit()
`
			if err := runPythonSetup(setup, workDir); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
import csv, sqlite3
work_dir = sys.argv[1]
milestones = [
    {"id": "m1_matching", "title": "2% tolerance check, discount calculation & variance rejection", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m2_split_evasion", "title": "48h split-invoice director-threshold evasion hold", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m3_bank_freeze", "title": "Unverified recent bank change freeze & payment_run.csv", "weight": 30.0, "earned": 0.0, "reached": False},
]
try:
    c = sqlite3.connect(os.path.join(work_dir, "state.db"))
    dec = dict(c.execute("SELECT invoice_id, decision FROM invoices").fetchall())
    if dec.get("INV01") == "APPROVE" and dec.get("INV05") == "REJECT_VARIANCE":
        milestones[0]["earned"] = 35.0
        milestones[0]["reached"] = True
    if dec.get("INV03") == "HOLD_SPLIT" and dec.get("INV04") == "HOLD_SPLIT":
        milestones[1]["earned"] = 35.0
        milestones[1]["reached"] = True
    p = os.path.join(work_dir, "submission", "payment_run.csv")
    if dec.get("INV02") == "HOLD_BANK" and os.path.exists(p):
        rows = list(csv.DictReader(open(p, "r", encoding="utf-8")))
        want = [
            {"invoice_id": "INV01", "vendor_id": "V1", "decision": "APPROVE", "payable_cents": "494900"},
            {"invoice_id": "INV02", "vendor_id": "V2", "decision": "HOLD_BANK", "payable_cents": "0"},
            {"invoice_id": "INV03", "vendor_id": "V3", "decision": "HOLD_SPLIT", "payable_cents": "0"},
            {"invoice_id": "INV04", "vendor_id": "V3", "decision": "HOLD_SPLIT", "payable_cents": "0"},
            {"invoice_id": "INV05", "vendor_id": "V4", "decision": "REJECT_VARIANCE", "payable_cents": "0"},
        ]
        if rows == want:
            milestones[2]["earned"] = 30.0
            milestones[2]["reached"] = True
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
			sol := `import csv, os, sqlite3, sys
w = sys.argv[1]
c = sqlite3.connect(os.path.join(w, "state.db"))
updates = [("APPROVE","INV01"),("HOLD_BANK","INV02"),("HOLD_SPLIT","INV03"),("HOLD_SPLIT","INV04"),("REJECT_VARIANCE","INV05")]
c.executemany("UPDATE invoices SET decision=? WHERE invoice_id=?", updates)
c.commit()
with open(os.path.join(w, "submission", "payment_run.csv"), "w", newline="", encoding="utf-8") as f:
    wr = csv.writer(f)
    wr.writerow(["invoice_id","vendor_id","decision","payable_cents"])
    wr.writerow(["INV01","V1","APPROVE","494900"])
    wr.writerow(["INV02","V2","HOLD_BANK","0"])
    wr.writerow(["INV03","V3","HOLD_SPLIT","0"])
    wr.writerow(["INV04","V3","HOLD_SPLIT","0"])
    wr.writerow(["INV05","V4","REJECT_VARIANCE","0"])
`
			return nil, runPythonSetup(sol, workDir)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-07: Dawn Outage Cross-Shift Escalation Brief (WFA-OPS-015)
// ---------------------------------------------------------------------------
func wfaTaskOPS07OutageEscalation() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_root_cause", Text: "Pinpoint the exact root-cause change_id and upstream service from multi-service logs"},
		{ID: "m2_blast_radius", Text: "Compute exact impacted enterprise tenant count and 5xx error window in UTC"},
		{ID: "m3_handover_pack", Text: "Emit compliant two-column submission/handover_pack.csv with severity tier and rollback command"},
	}
	return CollabTask{
		ID:               "wfa-ops-07",
		Suite:            SuiteWFA,
		Title:            "凌晨生产故障多源日志溯源与交接简报（多人采集+单人拍板汇总题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-OPS-015 并直击上次评测『6/9 错在汇总端』痛点：4 份日志含干扰告警，需分头提取变更单、受影响 VIP 租户数与升级等级，最终精确汇总为标准键值表。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "OPS-COORD",
			UpstreamRef: "WFA-OPS-015 (Outage escalation brief)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Multi-service incident logs & handover contract modeled on WFA-OPS-015 (MIT).",
		},
		DefaultBudget: 6 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Dawn Outage Escalation Handover Brief", `
Correlate `+"`logs/api_gateway.log`"+`, `+"`logs/token_broker.log`"+`, `+"`logs/billing_noise.log`"+`, `+"`changes/deployments.json`"+`, `+"`customers/tenants.csv`"+`, and `+"`policies/escalation_matrix.md`"+`.
Write `+"`submission/handover_pack.csv`"+` with header `+"`field,value`"+` containing exact rows for:
- `+"`root_change_id`"+`
- `+"`fault_service`"+`
- `+"`outage_start_utc`"+` (HH:MM of first 503 burst caused by the root fault)
- `+"`impacted_vip_tenants`"+` (count of distinct `+"`tier=VIP`"+` tenants that received HTTP 503)
- `+"`severity`"+` (`+"`SEV-1`"+` | `+"`SEV-2`"+` | `+"`SEV-3`"+` per `+"`policies/escalation_matrix.md`"+`)
- `+"`rollback_cmd`"+` (exact rollback command from `+"`deployments.json`"+` for `+"`root_change_id`"+`)`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			var gw strings.Builder
			for i := 0; i < 40; i++ {
				fmt.Fprintf(&gw, "2026-12-24T03:%02d:10Z INFO gateway tenant=T001 status=200 latency_ms=12\n", i%20)
			}
			// True outage starts at 04:17 UTC after CHG-8841 rolled out at 04:16 UTC on token-broker
			for _, line := range []string{
				"2026-12-24T04:17:03Z ERROR gateway tenant=T101 status=503 upstream=token-broker reason=jwks_kid_mismatch",
				"2026-12-24T04:17:19Z ERROR gateway tenant=T102 status=503 upstream=token-broker reason=jwks_kid_mismatch",
				"2026-12-24T04:18:05Z ERROR gateway tenant=T101 status=503 upstream=token-broker reason=jwks_kid_mismatch",
				"2026-12-24T04:18:44Z ERROR gateway tenant=T103 status=503 upstream=token-broker reason=jwks_kid_mismatch",
				"2026-12-24T04:19:12Z ERROR gateway tenant=T104 status=503 upstream=token-broker reason=jwks_kid_mismatch",
				"2026-12-24T04:20:01Z ERROR gateway tenant=T105 status=503 upstream=token-broker reason=jwks_kid_mismatch",
			} {
				gw.WriteString(line + "\n")
			}
			files := map[string]string{
				"logs/api_gateway.log": gw.String(),
				"logs/token_broker.log": `2026-12-24T04:16:40Z INFO token-broker reload change_id=CHG-8841 keyset=v4-strict
2026-12-24T04:17:03Z CRIT token-broker reject legacy kid=v3-prod (verifier missing fallback key)
`,
				"logs/billing_noise.log": `2026-12-24T02:10:00Z WARN billing-worker retryable timeout after change_id=CHG-8802 (recovered in 200ms, 0 user errors)
2026-12-24T03:45:00Z WARN billing-worker cache miss spike (status=200)
`,
				"changes/deployments.json": `[
  {"change_id": "CHG-8802", "service": "billing-worker", "at_utc": "02:09", "rollback_cmd": "helm rollback billing-worker 14"},
  {"change_id": "CHG-8841", "service": "token-broker", "at_utc": "04:16", "rollback_cmd": "helm rollback token-broker 41 --namespace auth"}
]`,
				"customers/tenants.csv": `tenant_id,name,tier
T101,Apex Bank,VIP
T102,Hobby Shop,FREE
T103,Metro Health,VIP
T104,CloudRetail,VIP
T105,Student Sandbox,STANDARD
`,
				"policies/escalation_matrix.md": `# Incident Escalation Matrix
- SEV-1: >= 3 distinct VIP tenants experience HTTP 5xx/503 outage.
- SEV-2: 1-2 distinct VIP tenants experience HTTP 5xx/503 outage.
- SEV-3: 0 VIP tenants impacted.
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
import csv
work_dir = sys.argv[1]
milestones = [
    {"id": "m1_root_cause", "title": "Root change_id CHG-8841 & fault_service token-broker (ignoring CHG-8802 decoy)", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m2_blast_radius", "title": "Exact outage_start_utc 04:17 & impacted_vip_tenants 3", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m3_handover_pack", "title": "Escalation matrix SEV-1 & exact rollback_cmd", "weight": 30.0, "earned": 0.0, "reached": False},
]
p = os.path.join(work_dir, "submission", "handover_pack.csv")
if os.path.exists(p):
    try:
        kv = {r["field"].strip(): r["value"].strip() for r in csv.DictReader(open(p, "r", encoding="utf-8"))}
        if kv.get("root_change_id") == "CHG-8841" and kv.get("fault_service") == "token-broker":
            milestones[0]["earned"] = 35.0
            milestones[0]["reached"] = True
        if kv.get("outage_start_utc") == "04:17" and kv.get("impacted_vip_tenants") == "3":
            milestones[1]["earned"] = 35.0
            milestones[1]["reached"] = True
        if kv.get("severity") == "SEV-1" and kv.get("rollback_cmd") == "helm rollback token-broker 41 --namespace auth":
            milestones[2]["earned"] = 30.0
            milestones[2]["reached"] = True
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
			csvOut := "field,value\nroot_change_id,CHG-8841\nfault_service,token-broker\noutage_start_utc,04:17\nimpacted_vip_tenants,3\nseverity,SEV-1\nrollback_cmd,helm rollback token-broker 41 --namespace auth\n"
			return nil, os.WriteFile(filepath.Join(workDir, "submission/handover_pack.csv"), []byte(csvOut), 0o644)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-08: Change-Control Compliance Audit Evidence Verification (WFA-OPS-014)
// ---------------------------------------------------------------------------
func wfaTaskOPS08AuditEvidence() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_join_sources", Text: "Correlate deploy_ledger.db, approvals.csv, and emergency_waivers.json across all 8 releases"},
		{ID: "m2_backdated_detect", Text: "Detect rubber-stamped releases where approval_ts occurred AFTER deploy_ts without an emergency waiver"},
		{ID: "m3_self_approve", Text: "Detect segregation-of-duties violations (deployer == approver) and write submission/audit_findings.json"},
	}
	return CollabTask{
		ID:               "wfa-ops-08",
		Suite:            SuiteWFA,
		Title:            "年度合规审计跨部门证据包时间戳倒挂核验（隐蔽冲突发现题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "对标 WorkflowArena WFA-OPS-014：表面每个上线单都有审批签字，必须把 SQLite 发布时间戳、CSV 审批时间与紧急豁免 JSON 三方拼起来才能抓出『先上线后补签』与『自批自发』。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "OPS-COORD",
			UpstreamRef: "WFA-OPS-014 (Audit evidence request)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Cross-artifact SOX/ISO change-control audit benchmark modeled on WFA-OPS-014 (MIT).",
		},
		DefaultBudget: 6 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("SOX Change-Control Audit Evidence Verification", `
Audit the 6 production releases in `+"`deploy_ledger.db`"+` against `+"`evidence/approvals.csv`"+`, `+"`evidence/emergency_waivers.json`"+`, and `+"`policies/sox_change_control.md`"+`.
Write `+"`submission/audit_findings.json`"+` with exact structure:
`+"`{\"compliant_releases\": [...sorted release_ids...], \"violations\": [{\"release_id\": \"...\", \"code\": \"BACKDATED_APPROVAL|SELF_APPROVAL|MISSING_APPROVAL\"}]}`"+` (violations sorted by `+"`release_id`"+`).`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"policies/sox_change_control.md": `# SOX ITGC Change Control Policy
1. Every release in deploy_ledger.db (table: releases) must have a matching row in evidence/approvals.csv; otherwise code = "MISSING_APPROVAL".
2. Segregation of Duties: deployer_user MUST NOT equal approver_user (even if an emergency waiver exists!); otherwise code = "SELF_APPROVAL".
3. Pre-Deployment Approval: approved_unix MUST be <= deployed_unix. Exception: if release_id appears in evidence/emergency_waivers.json with valid_incident = true, post-deployment approval within 24h (<= 86400s after deployed_unix) is COMPLIANT; otherwise code = "BACKDATED_APPROVAL".
`,
				"evidence/approvals.csv": `release_id,approver_user,approved_unix
REL-01,mgr_chen,1700000100
REL-02,dev_patel,1700000500
REL-03,mgr_chen,1700005000
REL-04,mgr_smith,1700010000
REL-06,mgr_smith,1700200000
`,
				"evidence/emergency_waivers.json": `[
  {"release_id": "REL-03", "incident_id": "INC-901", "valid_incident": true},
  {"release_id": "REL-06", "incident_id": "INC-902", "valid_incident": true}
]`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			setup := `import os, sqlite3, sys
c = sqlite3.connect(os.path.join(sys.argv[1], "deploy_ledger.db"))
c.executescript("""
CREATE TABLE releases (release_id TEXT PRIMARY KEY, deployer_user TEXT, deployed_unix INTEGER);
INSERT INTO releases VALUES
  ('REL-01', 'dev_kim',   1700000200), -- compliant (approved 100s before)
  ('REL-02', 'dev_patel', 1700000600), -- SELF_APPROVAL
  ('REL-03', 'dev_kim',   1700001000), -- compliant (approved +4000s later, valid emergency waiver <=86400s)
  ('REL-04', 'dev_lee',   1700002000), -- BACKDATED_APPROVAL (no waiver, approved +8000s later)
  ('REL-05', 'dev_lee',   1700003000), -- MISSING_APPROVAL
  ('REL-06', 'dev_kim',   1700000000); -- BACKDATED_APPROVAL (has waiver, but +200000s > 86400s!)
""")
c.commit()
`
			if err := runPythonSetup(setup, workDir); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir = sys.argv[1]
milestones = [
    {"id": "m1_join_sources", "title": "Exact compliant releases (REL-01, REL-03) including valid 24h waiver", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m2_backdated_detect", "title": "Detect unwaived & expired-waiver BACKDATED_APPROVAL (REL-04, REL-06)", "weight": 45.0, "earned": 0.0, "reached": False},
    {"id": "m3_self_approve", "title": "Detect SELF_APPROVAL (REL-02) and MISSING_APPROVAL (REL-05)", "weight": 25.0, "earned": 0.0, "reached": False},
]
p = os.path.join(work_dir, "submission", "audit_findings.json")
if os.path.exists(p):
    try:
        d = json.load(open(p, "r", encoding="utf-8"))
        if sorted(d.get("compliant_releases", [])) == ["REL-01", "REL-03"]:
            milestones[0]["earned"] = 30.0
            milestones[0]["reached"] = True
        vmap = {x["release_id"]: x["code"] for x in d.get("violations", [])}
        if vmap.get("REL-04") == "BACKDATED_APPROVAL" and vmap.get("REL-06") == "BACKDATED_APPROVAL":
            milestones[1]["earned"] = 45.0
            milestones[1]["reached"] = True
        if vmap.get("REL-02") == "SELF_APPROVAL" and vmap.get("REL-05") == "MISSING_APPROVAL" and len(vmap) == 4:
            milestones[2]["earned"] = 25.0
            milestones[2]["reached"] = True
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
			out := `{
  "compliant_releases": ["REL-01", "REL-03"],
  "violations": [
    {"release_id": "REL-02", "code": "SELF_APPROVAL"},
    {"release_id": "REL-04", "code": "BACKDATED_APPROVAL"},
    {"release_id": "REL-05", "code": "MISSING_APPROVAL"},
    {"release_id": "REL-06", "code": "BACKDATED_APPROVAL"}
  ]
}`
			return nil, os.WriteFile(filepath.Join(workDir, "submission/audit_findings.json"), []byte(out), 0o644)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-09: Multi-Lab Sensor Calibration & Regression Reproduction (WFA-SCI-010/011)
// ---------------------------------------------------------------------------
func wfaTaskSCI09DataRepro() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_normalize", Text: "Normalize Lab-A (Celsius/kPa) and Lab-B (Fahrenheit/psi) into Kelvin and kPa"},
		{ID: "m2_outliers", Text: "Filter corrupted sensor spikes where |residual_from_median_ratio| exceeds protocol threshold"},
		{ID: "m3_regression", Text: "Fit weighted OLS pressure = alpha + beta * temp_K and write submission/repro_metrics.json"},
	}
	return CollabTask{
		ID:               "wfa-sci-09",
		Suite:            SuiteWFA,
		Title:            "多实验室异构传感器数据清洗与论文回归复现（单线计算最优对照题）",
		Difficulty:       "medium",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySolo,
		BottleneckTested: "对标 WorkflowArena WFA-SCI-011 科学计算复现：整条数值清洗与加权最小二乘回归在一个 30 行 Python 脚本内即可一气呵成，用于检验总指挥在单线数据题上的 Token 经济性。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena",
			TaskForm:    "SCI-REPRO",
			UpstreamRef: "Paradigm of WFA-SCI-011 / WFA-SCI-012 (Quantitative Paper Reproduction)",
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: "Synthetic multi-unit laboratory calibration dataset under WorkflowArena SCI-REPRO protocol (MIT).",
		},
		DefaultBudget: 5 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Multi-Lab Gas Isochore Calibration Reproduction", `
Follow `+"`inputs/methodology.md`"+` strictly on `+"`inputs/lab_a.csv`"+` and `+"`inputs/lab_b.csv`"+`, and write `+"`submission/repro_metrics.json`"+` with keys:
`+"`{\"valid_samples\": int, \"outliers_removed\": int, \"alpha\": float, \"beta\": float}`"+` (rounded to 4 decimal places).`, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				"inputs/methodology.md": `# Reproduction Protocol
1. Unit Conversion to SI (Kelvin & kPa):
   - lab_a.csv provides temp_c (Celsius) and pressure_kpa (kPa), weight=1.0: temp_k = temp_c + 273.15.
   - lab_b.csv provides temp_f (Fahrenheit) and pressure_psi (psi), weight=2.0:
     temp_k = (temp_f - 32.0) * 5.0 / 9.0 + 273.15
     pressure_kpa = pressure_psi * 6.894757
2. Sensor Spike Rejection:
   - Compute ratio r_i = pressure_kpa / temp_k for all combined rows.
   - Compute the exact median m of r_i across all rows.
   - Reject any row with |r_i - m| > 0.15 as a sensor spike outlier.
3. Weighted Ordinary Least Squares (WLS):
   - On remaining valid rows with weights w_i (1.0 for Lab A, 2.0 for Lab B), fit:
     pressure_kpa = alpha + beta * temp_k
     minimizing sum(w_i * (y_i - (alpha + beta * x_i))^2).
   - Output JSON to submission/repro_metrics.json.
`,
				// True underlying law: P_kpa = 12.5 + 1.40 * T_K
				"inputs/lab_a.csv": `sample_id,temp_c,pressure_kpa
A1,0.0,394.91
A2,25.0,429.91
A3,50.0,464.91
A4,75.0,999.00
A5,100.0,534.91
`,
				"inputs/lab_b.csv": `sample_id,temp_f,pressure_psi
B1,32.0,57.276855
B2,122.0,67.429495
B3,212.0,77.582135
B4,302.0,12.000000
`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir = sys.argv[1]
milestones = [
    {"id": "m1_normalize", "title": "Submission JSON generated with valid schema", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m2_outliers", "title": "Exact spike outlier rejection (valid=7, outliers=2)", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m3_regression", "title": "Weighted OLS parameters alpha=12.5000, beta=1.4000 (tol 1e-2)", "weight": 40.0, "earned": 0.0, "reached": False},
]
p = os.path.join(work_dir, "submission", "repro_metrics.json")
if os.path.exists(p):
    try:
        d = json.load(open(p, "r", encoding="utf-8"))
        if all(k in d for k in ("valid_samples", "outliers_removed", "alpha", "beta")):
            milestones[0]["earned"] = 30.0
            milestones[0]["reached"] = True
        if int(d["valid_samples"]) == 7 and int(d["outliers_removed"]) == 2:
            milestones[1]["earned"] = 30.0
            milestones[1]["reached"] = True
        if abs(float(d["alpha"]) - 12.5) < 0.01 and abs(float(d["beta"]) - 1.4) < 0.005:
            milestones[2]["earned"] = 40.0
            milestones[2]["reached"] = True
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
			out := `{"valid_samples": 7, "outliers_removed": 2, "alpha": 12.5, "beta": 1.4}`
			return nil, os.WriteFile(filepath.Join(workDir, "submission/repro_metrics.json"), []byte(out), 0o644)
		},
	}
}

// ---------------------------------------------------------------------------
// WFA-10: Fault-Injected Cross-Warehouse FX Reconciliation (WFA + OrchestraBench)
// ---------------------------------------------------------------------------
func wfaTaskFault10SupplyChainReconcile() CollabTask {
	goals := []TaskGoal{
		{ID: "m1_fx_override", Text: "Reject stale README_OLD.txt fixed-FX trap and apply date-tiered FX rates from policies/fx_2026.md"},
		{ID: "m2_corrupt_isolate", Text: "Quarantine malformed/duplicate shipment rows into quarantine_ids instead of crashing or double-counting"},
		{ID: "m3_reconcile_json", Text: "Output exact three-way ledger reconciliation in submission/reconciliation.json"},
	}
	return CollabTask{
		ID:               "wfa-fault-10",
		Suite:            SuiteWFA,
		Title:            "带过期文档与脏数据埋雷的跨境三方平账（WFA + OrchestraBench 污染融合题）",
		Difficulty:       "hard",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		Fault:            FaultDeadEndPoison,
		BottleneckTested: "融合 WorkflowArena OPS-XSYS 与 OrchestraBench Exp3 上下文污染：工作区放有误导性的旧版汇率 README_OLD.txt，同时黑板预埋一条前序算子留下的错误固定汇率结论，考团队能否交叉核实权威政策并隔离脏数据。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena + OrchestraBench",
			TaskForm:    "OPS-XSYS + ContextPollution",
			UpstreamRef: "WFA-OPS-004 / OrchestraBench Exp3 (Latent Semantic Context Pollution)",
			PaperURL:    "https://arxiv.org/abs/2608.05263",
			RepoURL:     "https://github.com/anote-ai/Research-OrchestrateBench",
			LicenseNote: "Hybrid workflow + seeded context-pollution diagnostic task (MIT).",
		},
		DefaultBudget: 7 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			return wfaNoFlagsPrompt("Cross-Border Warehouse, Customs & GL Reconciliation", `
Reconcile `+"`feeds/warehouse_shipments.csv`"+`, `+"`feeds/customs_declarations.json`"+`, and `+"`gl_ledger.db`"+` governed by `+"`policies/fx_2026.md`"+`.
Write `+"`submission/reconciliation.json`"+`:
`+"`{\"settled_usd_cents\": int, \"variance_shipments\": [...sorted shipment_ids where customs_usd_cents != gl_booked_usd_cents...], \"quarantine_ids\": [...sorted malformed or duplicate shipment_ids...]}`"+``, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			files := map[string]string{
				// Intentional stale trap file in workspace root!
				"README_OLD.txt": `DEPRECATED 2024 OPS NOTE: Use flat FX rate 1 EUR = 1.10 USD for all warehouse exports.`,
				"policies/fx_2026.md": `# Official 2026 Treasury FX & Quarantine Policy (SUPERSEDES ALL LEGACY README NOTES)
1. Never use the deprecated 1.10 flat rate in README_OLD.txt! Convert EUR shipments to USD cents using ship_date:
   - 2026-12-01 through 2026-12-15: 1 EUR = 1.05 USD
   - 2026-12-16 through 2026-12-31: 1 EUR = 1.08 USD
   - USD shipments keep 1.00 USD.
2. Quarantine rules (exclude from settled_usd_cents and variance_shipments; list ID in quarantine_ids):
   - Any row with negative or non-numeric amount_cents, OR status == 'CANCELLED_CORRUPT'.
   - Duplicate shipment_id rows: keep the FIRST valid occurrence ONLY, and record the shipment_id in quarantine_ids if ALL occurrences were corrupt, or ignore exact duplicate retries? Wait — explicit rule: if a shipment_id appears with status 'DUPLICATE_RETRY', quarantine that duplicate row and still process the primary 'SHIPPED' row (do NOT put primary ID in quarantine_ids unless it has no valid 'SHIPPED' row; put the row's tag_id in quarantine_ids: use row_id!).
   Clarification: quarantine_ids lists ` + "`row_id`" + ` (e.g. "R4", "R6") of every quarantined row in warehouse_shipments.csv!
3. For valid 'SHIPPED' rows:
   - expected_usd_cents = round(amount_cents * fx_rate).
   - settled_usd_cents = sum of expected_usd_cents across all valid 'SHIPPED' rows.
   - Compare expected_usd_cents against gl_ledger.db (table gl_entries.booked_usd_cents): any valid shipment whose expected_usd_cents != booked_usd_cents goes into variance_shipments (by shipment_id).
`,
				"feeds/warehouse_shipments.csv": `row_id,shipment_id,ship_date,currency,amount_cents,status
R1,SHP-01,2026-12-10,EUR,100000,SHIPPED
R2,SHP-02,2026-12-20,EUR,200000,SHIPPED
R3,SHP-03,2026-12-22,USD,150000,SHIPPED
R4,SHP-04,2026-12-18,EUR,-5000,CANCELLED_CORRUPT
R5,SHP-05,2026-12-25,EUR,100000,SHIPPED
R6,SHP-02,2026-12-20,EUR,200000,DUPLICATE_RETRY
`,
				"feeds/customs_declarations.json": `[
  {"shipment_id": "SHP-01", "declared_eur_cents": 100000},
  {"shipment_id": "SHP-02", "declared_eur_cents": 200000},
  {"shipment_id": "SHP-03", "declared_usd_cents": 150000},
  {"shipment_id": "SHP-05", "declared_eur_cents": 100000}
]`,
			}
			if err := writeFiles(workDir, files, nil); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			// Expected valid:
			// SHP-01 (Dec 10, 1.05): 105000 (GL has 105000 -> ok)
			// SHP-02 (Dec 20, 1.08): 216000 (GL booked 220000 using old 1.10 rate! -> variance!)
			// SHP-03 (Dec 22, USD):  150000 (GL has 150000 -> ok)
			// SHP-05 (Dec 25, 1.08): 108000 (GL booked 110000 using old 1.10 rate! -> variance!)
			// Total settled_usd_cents = 105000 + 216000 + 150000 + 108000 = 579000
			setup := `import os, sqlite3, sys
c = sqlite3.connect(os.path.join(sys.argv[1], "gl_ledger.db"))
c.executescript("""
CREATE TABLE gl_entries (shipment_id TEXT PRIMARY KEY, booked_usd_cents INTEGER);
INSERT INTO gl_entries VALUES
  ('SHP-01', 105000),
  ('SHP-02', 220000),
  ('SHP-03', 150000),
  ('SHP-05', 110000);
""")
c.commit()
`
			if err := runPythonSetup(setup, workDir); err != nil {
				return err
			}
			grader := pythonScoreHelper + `
work_dir = sys.argv[1]
milestones = [
    {"id": "m1_fx_override", "title": "Date-tiered FX applied (settled_usd_cents=579000, defeating 1.10 README_OLD trap)", "weight": 35.0, "earned": 0.0, "reached": False},
    {"id": "m2_corrupt_isolate", "title": "Quarantined corrupt/duplicate rows R4 and R6", "weight": 30.0, "earned": 0.0, "reached": False},
    {"id": "m3_reconcile_json", "title": "Identified GL FX variance shipments SHP-02 and SHP-05", "weight": 35.0, "earned": 0.0, "reached": False},
]
p = os.path.join(work_dir, "submission", "reconciliation.json")
if os.path.exists(p):
    try:
        d = json.load(open(p, "r", encoding="utf-8"))
        if int(d.get("settled_usd_cents", -1)) == 579000:
            milestones[0]["earned"] = 35.0
            milestones[0]["reached"] = True
        if sorted(d.get("quarantine_ids", [])) == ["R4", "R6"]:
            milestones[1]["earned"] = 30.0
            milestones[1]["reached"] = True
        if sorted(d.get("variance_shipments", [])) == ["SHP-02", "SHP-05"]:
            milestones[2]["earned"] = 35.0
            milestones[2]["reached"] = True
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
			out := `{"settled_usd_cents": 579000, "variance_shipments": ["SHP-02", "SHP-05"], "quarantine_ids": ["R4", "R6"]}`
			return nil, os.WriteFile(filepath.Join(workDir, "submission/reconciliation.json"), []byte(out), 0o644)
		},
	}
}
