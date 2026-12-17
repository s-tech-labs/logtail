// Tests for logtail: command line, help and version output, level colours, filtering, JSON pretty-printing, following files and terminal safety.
//
// Copyright (c) 2026 S-Tech Solutions — https://stech-sol.com
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer that is safe to read while run writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// runCLI runs the tool in-process with stdin as input, as the binary would.
func runCLI(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut syncBuffer
	code = run(context.Background(), args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func writeLog(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendLog(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func assertContains(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("output does not contain %q:\n%s", want, got)
		}
	}
}

func waitFor(t *testing.T, buf *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q, output so far:\n%s", want, buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// stripColor removes the ANSI colour codes logtail adds.
func stripColor(s string) string {
	for _, c := range []string{colorRed, colorGreen, colorYellow, colorBlue, colorGray, colorCyan, reset} {
		s = strings.ReplaceAll(s, c, "")
	}
	return s
}

const sampleLog = `2026-01-01T10:00:00Z INFO  server started on :8080
2026-01-01T10:00:01Z DEBUG loading config
2026-01-01T10:00:02Z WARN  slow query took 1200ms
2026-01-01T10:00:03Z ERROR upstream timeout after 30s
2026-01-01T10:00:04Z info  request served
`

// wantBanner is the exact output of logtail --version.
const wantBanner = `==> S-Tech Labs / logtail v0.2.1 <==

  Description:  Colorized log viewer with regex filtering, JSON pretty-print, and real-time follow mode.
  Repo:         https://github.com/s-tech-labs/logtail
  License:      MIT
  Copyright:    (c) 2026 S-Tech Solutions — https://stech-sol.com

  Part of S-Tech Labs — https://labs.stech-sol.com
`

// logtail --version (or -V) prints the licence banner and exits 0.
func TestVersionFlags(t *testing.T) {
	if Version != "v0.2.1" {
		t.Fatalf("Version = %q, want v0.2.1", Version)
	}
	for _, flag := range []string{"--version", "-V"} {
		code, out, errOut := runCLI(t, "", flag)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit code = %d, stderr = %q; want 0 and no stderr", flag, code, errOut)
		}
		if out != wantBanner {
			t.Errorf("%s printed:\n%s\nwant:\n%s", flag, out, wantBanner)
		}
	}
}

// logtail --help (or -h) lists every option with its short form, the examples
// from the website and the exit codes, in the house layout.
func TestHelpFlags(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		code, out, errOut := runCLI(t, "", flag)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit code = %d, stderr = %q; want 0 and no stderr", flag, code, errOut)
		}
		first := "logtail v0.2.1 — Colorized log viewer with regex filtering, JSON pretty-print, and real-time follow mode.\n\n"
		if !strings.HasPrefix(out, first) {
			t.Errorf("%s: help does not start with %q:\n%s", flag, first, out)
		}
		for _, want := range []string{
			"\nUsage:\n  ",
			"\nOptions:\n",
			"\n  -V, --version ",
			"\n  -f, --file ",
			"\n  -F, --filter ",
			"\n  -i, --ignore-case ",
			"\n  -n, --no-follow ",
			"\n  -j, --json ",
			"\n  -q, --quiet ",
			"\n  -h, --help ",
			"\nExamples:\n",
			"\n  tail -f app.log | logtail\n",
			"\n  logtail --file app.log --filter 'ERROR|timeout'\n",
			"\n  journalctl -fu nginx | logtail --json\n",
			"\nExit status:\n",
			"\n  2  Usage error (bad option or argument)\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: help does not contain %q:\n%s", flag, want, out)
			}
		}
		last := 0
		for _, section := range []string{"\nUsage:\n", "\nOptions:\n", "\nExamples:\n", "\nExit status:\n", "\nManual: "} {
			i := strings.Index(out, section)
			if i < last {
				t.Errorf("%s: section %q is missing or out of order", flag, strings.TrimSpace(section))
			}
			last = i
		}
		if !strings.HasSuffix(out, "\n\nManual: https://labs.stech-sol.com/tools/logtail\n") {
			t.Errorf("%s: help does not end with the Manual line:\n%s", flag, out)
		}
	}
}

// Mistakes on the command line print "logtail: <message>" and a hint on
// stderr, nothing on stdout, and exit 2.
func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "unknown option --nope"},
		{[]string{"-x"}, "unknown option -x"},
		{[]string{"-F"}, "option -F needs a value"},
		{[]string{"--file"}, "option --file needs a value"},
		{[]string{"--json=yes"}, `invalid value "yes" for --json`},
		{[]string{"--filter", "ERROR("}, "invalid --filter pattern: "},
		{[]string{"app.log"}, `unexpected argument "app.log" (use --file to read a file)`},
	} {
		code, out, errOut := runCLI(t, "", tc.args...)
		if code != 2 {
			t.Errorf("%q: exit code = %d, want 2", tc.args, code)
		}
		if out != "" {
			t.Errorf("%q: unexpected stdout %q", tc.args, out)
		}
		want := "logtail: " + tc.want
		if !strings.HasPrefix(errOut, want) || !strings.HasSuffix(errOut, "\nRun 'logtail --help' for usage.\n") {
			t.Errorf("%q: stderr = %q, want %q and the --help hint", tc.args, errOut, want)
		}
	}
}

// flagMessage words the flag package's errors with the documented spelling.
func TestFlagMessage(t *testing.T) {
	for in, want := range map[string]string{
		"flag provided but not defined: -nope":                 "unknown option --nope",
		"flag provided but not defined: -n":                    "unknown option -n",
		"flag needs an argument: -x":                           "option -x needs a value",
		"bad flag syntax: ---x":                                "invalid option ---x",
		`invalid value "x" for flag -count: parse error`:       `invalid value "x" for --count`,
		`invalid value "9e99" for flag -n: value out of range`: `invalid value "9e99" for -n: value out of range`,
		`invalid boolean value "2" for -q: parse error`:        `invalid value "2" for -q`,
		`invalid value "a: for flag -b" for flag -c: bad`:      `invalid value "a: for flag -b" for -c: bad`,
		"something else":                                       "something else",
	} {
		if got := flagMessage(errors.New(in)); got != want {
			t.Errorf("flagMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

// tail -f app.log | logtail
func TestStdinColorsLevelsAndPrintsSummary(t *testing.T) {
	code, out, errOut := runCLI(t, sampleLog)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errOut)
	}
	assertContains(t, out,
		colorBlue+"INFO"+reset+"  server started",
		colorGreen+"DEBUG"+reset+" loading config",
		colorYellow+"WARN"+reset+"  slow query",
		colorRed+"ERROR"+reset+" upstream timeout",
		colorBlue+"info"+reset+"  request served",
	)
	if got := stripColor(out); got != sampleLog {
		t.Errorf("text changed:\n%q\nwant\n%q", got, sampleLog)
	}
	assertContains(t, errOut, "Processed: 5 lines | Matched: 5 | Filtered: 0")
}

// logtail --file app.log --filter 'ERROR|timeout' --no-follow
func TestFileWithFilter(t *testing.T) {
	path := writeLog(t, sampleLog)
	code, out, errOut := runCLI(t, "", "--file", path, "--filter", "ERROR|slow", "--no-follow")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(stripColor(out)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "slow query") || !strings.Contains(lines[1], "upstream timeout") {
		t.Errorf("filtered lines = %q", lines)
	}
	assertContains(t, errOut, "Processed: 5 lines | Matched: 2 | Filtered: 3")
}

// logtail -f app.log -F info -i -n
func TestShortFlagsAndIgnoreCase(t *testing.T) {
	path := writeLog(t, sampleLog)

	_, out, errOut := runCLI(t, "", "-f", path, "-F", "info", "-n")
	if got := strings.Count(out, "\n"); got != 1 {
		t.Errorf("case-sensitive filter matched %d lines, want 1:\n%s", got, out)
	}
	assertContains(t, errOut, "Matched: 1 | Filtered: 4")

	_, out, errOut = runCLI(t, "", "-f", path, "-F", "info", "-i", "-n")
	if got := strings.Count(out, "\n"); got != 2 {
		t.Errorf("-i matched %d lines, want 2:\n%s", got, out)
	}
	assertContains(t, errOut, "Matched: 2 | Filtered: 3")

	_, _, errOut = runCLI(t, sampleLog, "--filter", "INFO", "--ignore-case")
	assertContains(t, errOut, "Matched: 2 | Filtered: 3")
}

func TestMissingFile(t *testing.T) {
	code, _, errOut := runCLI(t, "", "--file", filepath.Join(t.TempDir(), "nope.log"), "-n")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	assertContains(t, errOut, "Error opening file")
}

// journalctl -fu nginx | logtail --json
func TestJSONPrettyPrint(t *testing.T) {
	in := `{"level":"error","msg":"a<b & c","id":12345678901234567890,"ctx":{"user":"x"}}` + "\n" +
		"plain text line\n"
	code, out, errOut := runCLI(t, in, "--json")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errOut)
	}
	want := `{
  "level": "error",
  "msg": "a<b & c",
  "id": 12345678901234567890,
  "ctx": {
    "user": "x"
  }
}
plain text line
`
	if got := stripColor(out); got != want {
		t.Errorf("pretty JSON =\n%s\nwant\n%s", got, want)
	}
	assertContains(t, out, colorCyan+`"level"`+reset+":", colorCyan+`"user"`+reset+":", colorRed+"error"+reset)
}

func TestShortJSONFlagLeavesInvalidJSONAlone(t *testing.T) {
	in := "{not json}\n[1, 2\n"
	_, out, _ := runCLI(t, in, "-j")
	if got := stripColor(out); got != in {
		t.Errorf("got %q, want %q", got, in)
	}
}

// logtail --quiet / -q prints matching lines only, with no summary.
func TestQuietFlags(t *testing.T) {
	for _, flag := range []string{"--quiet", "-q"} {
		code, out, errOut := runCLI(t, sampleLog, flag, "-F", "ERROR")
		if code != 0 {
			t.Fatalf("%s: exit code = %d", flag, code)
		}
		if errOut != "" {
			t.Errorf("%s: expected no status output, got %q", flag, errOut)
		}
		assertContains(t, out, "upstream timeout")
	}
}

// logtail --file app.log follows the file as it grows, like tail -f, until
// interrupted (SIGINT cancels the context), then prints the summary.
func TestFileIsFollowedUntilInterrupted(t *testing.T) {
	old := pollInterval
	pollInterval = 10 * time.Millisecond
	defer func() { pollInterval = old }()

	path := writeLog(t, "INFO first\n")
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut syncBuffer
	codeCh := make(chan int, 1)
	go func() { codeCh <- run(ctx, []string{"--file", path}, strings.NewReader(""), &out, &errOut) }()

	waitFor(t, &out, "first")
	appendLog(t, path, "ERROR second\nWARN par")
	waitFor(t, &out, "second")
	appendLog(t, path, "tial line\n")
	waitFor(t, &out, "partial line")

	// Truncation (copytruncate log rotation) restarts from the top.
	if err := os.WriteFile(path, []byte("INFO after rotate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &out, "after rotate")

	cancel()
	select {
	case code := <-codeCh:
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after interrupt")
	}
	assertContains(t, stripColor(out.String()), "INFO first\nERROR second\nWARN partial line\nINFO after rotate\n")
	assertContains(t, errOut.String(), "Processed: 4 lines | Matched: 4 | Filtered: 0")
}

// Interrupting while stdin is still open prints the summary and exits 0.
func TestInterruptWhileReadingStdin(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut syncBuffer
	codeCh := make(chan int, 1)
	go func() { codeCh <- run(ctx, []string{"-F", "ERROR"}, pr, &out, &errOut) }()

	if _, err := io.WriteString(pw, "INFO a\nINFO c\nERROR b\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, &out, "ERROR"+reset+" b") // the last line has been handled

	cancel()
	select {
	case code := <-codeCh:
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after interrupt")
	}
	assertContains(t, errOut.String(), "Processed: 3 lines | Matched: 1 | Filtered: 2")
}

func TestQuietInterruptPrintsNoSummary(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut syncBuffer
	if code := run(ctx, []string{"-q"}, pr, &out, &errOut); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if errOut.String() != "" {
		t.Errorf("expected no summary with -q, got %q", errOut.String())
	}
}

func TestTerminalEscapesAreNeutralised(t *testing.T) {
	in := "INFO title \x1b]0;pwned\x07 clear \x1b[2J cr\rover c1\u009b31m bad\xff\n"
	_, out, _ := runCLI(t, in)
	got := stripColor(out)
	want := `INFO title \x1b]0;pwned\x07 clear \x1b[2J cr\x0dover c1\x9b31m bad\xff` + "\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if strings.Count(out, "\x1b") != 2 { // only logtail's own colour codes
		t.Errorf("raw escape characters reached the output: %q", out)
	}
}

func TestCRLFAndMissingFinalNewline(t *testing.T) {
	_, out, errOut := runCLI(t, "one\r\ntwo")
	if out != "one\ntwo\n" {
		t.Errorf("got %q", out)
	}
	assertContains(t, errOut, "Processed: 2 lines")
}

func TestLongLines(t *testing.T) {
	long := strings.Repeat("x", 200<<10) // longer than bufio.Scanner's 64 KiB default
	_, out, errOut := runCLI(t, long+"\nshort\n")
	if out != long+"\nshort\n" {
		t.Errorf("long line was not passed through intact (len %d)", len(out))
	}
	assertContains(t, errOut, "Processed: 2 lines")

	huge := strings.Repeat("y", maxLineBytes+10)
	_, _, errOut = runCLI(t, huge+"\n")
	assertContains(t, errOut, "Processed: 2 lines") // split at maxLineBytes
}

func TestColorForLevel(t *testing.T) {
	tests := map[string]string{
		"ERROR": colorRed, "fatal": colorRed, "Critical": colorRed,
		"WARN": colorYellow, "warning": colorYellow,
		"INFO": colorBlue, "DEBUG": colorGreen, "TRACE": colorGray,
		"OTHER": reset,
	}
	for level, want := range tests {
		if got := colorForLevel(level); got != want {
			t.Errorf("colorForLevel(%q) = %q, want %q", level, got, want)
		}
	}
	if got := colorizedLevel("WARN"); got != colorYellow+"WARN"+reset {
		t.Errorf("colorizedLevel(WARN) = %q", got)
	}
}

func TestLevelsMatchWholeWordsOnly(t *testing.T) {
	_, out, _ := runCLI(t, "INFORMATION errors debugger\n")
	if out != "INFORMATION errors debugger\n" {
		t.Errorf("partial words were coloured: %q", out)
	}
}
