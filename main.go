// logtail — Colorized log viewer with regex filtering, JSON pretty-print, and real-time follow mode.
//
// Copyright (c) 2026 S-Tech Solutions — https://stech-sol.com
// SPDX-License-Identifier: MIT
// https://github.com/s-tech-labs/logtail · https://labs.stech-sol.com/tools/logtail

// Command logtail colours log lines by level, filters them with a regular
// expression and follows a file or stdin as it grows.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorBlue   = "\033[34m"
	colorGray   = "\033[90m"
	colorCyan   = "\033[36m"
	reset       = "\033[0m"
)

const (
	toolName    = "logtail"
	description = "Colorized log viewer with regex filtering, JSON pretty-print, and real-time follow mode."
)

// Version is the release version; the banner and help are built from it.
var Version = "v0.2.1"

var (
	levelRe = regexp.MustCompile(`(?i)\b(ERROR|FATAL|CRITICAL|WARN|WARNING|INFO|DEBUG|TRACE)\b`)
	// Object keys in indented JSON are the first token on their line.
	jsonKeyRe = regexp.MustCompile(`(?m)^([ \t]*)("(?:[^"\\]|\\.)*"):`)
)

// maxLineBytes bounds the memory used by one line; longer lines are split.
const maxLineBytes = 1 << 20

// pollInterval is how often a followed file is checked for new data.
var pollInterval = 250 * time.Millisecond

type stats struct {
	total    atomic.Int64
	matched  atomic.Int64
	filtered atomic.Int64
}

type viewer struct {
	filter *regexp.Regexp
	json   bool
	stats  stats
}

func colorForLevel(level string) string {
	upper := strings.ToUpper(level)
	switch upper {
	case "ERROR", "FATAL", "CRITICAL":
		return colorRed
	case "WARN", "WARNING":
		return colorYellow
	case "INFO":
		return colorBlue
	case "DEBUG":
		return colorGreen
	case "TRACE":
		return colorGray
	default:
		return reset
	}
}

func colorizedLevel(level string) string {
	c := colorForLevel(level)
	return fmt.Sprintf("%s%s%s", c, level, reset)
}

// prettyJSON indents a line that is a JSON object or array. Key order,
// numbers and string escapes are kept exactly as they were in the input.
func prettyJSON(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err != nil {
		return "", false
	}
	return buf.String(), true
}

func colorizeJSONKeys(pretty string) string {
	return jsonKeyRe.ReplaceAllString(pretty, "${1}"+colorCyan+"${2}"+reset+":")
}

// sanitize stops log content from driving the terminal: control characters
// (escape sequences, carriage returns, bells, C1 codes) and invalid UTF-8
// are shown as \xNN instead of being written raw. Tabs and newlines are kept.
func sanitize(s string) string {
	safe := true
	for _, r := range s {
		if r == utf8.RuneError || (unicode.IsControl(r) && r != '\t' && r != '\n') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\t' || r == '\n':
			b.WriteRune(r)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// processLine applies the filter and formatting to one input line. It
// reports false when the line is filtered out.
func (v *viewer) processLine(line string) (string, bool) {
	v.stats.total.Add(1)

	if v.filter != nil && !v.filter.MatchString(line) {
		v.stats.filtered.Add(1)
		return "", false
	}
	v.stats.matched.Add(1)

	if v.json {
		if pretty, ok := prettyJSON(line); ok {
			line = colorizeJSONKeys(sanitize(pretty))
			return levelRe.ReplaceAllStringFunc(line, colorizedLevel), true
		}
	}
	return levelRe.ReplaceAllStringFunc(sanitize(line), colorizedLevel), true
}

func trimEOL(b []byte) string {
	b = bytes.TrimSuffix(b, []byte("\n"))
	b = bytes.TrimSuffix(b, []byte("\r"))
	return string(b)
}

// readLines calls emit for every line read from r. At end of input it calls
// wait (when not nil) and carries on reading while wait returns true, which
// is how a file is followed as it grows. It stops when ctx is cancelled.
func readLines(ctx context.Context, r io.Reader, wait func() bool, emit func(string)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	for ctx.Err() == nil {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if err == nil {
			emit(trimEOL(line))
			line = line[:0]
			continue
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(line) >= maxLineBytes {
				emit(string(line))
				line = line[:0]
			}
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		if wait == nil || !wait() {
			break
		}
	}
	if len(line) > 0 {
		emit(trimEOL(line))
	}
	return nil
}

// followWait waits for a file to grow, like tail -f. If the file shrinks
// (truncated by log rotation) reading starts again from the beginning.
func followWait(ctx context.Context, f *os.File) func() bool {
	return func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pollInterval):
		}
		if pos, err := f.Seek(0, io.SeekCurrent); err == nil {
			if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() && fi.Size() < pos {
				_, _ = f.Seek(0, io.SeekStart)
			}
		}
		return true
	}
}

func printVersion(w io.Writer) {
	fmt.Fprintf(w, "==> S-Tech Labs / %s %s <==\n\n", toolName, Version)
	fmt.Fprintf(w, "  Description:  %s\n", description)
	fmt.Fprintf(w, "  Repo:         https://github.com/s-tech-labs/%s\n", toolName)
	fmt.Fprintln(w, "  License:      MIT")
	fmt.Fprintln(w, "  Copyright:    (c) 2026 S-Tech Solutions — https://stech-sol.com")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Part of S-Tech Labs — https://labs.stech-sol.com")
}

// helpText is printed by --help after the "logtail vX.Y.Z — ..." line.
const helpText = `
Usage:
  <COMMAND> | logtail [options]
  logtail [options] --file <FILE>

Options:
  -f, --file <FILE>      Read a file instead of stdin, following it as it grows
  -F, --filter <REGEX>   Only show lines matching this regular expression
  -i, --ignore-case      Make --filter case-insensitive
  -n, --no-follow        Read all input then exit (do not follow the file)
  -j, --json             Pretty-print JSON log lines
  -q, --quiet            Only show matching lines, no status
  -h, --help             Show this help and exit
  -V, --version          Show version and licence and exit

Examples:
  tail -f app.log | logtail
  logtail --file app.log --filter 'ERROR|timeout'
  journalctl -fu nginx | logtail --json
  logtail -f app.log -F 'payment failed' -i -n

Notes:
  Levels are coloured: ERROR red, WARN yellow, INFO blue, DEBUG green.
  Stop with Ctrl-C. A summary of processed, matched and filtered lines goes
  to stderr unless --quiet is given.

Exit status:
  0  Input ended, or stopped with Ctrl-C
  1  The file could not be opened or read
  2  Usage error (bad option or argument)

Manual: https://labs.stech-sol.com/tools/logtail
`

func printHelp(w io.Writer) {
	fmt.Fprintf(w, "%s %s — %s\n", toolName, Version, description)
	_, _ = io.WriteString(w, helpText)
}

// usageError reports a mistake on the command line and returns exit status 2.
func usageError(w io.Writer, format string, a ...any) int {
	fmt.Fprintf(w, "%s: %s\n", toolName, fmt.Sprintf(format, a...))
	fmt.Fprintf(w, "Run '%s --help' for usage.\n", toolName)
	return 2
}

// flagMessage restates an error from the flag package with the option
// spelt the way it is documented ("--long" or "-x").
func flagMessage(err error) string {
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag provided but not defined: -"); ok {
		return "unknown option " + optionName(name)
	}
	if name, ok := strings.CutPrefix(msg, "flag needs an argument: -"); ok {
		return "option " + optionName(name) + " needs a value"
	}
	if arg, ok := strings.CutPrefix(msg, "bad flag syntax: "); ok {
		return "invalid option " + arg
	}
	// The flag package words a rejected value in one of two ways:
	//   invalid value "x" for flag -name: detail
	//   invalid boolean value "x" for -name: detail
	for _, prefix := range []string{"invalid value ", "invalid boolean value "} {
		rest, ok := strings.CutPrefix(msg, prefix)
		if !ok {
			continue
		}
		value, qerr := strconv.QuotedPrefix(rest)
		if qerr != nil {
			break
		}
		rest, ok = strings.CutPrefix(rest[len(value):], " for ")
		if !ok {
			break
		}
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, "flag "), "-")
		name, detail, ok := strings.Cut(rest, ": ")
		if !ok {
			break
		}
		msg = "invalid value " + value + " for " + optionName(name)
		if detail != "parse error" {
			msg += ": " + detail
		}
		return msg
	}
	return msg
}

func optionName(name string) string {
	if len(name) == 1 {
		return "-" + name
	}
	return "--" + name
}

func printSummary(w io.Writer, st *stats) {
	fmt.Fprintf(w, "Processed: %d lines | Matched: %d | Filtered: %d\n", st.total.Load(), st.matched.Load(), st.filtered.Load())
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run executes the command line and returns the process exit code.
// Cancelling ctx (SIGINT) stops reading and prints the summary.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(toolName, flag.ContinueOnError)
	// run prints help and errors itself, in the house format.
	fs.SetOutput(io.Discard)
	var versionFlag bool
	fs.BoolVar(&versionFlag, "version", false, "Print version info and exit")
	fs.BoolVar(&versionFlag, "V", false, "Print version info and exit (shorthand)")
	var filePath string
	fs.StringVar(&filePath, "file", "", "Read from file instead of stdin (followed as it grows)")
	fs.StringVar(&filePath, "f", "", "Read from file instead of stdin (shorthand)")
	var filterStr string
	fs.StringVar(&filterStr, "filter", "", "Only show lines matching regex")
	fs.StringVar(&filterStr, "F", "", "Only show lines matching regex (shorthand)")
	var ignoreCase bool
	fs.BoolVar(&ignoreCase, "ignore-case", false, "Case-insensitive filter")
	fs.BoolVar(&ignoreCase, "i", false, "Case-insensitive filter (shorthand)")
	var noFollow bool
	fs.BoolVar(&noFollow, "no-follow", false, "Read all input and exit instead of following the file")
	fs.BoolVar(&noFollow, "n", false, "Read all input and exit (shorthand)")
	var jsonFlag bool
	fs.BoolVar(&jsonFlag, "json", false, "Pretty-print JSON log lines")
	fs.BoolVar(&jsonFlag, "j", false, "Pretty-print JSON log lines (shorthand)")
	var quiet bool
	fs.BoolVar(&quiet, "quiet", false, "Only show matching lines, no status")
	fs.BoolVar(&quiet, "q", false, "Only show matching lines, no status (shorthand)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(stdout)
			return 0
		}
		return usageError(stderr, "%s", flagMessage(err))
	}

	if versionFlag {
		printVersion(stdout)
		return 0
	}

	if fs.NArg() > 0 {
		return usageError(stderr, "unexpected argument %q (use --file to read a file)", fs.Arg(0))
	}

	v := &viewer{json: jsonFlag}
	if filterStr != "" {
		pattern := filterStr
		if ignoreCase {
			pattern = `(?i)` + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return usageError(stderr, "invalid --filter pattern: %v", err)
		}
		v.filter = re
	}

	input := stdin
	var wait func() bool
	if filePath != "" {
		f, err := os.Open(filePath)
		if err != nil {
			fmt.Fprintf(stderr, "Error opening file: %v\n", err)
			return 1
		}
		defer f.Close()
		input = f
		if !noFollow {
			wait = followWait(ctx, f)
		}
	}

	done := make(chan error, 1)
	go func() {
		done <- readLines(ctx, input, wait, func(line string) {
			if out, ok := v.processLine(line); ok {
				_, _ = io.WriteString(stdout, out+"\n")
			}
		})
	}()

	var readErr error
	select {
	case readErr = <-done:
	case <-ctx.Done():
		// A file reader stops promptly; stdin may be blocked in a read.
		if filePath != "" {
			select {
			case readErr = <-done:
			case <-time.After(time.Second):
			}
		}
	}

	if !quiet {
		printSummary(stderr, &v.stats)
	}
	if readErr != nil {
		fmt.Fprintf(stderr, "Error reading input: %v\n", readErr)
		return 1
	}
	return 0
}
