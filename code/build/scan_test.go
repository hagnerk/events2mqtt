package build

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const scanScript = "scan-vulnerabilities.sh"

// A report in the text format of govulncheck. The module entry of the second
// vulnerability has no trace: the program does not call it.
const vulnerableReport = `=== Symbol Results ===

Vulnerability #1: GO-2026-0001
    A first title
  More info: https://pkg.go.dev/vuln/GO-2026-0001
  Standard library
    Found in: net/http@go1.27.2
    Fixed in: net/http@go1.27.5
    Example traces found:
      #1: internal/mqtt/mqtt.go:349:19: mqtt.Client.Connect calls http.Request.Write

Vulnerability #2: GO-2026-0002
    A second title
  More info: https://pkg.go.dev/vuln/GO-2026-0002
  Module: golang.org/x/net
    Found in: golang.org/x/net@v0.44.0
    Fixed in: golang.org/x/net@v0.64.0

  Standard library
    Found in: encoding/json@go1.27.2
    Fixed in: N/A
    Example traces found:
      #1: internal/store/store.go:153:22: store.Marshal calls json.Marshal

Your code is affected by 2 vulnerabilities from the Go standard library.

=== Package Results ===

Vulnerability #1: GO-2026-0003
    Not called
  Standard library
    Found in: mime/multipart@go1.27.2
    Fixed in: mime/multipart@go1.27.5
`

const armReport = `=== Symbol Results ===

Vulnerability #1: GO-2026-0004
    Only on ARM
  Module: example.com/arm
    Found in: example.com/arm@v1.0.0
    Fixed in: example.com/arm@v1.0.1
    Example traces found:
      #1: main.go:1:1: main.main calls arm.Do
`

// fakeGo stands for the go command. Under +auto, its version is the one of the
// toolchain line of ./go.mod. Under local, it is the one of the command itself:
// FAKE_LOCAL, or 1.26.0, for the go of the PATH, and the selected version for the
// go of GOROOT. The govulncheck that it installs refuses, as the real one, a go
// command of another version than the selected one. It prints the report of its
// platform, or else the common one, and exits with the status written next to it.
const fakeGo = `#!/bin/sh
case "$1 $2" in
'env GOVERSION')
	[ -z "$FAKE_GOVERSION" ] || { echo "$FAKE_GOVERSION"; exit 0; }
	version=$GOTOOLCHAIN
	case $version in
	local) version=${FAKE_LOCAL:-go1.26.0} ;;
	*+auto)
		version=${version%+auto}
		line=$(sed -n 's/^toolchain //p' go.mod 2>/dev/null)
		version=${line:-$version}
		;;
	esac
	echo "$version"
	;;
'env GOROOT')
	[ -z "$FAKE_GOROOT" ] || { echo "$FAKE_GOROOT"; exit 0; }
	goroot=$FAKE/goroot/$GOTOOLCHAIN
	mkdir -p "$goroot/bin"
	printf '#!/bin/sh\nFAKE_LOCAL=%s exec "%s" "$@"\n' "$GOTOOLCHAIN" "$0" >"$goroot/bin/go"
	chmod +x "$goroot/bin/go"
	echo "$goroot"
	;;
install*)
	[ -z "$GOOS$GOARCH" ] || { echo 'cross install' >&2; exit 1; }
	[ ! -f "$FAKE/no-network" ] || { echo 'no network' >&2; exit 1; }
	cat >"$GOBIN/govulncheck" <<'SCAN'
#!/bin/sh
platform=$GOOS-$GOARCH$GOARM
echo "$platform $CGO_ENABLED $GOTOOLCHAIN $*" >>"$FAKE/calls"
pwd -P >>"$FAKE/dirs"
local=$(GOTOOLCHAIN=local go env GOVERSION)
[ "$local" = "$GOTOOLCHAIN" ] || { echo "$GOTOOLCHAIN is checked as $local"; exit 1; }
[ -f "$FAKE/$platform" ] || platform=common
cat "$FAKE/$platform"
exit "$(cat "$FAKE/$platform.status")"
SCAN
	chmod +x "$GOBIN/govulncheck"
	;;
*)
	echo "unexpected go $*" >&2
	exit 1
	;;
esac
`

// exitStatus returns the exit status of a command that ran.
func exitStatus(t *testing.T, err error) int {
	t.Helper()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	t.Fatal(err)
	return -1
}

// write creates a file, and the directories that lead to it.
func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

type report struct {
	text, status string
}

// goMod returns a go.mod whose toolchain line names the given Go version.
func goMod(version string) string {
	return "module example.com/m\n\ngo 1.26.0\n\ntoolchain go" + version + "\n"
}

// scan runs the script on a module whose go.mod names Go 1.27.2, with a fake
// go that serves the reports, keyed by "common" or "<GOOS>-<GOARCH><GOARM>".
func scan(t *testing.T, reports map[string]report, env ...string) (stdout, stderr, calls string, status int) {
	t.Helper()
	// The script is read here so that the test cache notices its changes.
	content := read(t, scanScript)
	root, fake := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "code", "build", scanScript), content, 0o755)
	write(t, filepath.Join(root, "code", "go.mod"), goMod("1.27.2"), 0o644)
	write(t, filepath.Join(fake, "go"), fakeGo, 0o755)
	for name, report := range reports {
		write(t, filepath.Join(fake, name), report.text, 0o644)
		write(t, filepath.Join(fake, name+".status"), report.status, 0o644)
	}
	env = append([]string{
		"PATH=" + fake + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE=" + fake, "FAKE_GOVERSION=", "FAKE_GOROOT=", "FAKE_LOCAL=", "GO_VERSION=", "GOOS=", "GOARCH=", "GOARM=",
	}, env...)
	stdout, stderr, err := run(t, filepath.Join(root, "code", "build", scanScript), env...)
	data, _ := os.ReadFile(filepath.Join(fake, "calls"))
	return stdout, stderr, string(data), exitStatus(t, err)
}

func TestScanModuleDirectory(t *testing.T) {
	content := read(t, scanScript)
	root, fake, other := t.TempDir(), t.TempDir(), t.TempDir()
	script := filepath.Join(root, "code", "build", scanScript)
	write(t, script, content, 0o755)
	write(t, filepath.Join(fake, "go"), fakeGo, 0o755)
	write(t, filepath.Join(fake, "common"), "", 0o644)
	write(t, filepath.Join(fake, "common.status"), "0", 0o644)
	for dir, version := range map[string]string{root: "1.27.2", other: "1.27.9"} {
		write(t, filepath.Join(dir, "code", "go.mod"), goMod(version), 0o644)
	}
	tests := []struct {
		name, module, version string
		args                  []string
	}{
		{"default", filepath.Join(root, "code"), "go1.27.2", nil},
		{"given", filepath.Join(other, "code"), "go1.27.9", []string{filepath.Join(other, "code")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range []string{"calls", "dirs"} {
				write(t, filepath.Join(fake, name), "", 0o644)
			}
			cmd := exec.Command("sh", append([]string{script}, test.args...)...)
			cmd.Env = append(os.Environ(),
				"PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"),
				"FAKE="+fake, "FAKE_GOVERSION=", "GO_VERSION=")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			module, err := filepath.EvalSymlinks(test.module)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := read(t, filepath.Join(fake, "dirs")), strings.Repeat(module+"\n", 4); got != want {
				t.Errorf("directories = %q, want %q", got, want)
			}
			if calls := read(t, filepath.Join(fake, "calls")); !strings.Contains(calls, " "+test.version+" ") {
				t.Errorf("calls lack %s: %s", test.version, calls)
			}
		})
	}
}

func TestScanClean(t *testing.T) {
	stdout, stderr, calls, status := scan(t, map[string]report{"common": {"No vulnerabilities found.\n", "0"}})
	if status != 0 || stdout != "" {
		t.Fatalf("status = %d, stdout = %q, stderr = %s", status, stdout, stderr)
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "linux-arm7", "darwin-arm64"} {
		if want := platform + " 0 go1.27.2 ./cmd/events2mqtt\n"; !strings.Contains(calls, want) {
			t.Errorf("calls lack %q: %s", want, calls)
		}
	}
	if got := strings.Count(calls, "\n"); got != 4 {
		t.Errorf("got %d scans, want 4", got)
	}
}

func TestScanGoVersionFromEnvironment(t *testing.T) {
	// The go.mod of the module names a newer version, which is ignored.
	_, stderr, calls, status := scan(t, map[string]report{"common": {"", "0"}}, "GO_VERSION=1.27.1")
	if status != 0 || !strings.Contains(calls, " go1.27.1 ") || !strings.Contains(stderr, "go1.27.1") {
		t.Errorf("status = %d, calls = %s, stderr = %s", status, calls, stderr)
	}
}

func TestScanGoCommandOfThePath(t *testing.T) {
	for _, local := range []string{"go1.26.0", "go1.27.2", "go1.28.0"} {
		t.Run(local, func(t *testing.T) {
			_, stderr, calls, status := scan(t, map[string]report{"common": {"", "0"}}, "FAKE_LOCAL="+local)
			if status != 0 || strings.Count(calls, " go1.27.2 ") != 4 {
				t.Errorf("status = %d, calls = %s, stderr = %s", status, calls, stderr)
			}
		})
	}
}

func TestScanVulnerable(t *testing.T) {
	stdout, stderr, _, status := scan(t, map[string]report{
		"common":     {vulnerableReport, "3"},
		"linux-arm7": {armReport, "3"},
	})
	want := "GO-2026-0001\tnet/http\tgo1.27.5\n" +
		"GO-2026-0002\tencoding/json\tN/A\n" +
		"GO-2026-0004\texample.com/arm\tv1.0.1\n"
	if status != 3 || stdout != want {
		t.Errorf("status = %d, stdout = %q, want %q", status, stdout, want)
	}
	if !strings.Contains(stderr, "mqtt.Client.Connect") {
		t.Errorf("stderr lacks the report: %s", stderr)
	}
}

func TestScanFailures(t *testing.T) {
	clean := report{"", "0"}
	tests := []struct {
		name    string
		reports map[string]report
		env     []string
		stderr  string
	}{
		{
			name:    "one platform fails while another is vulnerable",
			reports: map[string]report{"common": {vulnerableReport, "3"}, "darwin-arm64": {"build failed\n", "1"}},
			stderr:  "the scan failed for: darwin_arm64",
		},
		{
			name:    "vulnerable status without a vulnerability",
			reports: map[string]report{"common": {"something else\n", "3"}},
			stderr:  "the scan failed for:",
		},
		{
			name: "vulnerability that cannot be read",
			reports: map[string]report{"common": {
				vulnerableReport + "=== Symbol Results ===\n\nVulnerability #9: GO-2026-0009\n  Unknown layout\n", "3",
			}},
			stderr: "the scan failed for:",
		},
		{
			name: "traced entry without a fixed version next to a readable one",
			reports: map[string]report{"common": {
				vulnerableReport + "=== Symbol Results ===\n\nVulnerability #1: GO-2026-0001\n" +
					"  Module: example.com/dep\n    Found in: example.com/dep@v1.0.0\n    Example traces found:\n", "3",
			}},
			stderr: "the scan failed for:",
		},
		{
			name:    "toolchain other than the one of the build",
			reports: map[string]report{"common": clean},
			env:     []string{"FAKE_GOVERSION=go1.28.0"},
			stderr:  "not with go1.27.2",
		},
		{
			name:    "no go command in the directory of the selected version",
			reports: map[string]report{"common": clean},
			env:     []string{"FAKE_GOROOT=/nonexistent"},
			stderr:  "the go command of the PATH is go1.26.0, not go1.27.2",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, _, status := scan(t, test.reports, test.env...)
			if status != 1 || stdout != "" || !strings.Contains(stderr, test.stderr) {
				t.Errorf("status = %d, stdout = %q, stderr = %s", status, stdout, stderr)
			}
		})
	}
}

func TestScanWithoutToolchainLine(t *testing.T) {
	content := read(t, scanScript)
	root, fake := t.TempDir(), t.TempDir()
	script := filepath.Join(root, "code", "build", scanScript)
	gomod := filepath.Join(root, "code", "go.mod")
	write(t, script, content, 0o755)
	write(t, gomod, "module example.com/m\n\ngo 1.26.0\n", 0o644)
	write(t, filepath.Join(fake, "go"), fakeGo, 0o755)
	stdout, stderr, err := run(t, script,
		"PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE="+fake, "GO_VERSION=")
	// The script resolves the symbolic links of the module directory.
	module, linkErr := filepath.EvalSymlinks(filepath.Dir(gomod))
	if linkErr != nil {
		t.Fatal(linkErr)
	}
	want := "no 'toolchain goX.Y.Z' line found in " + filepath.Join(module, "go.mod")
	if status := exitStatus(t, err); status != 1 || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("status = %d, stdout = %q, stderr = %s", status, stdout, stderr)
	}
}

func TestScanWithoutNetwork(t *testing.T) {
	// The install of govulncheck is the first step that needs the network.
	fake := t.TempDir()
	write(t, filepath.Join(fake, "no-network"), "", 0o644)
	stdout, stderr, _, status := scan(t, nil, "FAKE="+fake)
	if status != 1 || stdout != "" || !strings.Contains(stderr, "cannot install") {
		t.Errorf("status = %d, stdout = %q, stderr = %s", status, stdout, stderr)
	}
}
