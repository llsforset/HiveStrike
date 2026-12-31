---
name: binary-reverse-pwn
description: Structured binary reverse-engineering and exploitation workflow using r2ghidra/re-mcp, gdb-mcp, compiler optimization checks, and offline solver scripts.
task_kinds:
  - ctf
  - pentest
  - audit
---
# Binary Reverse Engineering & PWN SOP

1. **Static Triage First**: Inspect `file`, `checksec`, sections, imports, strings, and entry/main decompilation via `re-mcp` (`re_list_functions`, `re_decompile`, `re_strings_and_sections`) before blind patching or brute forcing.
2. **Watch for Compiler Optimizations**: If a custom VM or routine loads buffers/keys yet drops intermediate values (dead-code elimination under `-O2`), inspect `.rodata`/`.data` tables and write a fast offline Python/C solver instead of repeatedly patching `.text`. Always exhaust lightweight 8-bit operations (XOR/ADD/SUB/ROL/ROR/index combinations) across ALL embedded constants and string keys from `main`/`.rodata` paired with every `.data` table FIRST before escalating to heavier block ciphers (TEA/XTEA/Speck/Simon/S-box/RC4).
3. **Dynamic Verification**: Use `gdb-mcp` snapshots and `py_repl` (`pwntools`/`z3`/`angr`) to verify exact buffer offsets, libc leaks, and key constraints locally, then run the verified exploit cleanly against the live remote target.
4. **Surgical Script Iteration**: Save reusable exploit scripts in the workspace (e.g. `solve.py`) and refine offsets/payloads incrementally with `edit_file`.
