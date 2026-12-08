//go:build e2e

package main

// Builds with -tags e2e let another process drive the app over the socket
// that MYGO_AUTOMATION names, as scripts/e2e-smoke.sh and agents do. Release
// builds leave it out.
import _ "github.com/egoist/mygo/plugins/automation"
