package cli

import (
	"context"
	"time"
)

// Results is what Wire hands the App, for tests.
var Results = results

// LimitChecks sets how long one of doctor's checks may take, until the returned func is called.
func LimitChecks(d time.Duration) (restore func()) {
	old := checkLimit
	checkLimit = d
	return func() { checkLimit = old }
}

// SetConnected replaces the check for whether an agent has Hexaship; nil puts the real one back.
func SetConnected(f func(context.Context, string) bool) {
	if f == nil {
		f = realConnected
	}
	connected = f
}

// SetDashboard replaces what "Open the dashboard now?" starts; the func returns the restore.
func SetDashboard(f func(ctx context.Context) (int, error)) (restore func()) {
	old := runDashboard
	runDashboard = func(ctx context.Context, _ *App) (int, error) { return f(ctx) }
	return func() { runDashboard = old }
}

// JSONIndent is what writes and shows the check settings.
var JSONIndent = jsonIndent

// SetPrepareSlow changes how long preparing the box may take and still count as already done; the func restores it.
func SetPrepareSlow(d time.Duration) (restore func()) {
	old := prepareSlow
	prepareSlow = d
	return func() { prepareSlow = old }
}

// SetHostLookup replaces the looking up of a host that is being allowed; the func restores it.
func SetHostLookup(f func(context.Context, string) error) (restore func()) {
	old := checkHostAddresses
	checkHostAddresses = f
	return func() { checkHostAddresses = old }
}
