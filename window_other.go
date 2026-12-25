//go:build !darwin

package main

// Only the Mac app has its own window so far. Elsewhere the browser shows it.
func hasWindow() bool                 { return false }
func showWindow(string, string) error { return nil }
