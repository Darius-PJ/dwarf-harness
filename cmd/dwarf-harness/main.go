// Command dwarf-harness starts or attaches to the colony's detached Core host
// and serves a terminal view in plain or log format. Positional setup commands
// review and apply explicit owner operations. Managed hosts load ledger
// configuration; legacy hosts use the owner's explicit --settings file.
package main

import (
	"io"
	"os"
	"os/signal"

	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
)

func main() {
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, interrupts))
}

func run(args []string, stdin *os.File, stdout io.Writer, interrupts <-chan os.Signal) int {
	invocation, err := chooseRole(args)
	if err == errTerminalFormat {
		_, _ = io.WriteString(stdout, "DwarfHarness: Use --terminal-format=plain or --terminal-format=log only for a terminal, --attach, --host --no-terminal or --shutdown.\n")
		return 2
	}
	if err != nil {
		return writeSetupFailure(stdout, false, commandFailure("review_invalid", "command", "--colony-dir", setup.Target{Kind: "colony"}), 2)
	}
	if len(invocation.command) != 0 {
		return runSetup(invocation.colony, invocation.settingsSupplied, invocation.command, stdout)
	}
	switch invocation.role {
	case "host":
		return bootstrapHost(invocation, stdout)
	case "shutdown":
		return host.Shutdown(invocation.colony, stdout, invocation.format)
	case "child":
		return hostChild(invocation, interrupts)
	case "attach":
		return runView(invocation, stdin, stdout, interrupts)
	}
	if code := bootstrapHost(invocation, stdout); code != 0 {
		return code
	}
	return runView(invocation, stdin, stdout, interrupts)
}
