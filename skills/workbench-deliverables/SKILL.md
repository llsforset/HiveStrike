---
name: workbench-deliverables
description: Structured SOP for local office/workbench tasks (CSV/Excel reconciliation, reports, meeting minutes, versioned deliverable_commit and independent deliverable_check verification).
task_kinds:
  - workbench
  - workflow
---
# Workbench & Deliverable Verification SOP

1. **Preserve Originals**: Never modify or overwrite user input files. Stage intermediate drafts under `.tmp/` and persist official deliverables exclusively through `deliverable_commit`.
2. **Compact Schema First**: Run one short `py_repl` script to inspect all input file names, encodings, headers, row counts, date ranges, and null/duplicate anomalies instead of printing entire CSV/Markdown files into history.
3. **Deterministic Computation**: Perform totals, rounding (use `decimal.Decimal` with explicit rounding rules for currency), deduplication, and cross-table reconciliation programmatically in Python — never eyeball arithmetic in prose.
4. **Surgical Edits**: When refining markdown reports or scripts, prefer `edit_file` over rewriting whole files with `write_file`.
5. **Pre-Commit Verification**: Before calling `deliverable_commit`, assert on disk:
   - Exact required output filenames and required section/column headers;
   - Reconciled totals, row counts, and non-empty values;
   - Clean formatting and zero stray temporary artifacts.
6. **Independent Check**: Verifier operators must recompute checks directly from the committed `deliverables/vN/` artifact and record objective `pass`/`fail` evidence via `deliverable_check`.
