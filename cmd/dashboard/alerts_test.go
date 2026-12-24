package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A rule on a metric nobody exports matches nothing and never fires.
func TestAlertsQueryExportedMetrics(t *testing.T) {
	declared := declaredMetrics(t)

	for _, r := range alertRules("asparges", true).Rules {
		metrics := metricsIn(r.Expr)
		require.NotEmpty(t, metrics, "no metric found in %s: %s", r.Alert, r.Expr)

		for _, metric := range metrics {
			requireExported(t, declared, r.Alert, metric)
		}
	}
}

// Whoever is paged opens the dashboard to see what fired.
func TestAlertsWatchChartedMetrics(t *testing.T) {
	_, m := emitted(t)

	charted := map[string]bool{}

	for _, p := range m.Panels {
		for _, target := range p.Targets {
			for _, metric := range metricsIn(target.Expr) {
				charted[metric] = true
			}
		}
	}

	for _, r := range alertRules("asparges", true).Rules {
		for _, metric := range metricsIn(r.Expr) {
			require.True(t, charted[metric], "%s watches %s, which no panel charts", r.Alert, metric)
		}
	}
}

// Unscoped, another host's series would answer for this one, or an absent()
// would see that host's gauge and stay quiet.
func TestAlertsSelectTheirJob(t *testing.T) {
	for _, r := range alertRules("asparges-beta", true).Rules {
		require.NotContains(t, r.Expr, "$job", r.Alert)

		for _, metric := range metricsIn(r.Expr) {
			all := regexp.MustCompile(`\b`+metric+`\b`).FindAllString(r.Expr, -1)
			require.Len(t, all, strings.Count(r.Expr, metric+`{job="asparges-beta"`),
				"%s selects %s without its job: %s", r.Alert, metric, r.Expr)
		}
	}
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
