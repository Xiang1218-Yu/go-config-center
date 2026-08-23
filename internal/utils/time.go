package utils

import "time"

// Now returns the current wall-clock time. It exists as a single helper so
// call sites are uniform and a future test seam can inject a clock.
func Now() time.Time { return time.Now() }

// FormatTime renders a time as RFC3339 for stable serialization on disk.
func FormatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }
