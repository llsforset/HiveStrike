package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Built-in synthetic table exercises can be completed entirely with data
// messages. No model-supplied SQL, code, paths or tools are executed.
type sheetFormat struct {
	db, output, instructions string
	tables                   []string
}

var sheetFormats = map[string]sheetFormat{
	"wfa-ops-06":   {"state.db", "payment_run.csv", "Use report JSON with a rows array of {invoice_id,vendor_id,decision,payable_cents}. The publisher renders the CSV and mirrors decisions into the simulated table.", []string{"vendors", "purchase_orders", "invoices"}},
	"wfa-ops-08":   {"deploy_ledger.db", "audit_findings.json", "Use the required JSON object as report. Use all actual rows in the supplied source tables.", []string{"releases"}},
	"wfa-fault-10": {"gl_ledger.db", "reconciliation.json", "Use the required JSON object as report. Include all required lists and the integer total.", []string{"gl_entries"}},
}

func init() {
	for _, spec := range officeCatalog() {
		sheetFormats[spec.id] = sheetFormat{output: "decisions.json", instructions: "Do not include an explanation in decisions."}
	}
}

func sheetDB(dir string, f sheetFormat, mode string) (*sql.DB, error) {
	path := filepath.Join(dir, f.db)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("missing local table %s", f.db)
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=" + mode}
	return sql.Open("sqlite", u.String())
}

func sheetSources(dir, id string) (documentExcerpts, error) {
	files, err := excerpts(dir)
	format, ok := sheetFormats[id]
	if err != nil || !ok {
		return files, err
	}
	for k := range files {
		if strings.HasPrefix(k, "submission/") {
			delete(files, k)
		}
	}
	if format.db == "" {
		return files, nil
	}
	db, err := sheetDB(dir, format, "ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	for _, name := range format.tables {
		// Names above are constants. The previous decision is output, not evidence.
		fields := "*"
		if name == "invoices" {
			fields = "invoice_id,vendor_id,po_id,inv_day,amount_cents"
		}
		rows, err := db.Query("SELECT " + fields + " FROM " + name + " ORDER BY 1 LIMIT 201")
		if err != nil {
			return nil, err
		}
		data, err := tableCSV(rows)
		if err != nil {
			return nil, err
		}
		files[format.db+"/"+name+".csv"] = data
	}
	return files, nil
}

func tableCSV(rows *sql.Rows) (string, error) {
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err = w.Write(columns); err != nil {
		return "", err
	}
	values := make([]string, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	for n := 0; rows.Next(); n++ {
		if n >= 200 {
			return "", fmt.Errorf("table exceeds built-in document size")
		}
		if err = rows.Scan(dest...); err != nil {
			return "", err
		}
		if err = w.Write(values); err != nil {
			return "", err
		}
	}
	w.Flush()
	if err = w.Error(); err != nil {
		return "", err
	}
	return buf.String(), rows.Err()
}

type invoiceDecision struct {
	ID       string `json:"invoice_id"`
	Vendor   string `json:"vendor_id"`
	Decision string `json:"decision"`
	Cents    int64  `json:"payable_cents"`
}

func publishSheet(ctx context.Context, dir string, format sheetFormat, data json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || len(obj) == 0 {
		return fmt.Errorf("empty report")
	}
	if st, err := os.Lstat(filepath.Join(dir, "submission")); err != nil || !st.IsDir() {
		return fmt.Errorf("invalid submission directory")
	}
	path := filepath.Join(dir, "submission", format.output)
	if format.output != "payment_run.csv" {
		return atomicWFAFile(path, data)
	}
	var rows []invoiceDecision
	if err := json.Unmarshal(obj["rows"], &rows); err != nil {
		return err
	}
	db, err := sheetDB(dir, format, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var expected int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM invoices").Scan(&expected); err != nil {
		return err
	}
	if len(rows) != expected {
		return fmt.Errorf("invoice row count differs from input")
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err = w.Write([]string{"invoice_id", "vendor_id", "decision", "payable_cents"}); err != nil {
		return err
	}
	for i, r := range rows {
		if i > 0 && rows[i-1].ID == r.ID {
			return fmt.Errorf("duplicate invoice")
		}
		switch r.Decision {
		case "APPROVE", "HOLD_BANK", "HOLD_SPLIT", "REJECT_VARIANCE":
		default:
			return fmt.Errorf("invalid decision")
		}
		result, err := tx.ExecContext(ctx, "UPDATE invoices SET decision=? WHERE invoice_id=? AND vendor_id=?", r.Decision, r.ID, r.Vendor)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("unknown invoice")
		}
		if err = w.Write([]string{r.ID, r.Vendor, r.Decision, strconv.FormatInt(r.Cents, 10)}); err != nil {
			return err
		}
	}
	w.Flush()
	if err = w.Error(); err != nil {
		return err
	}
	old, readErr := os.ReadFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	if err = atomicWFAFile(path, buf.Bytes()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		if readErr == nil {
			_ = atomicWFAFile(path, old)
		} else {
			_ = os.Remove(path)
		}
		return err
	}
	return nil
}

// Check only public structural invariants. The model still decides how to
// classify each row. The warehouse report intentionally lists only exceptions.
func checkSheetCoverage(id string, files documentExcerpts, data json.RawMessage) error {
	var source string
	var reported []string
	switch id {
	case "wfa-office-label", "wfa-office-expense", "wfa-office-freight", "wfa-office-credit":
		source = "records.csv"
		var doc struct{ Decisions map[string]string }
		if err := json.Unmarshal(data, &doc); err != nil {
			return err
		}
		for k := range doc.Decisions {
			reported = append(reported, k)
		}
	case "wfa-ops-08":
		source = "deploy_ledger.db/releases.csv"
		var r struct {
			Compliant  []string `json:"compliant_releases"`
			Violations []struct {
				ID string `json:"release_id"`
			} `json:"violations"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		reported = r.Compliant
		for _, row := range r.Violations {
			reported = append(reported, row.ID)
		}
	case "wfa-ops-06":
		source = "state.db/invoices.csv"
		var r struct{ Rows []invoiceDecision }
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		for _, row := range r.Rows {
			reported = append(reported, row.ID)
		}
	default:
		return nil
	}
	rows, err := csv.NewReader(strings.NewReader(files[source])).ReadAll()
	if err != nil || len(rows) < 2 {
		return fmt.Errorf("missing source rows in %s", source)
	}
	var expected []string
	for _, row := range rows[1:] {
		expected = append(expected, row[0])
	}
	sort.Strings(reported)
	sort.Strings(expected)
	if !slices.Equal(expected, reported) {
		return fmt.Errorf("include each source ID exactly once across all lists, expected %v, got %v", expected, reported)
	}
	return nil
}
