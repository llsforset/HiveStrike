---
name: source-code-audit
description: Systematic white-box source code security audit workflow covering route/entry mapping, authz middleware checks, sink-to-source taint verification, and evidence-backed reporting.
task_kinds:
  - audit
---
# White-Box Source Code Audit SOP

1. **Entry & Auth Map First**: Identify framework routers, HTTP/RPC/CLI entry points, authentication/authorization middleware, and role checks using `ast-audit-mcp` (`find_routes`, `scan_sinks`) or targeted `rg` queries.
2. **Trace Full Dataflow**: For every candidate dangerous sink (SQL, command execution, deserialization, SSRF, path traversal, template injection, weak JWT/crypto, mass assignment), read the actual caller chain with `read_file` and verify whether input is attacker-controlled and whether sanitizers/prepared statements/path canonicalization neutralize it.
3. **Zero False Positives**: Never report a sink without reading its exact `file:line`, caller route, and sanitizer implementation. When a candidate is safe, record why so peers skip it.
4. **Evidence-Backed Findings**: Call `record_finding` citing exact `file:line`, CWE/vulnerability class, severity, concrete trigger path, `artifact_id`, and minimal remediation patch.
