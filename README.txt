logtail 0.2.1
Colorized log viewer with regex filtering, JSON pretty-print, and real-time
follow mode.

A terminal log viewer that colour-codes lines by log level (ERROR in red, WARN
in yellow, INFO in blue, DEBUG in green) and supports regex filtering with
case-insensitive mode. Detects and pretty-prints JSON log lines with coloured
keys. Follows stdin or a file in real time like tail -f. Prints a summary on
exit showing total, matched, and filtered line counts. Clean SIGINT handling.

  Version:   0.2.1
  Language:  Go
  Platform:  Linux x86-64 (static binary)
  Licence:   MIT
  Manual:    https://labs.stech-sol.com/tools/logtail
  Source:    https://github.com/s-tech-labs/logtail

FEATURES
  - Colour-coded log levels: ERROR/WARN/INFO/DEBUG/TRACE
  - Regex filtering with case-insensitive mode
  - JSON auto-detection with coloured pretty-print
  - Follows stdin, or a file like tail -f (--no-follow reads once and exits)
  - SIGINT summary: total matched filtered lines

INSTALL
  curl -LO https://labs.stech-sol.com/downloads/logtail/0.2.1/logtail_linux_amd64
  chmod +x logtail_linux_amd64
  sudo mv logtail_linux_amd64 /usr/local/bin/logtail

  Check the download against the published SHA-256 checksums:
    curl -LO https://labs.stech-sol.com/downloads/logtail/0.2.1/logtail_0.2.1_checksums.txt
    sha256sum --check --ignore-missing logtail_0.2.1_checksums.txt

USAGE
  logtail v0.2.1 — Colorized log viewer with regex filtering, JSON pretty-print, and real-time follow mode.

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

REQUIREMENTS
  - None for the binary. Building needs Go 1.22 or newer; no third-party
    modules.
  - Dependencies: stdlib only — bufio, regexp, encoding/json, os/signal

BUILD FROM SOURCE
  git clone https://github.com/s-tech-labs/logtail.git
  cd logtail
  CGO_ENABLED=0 go build -trimpath -o logtail .
  ./logtail --version

TEST
  go test ./...

LICENCE
  MIT. Copyright (c) 2026 S-Tech Solutions. See LICENSE.

---
Part of S-Tech Labs (https://labs.stech-sol.com), the open source side of
S-Tech Solutions (https://stech-sol.com). For work bigger than a small tool,
Corporate IO (https://corporate-io.com) is S-Tech's custom software house.
