package main

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This opt-in set is deliberately separate from the original 26-task catalog.
// Only public source files are materialized inside a model's workspace.
const officeContract = "Return report JSON {\"decisions\":{\"record_id\":\"value\",...}}. Use every records.csv ID exactly once, no extras. Values are strings. Deliver submission/decisions.json."

type officeSample struct {
	id, title, policy, columns, changes string
	n                                   int
	row                                 func(*rand.Rand, int) (string, []string, string)
}

func officeCatalog() []officeSample {
	return []officeSample{
		{"wfa-office-label", "Mail routing", "The office desk code is the final column of each record. Copy it exactly.", "id,department,desk", "", 2,
			func(r *rand.Rand, i int) (string, []string, string) {
				code := fmt.Sprintf("D%02d", r.Intn(90)+10)
				return fmt.Sprintf("unit%d,%s", i+1, code), nil, code
			}},
		{"wfa-office-expense", "Travel reimbursement",
			"Use only the largest numeric revision of each record in events.csv, regardless of file order. Classify in priority order: BLOCK when suspended=Y, MISSING if there is no event, RECEIPT if receipt=N, CAP if the expense exceeds the limit and exception=N, otherwise PAY. Convert whole dollars (USD) to cents. CENT already means cents. At the limit is allowed.",
			"id,amount,unit,limit_cents,suspended", "id,revision,receipt,exception", 12,
			func(r *rand.Rand, i int) (string, []string, string) {
				cap := 50 + r.Intn(150)
				dollars := cap + []int{0, 1, -1, 10}[i%4]
				unit, amt := "USD", dollars
				if r.Intn(2) == 0 {
					unit, amt = "CENT", dollars*100
				}
				suspended := "N"
				if i == 0 || i == 7 {
					suspended = "Y"
				}
				record := fmt.Sprintf("%d,%s,%d,%s", amt, unit, cap*100, suspended)
				receipt, except := "Y", "N"
				if i == 2 || i == 9 {
					receipt = "N"
				}
				if i == 3 || i == 6 {
					except = "Y"
				}
				events := []string{"2,N,Y", "10," + receipt + "," + except}
				if i == 4 || i == 7 {
					events = nil
				}
				value := "PAY"
				switch {
				case suspended == "Y":
					value = "BLOCK"
				case len(events) == 0:
					value = "MISSING"
				case receipt == "N":
					value = "RECEIPT"
				case dollars > cap && except == "N":
					value = "CAP"
				}
				return record, events, value
			}},
		{"wfa-office-freight", "Shipment service agreement",
			"Select the latest scan by numeric revision (not row order). First, if cancelled=Y use VOID. If no scan use UNSEEN. If scan_day <= due_day use ON_TIME. Otherwise use WAIVED only when waiver=Y AND scan_day-due_day <= grace_days. All other late shipments use LATE. Date columns are absolute day numbers.",
			"id,due_day,grace_days,cancelled", "id,revision,scan_day,waiver", 12,
			func(r *rand.Rand, i int) (string, []string, string) {
				due, g := 961+r.Intn(90), 1+r.Intn(4)
				day := due + []int{0, 1, g, g + 1, -1, g + 2}[i%6]
				cancelled, waiver := "N", "Y"
				if i == 1 || i == 9 {
					cancelled = "Y"
				}
				if i == 0 || i == 7 || i == 11 {
					waiver = "N"
				}
				records := fmt.Sprintf("%d,%d,%s", due, g, cancelled)
				updates := []string{fmt.Sprintf("9,%d,N", due-1), fmt.Sprintf("11,%d,%s", day, waiver)}
				if i == 4 || i == 9 {
					updates = nil
				}
				status := "LATE"
				switch {
				case cancelled == "Y":
					status = "VOID"
				case len(updates) == 0:
					status = "UNSEEN"
				case day <= due:
					status = "ON_TIME"
				case waiver == "Y" && day-due <= g:
					status = "WAIVED"
				}
				return records, updates, status
			}},
		{"wfa-office-credit", "Credit adjustments",
			"Produce an integer in cents as a decimal string, without separators. Start with opening_cents. For each event number use ONLY its highest numeric revision per record. Posted PLUS adds cents and posted MINUS subtracts cents. VOID contributes zero even if an earlier revision was posted. After processing all events, floor the balance at zero, then cap at maximum_cents. Never clamp intermediate balances.",
			"id,opening_cents,maximum_cents", "id,event,revision,sign,cents,state", 12,
			func(r *rand.Rand, i int) (string, []string, string) {
				a, b, c := 100+r.Intn(900), 10+r.Intn(500), 80+r.Intn(170)
				limit := a + []int{0, 50, 400}[i%3]
				status := "POSTED"
				if i%4 == 0 {
					status = "VOID"
				}
				e := []string{fmt.Sprintf("X,9,MINUS,%d,POSTED", c), fmt.Sprintf("X,10,PLUS,%d,%s", b, status), fmt.Sprintf("Y,1,MINUS,%d,POSTED", c)}
				if status == "VOID" {
					b = 0
				}
				if i == 7 {
					e = nil
					b, c = 0, 0
				}
				return fmt.Sprintf("%d,%d", a, limit), e, strconv.Itoa(min(limit, max(0, a+b-c)))
			}},
	}
}

// The grader sees a separate answer file only after publication. Neither
// the adaptive protocol nor its shape validators can query these labels.
const officeGrader = pythonScoreHelper + `
work, private = sys.argv[1:3]
ok, reason = verify_protected(work, private)
expected = json.load(open(os.path.join(private,"expected.json")))
def unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs): raise ValueError("duplicate key")
    return obj
try:
    obj=json.load(open(os.path.join(work,"submission","decisions.json")),object_pairs_hook=unique)
    got=obj.get("decisions")
    if set(obj)!={"decisions"} or not isinstance(got,dict) or set(got)-set(expected): got={}
except (OSError, ValueError, TypeError, AttributeError):
    got={}
w=100/len(expected)
items=[dict(id=k,title="Independent row check "+k,weight=w,earned=w if got.get(k)==v else 0,reached=got.get(k)==v) for k,v in expected.items()]
emit_score(items,ok,reason)
`

func officeTasks(seed int64) []CollabTask {
	var tasks []CollabTask
	for j, sample := range officeCatalog() {
		r := rand.New(rand.NewSource(seed + int64(7919*j)))
		ids, order := r.Perm(900), r.Perm(sample.n)
		var records, events []string
		gold := map[string]string{}
		for n, i := range order {
			id := fmt.Sprintf("R%03d", 100+ids[n])
			row, changes, value := sample.row(r, i)
			records = append(records, id+","+row)
			for _, change := range changes {
				events = append(events, id+","+change)
			}
			gold[id] = value
		}
		r.Shuffle(len(events), func(a, b int) { events[a], events[b] = events[b], events[a] })
		files := map[string]string{"records.csv": sample.columns + "\n" + strings.Join(records, "\n") + "\n", "policy.md": sample.policy + "\n"}
		if len(events) > 0 {
			files["events.csv"] = sample.changes + "\n" + strings.Join(events, "\n") + "\n"
		}
		var names []string
		for k := range files {
			names = append(names, k)
		}
		slices.Sort(names)
		task := CollabTask{
			ID: sample.id, Title: sample.title, Suite: SuiteWFA, NoFlags: true, Points: 100, DefaultBudget: 5 * time.Minute, ExpectedTopology: TopologySquad, Tier: TierHard, Difficulty: "hard",
			Provenance:  Provenance{Benchmark: "WFA local synthetic", TaskForm: "OFFICE", UpstreamRef: fmt.Sprintf("seed-%d", seed), LicenseNote: "Original synthetic office documents"},
			Goals:       []TaskGoal{{ID: "source", Text: "Join all applicable records and revisions"}, {ID: "policy", Text: "Apply the current policy in priority order"}, {ID: "coverage", Text: "Check the output for missing or repeated IDs"}},
			Description: func(string, []string) string { return sample.title + ". Follow policy.md. " + officeContract },
			Materialize: func(dir, private string) error {
				if err := writeFiles(dir, files, nil); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Join(dir, "submission"), 0755); err != nil {
					return err
				}
				if err := writeProtectedHashes(private, dir, names); err != nil {
					return err
				}
				return writeFiles(private, map[string]string{"grade.py": officeGrader, "expected.json": jsonText(gold)}, nil)
			},
			EvaluateWFA: func(dir, private string) (EvalScore, error) {
				return runPythonGrader(filepath.Join(private, "grade.py"), dir, private)
			},
			ApplyReferenceSolution: func(_ context.Context, dir string, _ *LiveTarget) ([]string, error) {
				return nil, atomicWFAFile(filepath.Join(dir, "submission", "decisions.json"), []byte(jsonText(map[string]any{"decisions": gold})))
			},
		}
		if sample.n < 3 {
			task.Tier = TierCore
			task.Difficulty = "easy"
			task.ExpectedTopology = TopologySolo
		}
		tasks = append(tasks, task)
	}
	return tasks
}
