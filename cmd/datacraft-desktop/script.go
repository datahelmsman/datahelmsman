//go:build !testhook

package main

// testScript is empty in release builds: a window that runs a script named
// by the environment is a way to run code in the user's session.
func testScript() string { return "" }
