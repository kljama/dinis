// The tools of CI that are not part of Go: staticcheck and govulncheck.
// This directory is a module of its own, so the module of DINIS has no dependency.
// Run a tool from the root directory of the repository:
//
//	go tool -modfile=tools/go.mod staticcheck ./...
//	go tool -modfile=tools/go.mod govulncheck ./...
//
// Dependabot updates the versions.
//
// CI does not download another Go release for the tools (GOTOOLCHAIN=local
// on the runner). If the go line below is above the Go release of CI, the
// tools do not start there: "tools/go.mod requires go >= ...". CI has the
// newest release of the Go line of the Dockerfile, so update the Dockerfile
// first.
module dinis/tools

go 1.26.5

tool (
	golang.org/x/vuln/cmd/govulncheck
	honnef.co/go/tools/cmd/staticcheck
)

require (
	github.com/BurntSushi/toml v1.4.1-0.20240526193622-a339e1f7089c // indirect
	golang.org/x/exp/typeparams v0.0.0-20231108232855-2478ac86f678 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/telemetry v0.0.0-20261209163622-71384a4e5764 // indirect
	golang.org/x/tools v0.54.0 // indirect
	golang.org/x/vuln v1.11.0 // indirect
	honnef.co/go/tools v0.8.2 // indirect
)
