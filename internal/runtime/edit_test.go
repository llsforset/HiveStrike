package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEditFileBasicBatchAndDiff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.py")
	orig := "def alpha():\n    return 1\n\ndef beta():\n    return 2\n\ndef gamma():\n    return 3\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewEditFileTool(dir)
	out, err := tool.Execute(context.Background(), `{
		"path": "app.py",
		"edits": [
			{"old_text": "def alpha():\n    return 1", "new_text": "def alpha():\n    return 10"},
			{"old_text": "def gamma():\n    return 3", "new_text": "def gamma():\n    return 30"}
		]
	}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Successfully replaced 2 block(s) in app.py") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if !strings.Contains(out, "-2     return 1") || !strings.Contains(out, "+2     return 10") {
		t.Fatalf("expected display diff with line numbers:\n%s", out)
	}

	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "def alpha():\n    return 10\n\ndef beta():\n    return 2\n\ndef gamma():\n    return 30\n"
	if string(gotBytes) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", string(gotBytes), want)
	}
}

func TestEditFilePreservesBOMAndCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "win.txt")
	orig := "\uFEFFline1\r\nline2\r\nline3\r\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewEditFileTool(dir)
	out, err := tool.Execute(context.Background(), `{"path":"win.txt","oldText":"line2","newText":"line2a\nline2b"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Successfully replaced 1 block(s)") {
		t.Fatalf("unexpected output: %s", out)
	}
	got, _ := os.ReadFile(path)
	want := "\uFEFFline1\r\nline2a\r\nline2b\r\nline3\r\n"
	if string(got) != want {
		t.Fatalf("BOM/CRLF not preserved:\ngot:  %q\nwant: %q", string(got), want)
	}
}

func TestEditFileFuzzyMatchPreservesUntouchedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.md")
	// Line 1 has untouched trailing spaces and smart quotes; line 2 is targeted via ASCII quotes/dash.
	orig := "Keep \u201cuntouched\u201d trailing   \nUse \u201csmart\u201d \u2014 dash  \nTail line\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewEditFileTool(dir)
	out, err := tool.Execute(context.Background(), `{"path":"doc.md","old_text":"Use \"smart\" - dash","new_text":"Use plain - dash"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Successfully replaced 1 block(s)") {
		t.Fatalf("expected fuzzy match to succeed: %s", out)
	}
	got, _ := os.ReadFile(path)
	want := "Keep \u201cuntouched\u201d trailing   \nUse plain - dash\nTail line\n"
	if string(got) != want {
		t.Fatalf("fuzzy edit should preserve untouched line bytes:\ngot:  %q\nwant: %q", string(got), want)
	}
}

func TestEditFileValidationAndEdgeCases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dup.txt")
	if err := os.WriteFile(path, []byte("foo\nbar\nfoo\nbaz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(dir)

	// Duplicate match rejected.
	out, err := tool.Execute(context.Background(), `{"path":"dup.txt","old_text":"foo","new_text":"qux"}`)
	if err != nil || !strings.Contains(out, "Found 2 occurrences") {
		t.Fatalf("expected duplicate occurrence error, got out=%q err=%v", out, err)
	}

	// Overlapping edits rejected.
	out, err = tool.Execute(context.Background(), `{"path":"dup.txt","edits":[{"old_text":"bar\nfoo","new_text":"x"},{"old_text":"foo\nbaz","new_text":"y"}]}`)
	if err != nil || !strings.Contains(out, "overlap") {
		t.Fatalf("expected overlap error, got out=%q err=%v", out, err)
	}

	// Stringified JSON edits (GLM/Opus quirk handled by Pi prepareEditArguments).
	out, err = tool.Execute(context.Background(), `{"path":"dup.txt","edits":"[{\"oldText\":\"bar\",\"newText\":\"BAR\"}]"}`)
	if err != nil || !strings.Contains(out, "Successfully replaced 1 block(s)") {
		t.Fatalf("expected stringified edits to succeed, got out=%q err=%v", out, err)
	}

	// No-op replacement rejected.
	out, err = tool.Execute(context.Background(), `{"path":"dup.txt","old_text":"BAR","new_text":"BAR"}`)
	if err != nil || !strings.Contains(out, "No changes made") {
		t.Fatalf("expected no-change error, got out=%q err=%v", out, err)
	}

	// Path jail enforced.
	out, err = tool.Execute(context.Background(), `{"path":"/etc/hosts","old_text":"a","new_text":"b"}`)
	if err != nil || !strings.Contains(out, "edit rejected") {
		t.Fatalf("expected path jail rejection, got out=%q err=%v", out, err)
	}
}

func TestEditFileConcurrentMutationQueue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.txt")
	if err := os.WriteFile(path, []byte("A=0\nB=0\nC=0\nD=0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(dir)
	keys := []string{"A", "B", "C", "D"}
	var wg sync.WaitGroup
	errs := make(chan string, len(keys))
	for _, k := range keys {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			out, err := tool.Execute(context.Background(), `{"path":"items.txt","old_text":"`+key+`=0","new_text":"`+key+`=1"}`)
			if err != nil || !strings.Contains(out, "Successfully replaced 1 block(s)") {
				errs <- key + ": " + out
			}
		}(k)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent edit failed: %s", msg)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "A=1\nB=1\nC=1\nD=1\n" {
		t.Fatalf("lost concurrent edit, got:\n%s", string(got))
	}
}
