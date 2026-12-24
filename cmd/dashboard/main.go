// Command dashboard prints the asparges Grafana dashboard as JSON, for
// file-based provisioning, or with -alerts the Prometheus alert rules for one
// host's scrape job. It exits non-zero when the dashboard does not validate,
// so the Nix derivation that runs it fails instead of shipping it.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	alerts := flag.String("alerts", "", "print the alert rules for this scrape job instead of the dashboard")
	calendar := flag.Bool("calendar", false, "with -alerts, add the booking calendar's rules; its metrics exist only where calendarURL is set")
	flag.Parse()

	var err error

	switch {
	case *alerts != "":
		err = runAlerts(os.Stdout, *alerts, *calendar)
	case *calendar:
		err = errors.New("-calendar needs -alerts")
	default:
		err = run(os.Stdout)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "dashboard:", err)
		os.Exit(1)
	}
}

func run(w io.Writer) error {
	d, err := buildDashboard()
	if err != nil {
		return fmt.Errorf("build dashboard: %w", err)
	}

	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal dashboard: %w", err)
	}

	_, err = w.Write(append(b, '\n'))
	if err != nil {
		return fmt.Errorf("write dashboard: %w", err)
	}

	return nil
}
