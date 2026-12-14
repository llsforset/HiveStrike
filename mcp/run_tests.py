#!/usr/bin/env python3
"""Runs the tests of the three MCP servers without pytest.

Each test module holds plain functions named test_*. A test that asks for
tmp_path gets a fresh directory, the way pytest would supply one.
"""
import importlib.util
import inspect
import pathlib
import sys
import tempfile
import traceback


def main() -> int:
    here = pathlib.Path(__file__).resolve().parent
    failed = 0
    for server in sorted(p for p in here.iterdir() if p.is_dir() and (p / "test_server.py").exists()):
        # Every server has a module with the same name. Each one is loaded
        # from its own file, or the first would stand in for all three.
        sys.path.insert(0, str(server))
        try:
            spec = importlib.util.spec_from_file_location(f"{server.name}_test_server", server / "test_server.py")
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
        finally:
            sys.path.remove(str(server))
        tests = [n for n in dir(module) if n.startswith("test_")]
        if not tests:
            print(f"{server.name}: no tests")
            failed += 1
        for name in tests:
            fn = getattr(module, name)
            args = [pathlib.Path(tempfile.mkdtemp(prefix=f"{server.name}-"))] if inspect.signature(fn).parameters else []
            try:
                fn(*args)
                print(f"PASS {server.name} {name}")
            except Exception:
                failed += 1
                print(f"FAIL {server.name} {name}")
                traceback.print_exc()
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
