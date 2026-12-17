//go:build testhook

package main

import "os"

// testScript is a test hook, only in builds made with -tags testhook: the path of
// a JavaScript file run on every page load (it keeps its own state).
func testScript() string { return os.Getenv("DATAHELMSMAN_DESKTOP_SCRIPT") }
