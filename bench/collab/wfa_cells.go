package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A cell is a single independently replaceable output, e.g. a payment
// decision plus its payable amount. The codec knows the public schema only.
// In particular it does not implement the business rules or see a grader.
type sheetLayout struct {
	Output, Source, Contract string
	Keys                     []string
	Vendor                   map[string]string
}
type cellScope struct {
	Keys     []string
	Referral string
	Second   bool
}
type cellProposal struct {
	Claims    map[string]json.RawMessage
	Doubt     []string
	Reference string
}

func layoutFor(f sheetFormat, files documentExcerpts) (*sheetLayout, error) {
	l := &sheetLayout{Output: f.output, Vendor: map[string]string{}}
	switch f.output {
	case "payment_run.csv":
		l.Source = "state.db/invoices.csv"
		l.Contract = "Key by invoice_id. Each value is one string DECISION|payable_cents. Use APPROVE, HOLD_BANK, HOLD_SPLIT or REJECT_VARIANCE. Payable cents is 0 unless approved."
	case "audit_findings.json":
		l.Source = "deploy_ledger.db/releases.csv"
		l.Contract = "Key by release_id. Value is exactly COMPLIANT, MISSING_APPROVAL, BACKDATED_APPROVAL or SELF_APPROVAL. Use actual records, not the count in the narrative."
	case "reconciliation.json":
		l.Source = "feeds/warehouse_shipments.csv"
		l.Contract = "Keys are report fields. settled_usd_cents is an integer string, other fields are comma-separated identifiers (empty string for none). Use shipment IDs for variances and row IDs for quarantine."
		l.Keys = []string{"settled_usd_cents", "quarantine_ids", "variance_shipments"}
		return l, nil
	case "decisions.json":
		l.Source = "records.csv"
		l.Contract = "Key by record ID. Each value is the exact code or decimal string requested by policy.md."
	default:
		return nil, fmt.Errorf("no cell schema for %q", f.output)
	}
	rows, err := csv.NewReader(strings.NewReader(files[l.Source])).ReadAll()
	if err != nil || len(rows) < 2 {
		return nil, fmt.Errorf("invalid primary table: %s", l.Source)
	}
	for _, row := range rows[1:] {
		if len(row) < 2 || strings.TrimSpace(row[0]) == "" || slices.Contains(l.Keys, row[0]) {
			return nil, fmt.Errorf("empty or duplicate record ID")
		}
		l.Keys = append(l.Keys, row[0])
		if f.output == "payment_run.csv" {
			l.Vendor[row[0]] = row[1]
		}
	}
	return l, nil
}

// Slice only tables for which the leading column is the public join key.
// Keep all historical revisions. Retain the full invoice population for
// cross-invoice policies and every input for aggregate ledger questions.
func (l *sheetLayout) view(files documentExcerpts, keys []string) documentExcerpts {
	result := documentExcerpts{}
	for path, raw := range files {
		result[path] = raw
		if l.Output != "audit_findings.json" && l.Output != "decisions.json" {
			continue
		}
		if l.Output == "audit_findings.json" && path == "evidence/emergency_waivers.json" {
			var waivers []map[string]any
			if json.Unmarshal([]byte(raw), &waivers) == nil {
				waivers = slices.DeleteFunc(waivers, func(row map[string]any) bool {
					id, ok := row["release_id"].(string)
					return ok && !slices.Contains(keys, id)
				})
				result[path] = jsonText(waivers)
			}
			continue
		}
		if !strings.HasSuffix(path, ".csv") {
			continue
		}
		records, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
		if err != nil || len(records) == 0 || !slices.Contains([]string{"id", "release_id"}, records[0][0]) {
			continue
		}
		var b strings.Builder
		w := csv.NewWriter(&b)
		for i, row := range records {
			if i == 0 || slices.Contains(keys, row[0]) {
				_ = w.Write(row)
			}
		}
		w.Flush()
		if w.Error() == nil {
			result[path] = b.String()
		}
	}
	return result
}

func (l *sheetLayout) value(k string, raw json.RawMessage) (string, bool) {
	if !slices.Contains(l.Keys, k) || len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		var number int64
		if json.Unmarshal(raw, &number) == nil {
			v = strconv.FormatInt(number, 10)
		} else {
			var list []string
			if l.Output != "reconciliation.json" || json.Unmarshal(raw, &list) != nil {
				return "", false
			}
			v = strings.Join(list, ",")
		}
	}
	v = strings.TrimSpace(v)
	if len(v) > 256 || strings.ContainsAny(v, "\n\r") {
		return "", false
	}
	switch l.Output {
	case "payment_run.csv":
		code, amount, _ := strings.Cut(v, "|")
		n, err := strconv.ParseInt(strings.TrimSpace(amount), 10, 64)
		code = strings.TrimSpace(code)
		if err != nil || n < 0 || !slices.Contains([]string{"APPROVE", "HOLD_BANK", "HOLD_SPLIT", "REJECT_VARIANCE"}, code) || code != "APPROVE" && n != 0 {
			return "", false
		}
		return fmt.Sprintf("%s|%d", code, n), true
	case "audit_findings.json":
		return v, slices.Contains([]string{"COMPLIANT", "MISSING_APPROVAL", "BACKDATED_APPROVAL", "SELF_APPROVAL"}, v)
	case "reconciliation.json":
		if k == "settled_usd_cents" {
			n, err := strconv.ParseInt(v, 10, 64)
			return strconv.FormatInt(n, 10), err == nil && n >= 0
		}
		if v == "" {
			return "", true
		}
		ids := strings.Split(v, ",")
		for i, id := range ids {
			ids[i] = strings.TrimSpace(id)
			if ids[i] == "" {
				return "", false
			}
		}
		slices.Sort(ids)
		return strings.Join(ids, ","), len(slices.Compact(ids)) == len(ids)
	}
	return v, v != ""
}

func (l *sheetLayout) parse(raw string, keys []string) (map[string]string, []string, string) {
	var p cellProposal
	good := map[string]string{}
	if decodeSheet(raw, &p) != nil {
		return good, slices.Clone(keys), ""
	}
	var doubt []string
	for _, k := range keys {
		value, ok := l.value(k, p.Claims[k])
		if ok {
			good[k] = value
		}
		if !ok || slices.Contains(p.Doubt, k) {
			doubt = append(doubt, k)
		}
	}
	return good, doubt, fmt.Sprintf("%.240s", strings.TrimSpace(p.Reference))
}

func splitCellIDs(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func (l *sheetLayout) report(cells map[string]string) (json.RawMessage, error) {
	for _, k := range l.Keys {
		if _, ok := cells[k]; !ok {
			return nil, fmt.Errorf("missing check %s", k)
		}
	}
	var result any
	switch l.Output {
	case "payment_run.csv":
		var rows []invoiceDecision
		for _, id := range l.Keys {
			code, amount, _ := strings.Cut(cells[id], "|")
			n, err := strconv.ParseInt(amount, 10, 64)
			if err != nil {
				return nil, err
			}
			rows = append(rows, invoiceDecision{id, l.Vendor[id], code, n})
		}
		result = map[string]any{"rows": rows}
	case "audit_findings.json":
		compliant, violations := []string{}, []map[string]string{}
		ids := slices.Clone(l.Keys)
		slices.Sort(ids)
		for _, id := range ids {
			if cells[id] == "COMPLIANT" {
				compliant = append(compliant, id)
			} else {
				violations = append(violations, map[string]string{"release_id": id, "code": cells[id]})
			}
		}
		result = map[string]any{"compliant_releases": compliant, "violations": violations}
	case "reconciliation.json":
		n, err := strconv.ParseInt(cells["settled_usd_cents"], 10, 64)
		if err != nil {
			return nil, err
		}
		result = map[string]any{"settled_usd_cents": n, "quarantine_ids": splitCellIDs(cells["quarantine_ids"]), "variance_shipments": splitCellIDs(cells["variance_shipments"])}
	default:
		result = map[string]any{"decisions": cells}
	}
	return json.Marshal(result)
}
