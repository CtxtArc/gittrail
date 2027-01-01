package main

import (
	"fmt"
	"os"
	"strings"
)

// color is on only in a terminal, and off when NO_COLOR is set.
var color = os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && isTerminal(os.Stdout) && isTerminal(os.Stderr)

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func paint(code, s string) string {
	if !color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func red(s string) string      { return paint("1;31", s) }
func green(s string) string    { return paint("1;32", s) }
func yellow(s string) string   { return paint("1;33", s) }
func cyan(s string) string     { return paint("36", s) }
func boldCyan(s string) string { return paint("1;36", s) }
func dim(s string) string      { return paint("2", s) }

// level colors the priority of a fix.
func level(s string) string {
	switch s {
	case "high":
		return red(s)
	case "medium":
		return yellow(s)
	case "check":
		return boldCyan(s)
	}
	return dim(s)
}

const art = ` ██████╗ ██╗████████╗████████╗██████╗  █████╗ ██╗██╗
██╔════╝ ██║╚══██╔══╝╚══██╔══╝██╔══██╗██╔══██╗██║██║
██║  ███╗██║   ██║      ██║   ██████╔╝███████║██║██║
██║   ██║██║   ██║      ██║   ██╔══██╗██╔══██║██║██║
╚██████╔╝██║   ██║      ██║   ██║  ██║██║  ██║██║███████╗
 ╚═════╝ ╚═╝   ╚═╝      ╚═╝   ╚═╝  ╚═╝╚═╝  ╚═╝╚═╝╚══════╝`

// banner goes to stderr, so piped output stays clean.
func banner() {
	for _, line := range strings.Split(art, "\n") {
		fmt.Fprintln(os.Stderr, green(line))
	}
	fmt.Fprintf(os.Stderr, "  %s  %s  by %s\n\n", boldCyan("gittrail"), cyan("see and clean your public Git trail"), boldCyan("CtxtArc"))
}
