package main

import (
	"slices"
	"testing"

	"github.com/kradalby/kra/promrules"
	"github.com/stretchr/testify/require"
)

var allRules = slices.Concat(imageRules, calendarRules)

// A rule on a metric nobody exports, or one without its job, never fires right.
func TestAlertsQueryExportedMetrics(t *testing.T) {
	promrules.Check(t, declaredMetrics(t), allRules)
}

// Whoever is paged opens the dashboard to see what fired.
func TestAlertsWatchChartedMetrics(t *testing.T) {
	_, m := emitted(t)

	var exprs []string

	for _, p := range m.Panels {
		for _, target := range p.Targets {
			exprs = append(exprs, target.Expr)
		}
	}

	promrules.Charted(t, exprs, allRules)
}

// The calendar's gauges exist only where calendarURL is set; elsewhere its
// canary would page for ever.
func TestCalendarRulesOnlyWithCalendar(t *testing.T) {
	without := alertRules("asparges", false).Rules
	with := alertRules("asparges", true).Rules

	require.Greater(t, len(with), len(without))

	for _, r := range without {
		require.NotContains(t, r.Expr, "asparges_calendar_", r.Alert)
	}
}
