module dinis

// The oldest release of Go for DINIS. CI runs govulncheck with this release
// (the step "Known Vulnerabilities with the Oldest Go Release of go.mod").
// Raise the line when that step finds a vulnerability, and change the
// release in the section "Prerequisites" of README.md (CI compares the two).
// The workflow go-line.yml opens a pull request for this. By hand:
// scripts/go-line.sh set RELEASE
// With an older Go (1.21 and later), the go command gets this release first,
// or it stops (GOTOOLCHAIN=local, as in the Go images of Docker).
go 1.27.5
