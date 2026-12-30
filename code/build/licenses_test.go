// Package build tests the script that writes the third-party license notices.
package build

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const script = "third-party-licenses.sh"

// run executes a copy of the script and returns what it wrote.
func run(t *testing.T, path string, env ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := exec.Command("sh", path)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func goOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("go", args...).Output()
	if err != nil {
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func TestReleasePlatforms(t *testing.T) {
	// The script is read here so that the test cache notices its changes.
	read(t, script)
	// Explicit on purpose: add a module only after checking that its license allows this distribution.
	linked := []struct {
		path  string
		files []string
	}{
		{"github.com/eclipse/paho.mqtt.golang", []string{"LICENSE", "NOTICE.md", "edl-v10"}},
		{"github.com/expr-lang/expr", []string{"LICENSE"}},
		{"github.com/gorilla/websocket", []string{"LICENSE"}},
		{"github.com/nathan-osman/go-sunrise", []string{"LICENSE.txt"}},
		{"go.yaml.in/yaml/v3", []string{"LICENSE", "NOTICE"}},
		{"golang.org/x/net", []string{"LICENSE", "PATENTS"}},
		{"golang.org/x/sync", []string{"LICENSE", "PATENTS"}},
	}
	platforms := map[string][]string{
		"linux_amd64":  {"GOOS=linux", "GOARCH=amd64", "GOARM="},
		"linux_arm64":  {"GOOS=linux", "GOARCH=arm64", "GOARM="},
		"linux_armv7":  {"GOOS=linux", "GOARCH=arm", "GOARM=7"},
		"darwin_arm64": {"GOOS=darwin", "GOARCH=arm64", "GOARM="},
	}
	for name, env := range platforms {
		t.Run(name, func(t *testing.T) {
			out, stderr, err := run(t, script, env...)
			if err != nil {
				t.Fatalf("%v: %s", err, stderr)
			}
			goroot := goOutput(t, "env", "GOROOT")
			want := []string{
				"Go standard library " + goOutput(t, "env", "GOVERSION") + "\n",
				read(t, filepath.Join(goroot, "LICENSE")),
				read(t, filepath.Join(goroot, "PATENTS")),
				"under the Eclipse Distribution License 1.0 (EDL-1.0)",
			}
			for _, module := range linked {
				info := goOutput(t, "list", "-m", "-f", "{{.Version}} {{.Dir}}", module.path)
				version, dir, _ := strings.Cut(info, " ")
				want = append(want, "\n"+module.path+" "+version+"\n")
				for _, file := range module.files {
					want = append(want, read(t, filepath.Join(dir, file)))
				}
			}
			for _, text := range want {
				if !strings.Contains(out, text) {
					t.Errorf("output lacks %.80q", text)
				}
			}
			// Each component has a title between two rules.
			rules := strings.Count(out, "\n"+strings.Repeat("=", 80)+"\n")
			if got := rules / 2; got != len(linked)+1 {
				t.Errorf("got %d components, want %d", got, len(linked)+1)
			}
		})
	}
}

// fixture writes a module that holds a copy of the script and one local
// dependency per entry of deps, named example.com/<name>, with the given files.
// The program imports the packages listed in imports. It returns the path of
// the script.
func fixture(t *testing.T, imports []string, deps map[string]map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	gomod := "module example.com/app\n\ngo 1.26.0\n"
	for name, files := range deps {
		module := "example.com/" + name
		if name == "paho" {
			module = "github.com/eclipse/paho.mqtt.golang"
		}
		gomod += "\nrequire " + module + " v1.0.0\n\nreplace " + module + " => ./deps/" + name + "\n"
		write("deps/"+name+"/go.mod", "module "+module+"\n\ngo 1.26.0\n")
		write("deps/"+name+"/"+name+".go", "package "+name+"\n")
		for file, content := range files {
			write("deps/"+name+"/"+file, content)
		}
	}
	write("go.mod", gomod)

	main := "package main\n\n"
	for _, path := range imports {
		main += "import _ \"" + path + "\"\n"
	}
	write("cmd/events2mqtt/main.go", main+"\nfunc main() {}\n")
	write("build/"+script, read(t, script))
	return filepath.Join(root, "build", script)
}

// offline keeps the fixtures away from the network and from any workspace.
var offline = []string{"GOPROXY=off", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local"}

func TestNoticeAndPatentFiles(t *testing.T) {
	path := fixture(t, []string{"example.com/dep"}, map[string]map[string]string{
		"dep": {"COPYING": "dep license\n", "NOTICE.txt": "dep notice\n", "PATENTS": "dep patents\n"},
	})
	out, stderr, err := run(t, path, offline...)
	if err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	for _, text := range []string{"example.com/dep v1.0.0 => ./deps/dep\n", "dep license\n", "dep notice\n", "dep patents\n"} {
		if !strings.Contains(out, text) {
			t.Errorf("output lacks %q", text)
		}
	}
}

func TestTestOnlyModuleNotListed(t *testing.T) {
	path := fixture(t, []string{"example.com/dep"}, map[string]map[string]string{
		"dep":    {"LICENCE": "dep license\n"},
		"helper": {"LICENSE": "helper license\n"},
	})
	test := filepath.Join(filepath.Dir(path), "..", "cmd", "events2mqtt", "main_test.go")
	if err := os.WriteFile(test, []byte("package main\n\nimport _ \"example.com/helper\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := run(t, path, offline...)
	if err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	if !strings.Contains(out, "dep license") || strings.Contains(out, "helper") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestFailures(t *testing.T) {
	licensed := map[string]string{"LICENSE": "license\n"}
	tests := []struct {
		name    string
		imports []string
		deps    map[string]map[string]string
		stderr  string
	}{
		{
			name:    "module without license",
			imports: []string{"example.com/aaa", "example.com/bare"},
			deps: map[string]map[string]string{
				"aaa":  licensed,
				"bare": {"NOTICE": "notice\n"},
			},
			stderr: "no license file for example.com/bare",
		},
		{
			name:    "module with an empty license",
			imports: []string{"example.com/empty"},
			deps:    map[string]map[string]string{"empty": {"LICENSE": ""}},
			stderr:  "no license file for example.com/empty",
		},
		{
			name:    "paho with an empty EDL",
			imports: []string{"github.com/eclipse/paho.mqtt.golang"},
			deps:    map[string]map[string]string{"paho": {"LICENSE": "license\n", "edl-v10": ""}},
			stderr:  "edl-v10",
		},
		{
			name:    "paho without EDL",
			imports: []string{"github.com/eclipse/paho.mqtt.golang"},
			deps:    map[string]map[string]string{"paho": licensed},
			stderr:  "edl-v10",
		},
		{
			name:    "package that does not resolve",
			imports: []string{"example.com/missing"},
			stderr:  "example.com/missing",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out, stderr, err := run(t, fixture(t, test.imports, test.deps), offline...)
			if err == nil {
				t.Error("the script succeeded")
			}
			if out != "" {
				t.Errorf("stdout is not empty:\n%s", out)
			}
			if !strings.Contains(stderr, test.stderr) {
				t.Errorf("stderr lacks %q: %s", test.stderr, stderr)
			}
		})
	}
}

func TestToolchainWithoutLicense(t *testing.T) {
	path := fixture(t, nil, nil)
	gocmd, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	// A go command that reports an empty GOROOT and otherwise runs the real one.
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nif [ \"$*\" = 'env GOROOT' ]; then echo '" + t.TempDir() + "'; else exec '" + gocmd + "' \"$@\"; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}, offline...)
	out, stderr, err := run(t, path, env...)
	if err == nil || out != "" || !strings.Contains(stderr, "no license file for Go standard library") {
		t.Errorf("err = %v, stdout = %q, stderr = %q", err, out, stderr)
	}
}
