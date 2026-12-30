package build

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	reportScript     = "report-vulnerabilities.sh"
	inactivityScript = "report-inactivity.sh"
	bot              = "github-actions[bot]"
	issueTitle       = "Update 2.0.x to fix known vulnerabilities"
)

// fakeGh stands for gh. It serves the list of issues and their descriptions
// from $FAKE, as gh prints them after --jq, and records every write. A file
// named fail-<command> makes that command fail.
const fakeGh = `#!/bin/sh
case "$1" in
api)
	for arg; do
		case $arg in
		*'issues?state=all'*) command=list file=$FAKE/list ;;
		*/issues/*) command=view file=$FAKE/body-${arg##*/} ;;
		esac
	done
	[ ! -f "$FAKE/fail-$command" ] || exit 1
	cat "$file"
	;;
issue)
	command=$2
	[ ! -f "$FAKE/fail-$command" ] || exit 1
	shift 2
	echo "$command" >>"$FAKE/writes"
	while [ $# -gt 0 ]; do
		if [ "$1" = --body-file ]; then
			cp "$2" "$FAKE/written-$command"
			shift 2
		else
			echo "$1" >>"$FAKE/args-$command"
			shift
		fi
	done
	;;
esac
`

// gh is the state of a fake GitHub repository.
type gh struct {
	t   *testing.T
	dir string
}

type issue struct {
	number       int
	state        string
	author, body string
}

func newGh(t *testing.T, issues ...issue) gh {
	t.Helper()
	g := gh{t: t, dir: t.TempDir()}
	write(t, filepath.Join(g.dir, "gh"), fakeGh, 0o755)
	list := ""
	for _, i := range issues {
		list += strconv.Itoa(i.number) + "\t" + i.state + "\t" + i.author + "\t" + issueTitle + "\n"
		write(t, filepath.Join(g.dir, "body-"+strconv.Itoa(i.number)), i.body, 0o644)
	}
	write(t, filepath.Join(g.dir, "list"), list, 0o644)
	return g
}

// file returns what the fake recorded under a name, or nothing.
func (g gh) file(name string) string {
	data, _ := os.ReadFile(filepath.Join(g.dir, name))
	return string(data)
}

// sh runs a script with the fake gh first in PATH.
func (g gh) sh(script string, env []string, args ...string) (string, int) {
	g.t.Helper()
	// The script is read here so that the test cache notices its changes.
	read(g.t, script)
	var out bytes.Buffer
	cmd := exec.Command("sh", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(),
		"PATH="+g.dir+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE="+g.dir, "DRY_RUN=")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout, cmd.Stderr = &out, &out
	status := exitStatus(g.t, cmd.Run())
	return out.String(), status
}

// report runs the report of the release on findings of the given IDs.
func (g gh) report(release string, ids []string, env ...string) (string, int) {
	g.t.Helper()
	findings := ""
	for _, id := range ids {
		findings += id + "\tnet/http\tgo1.27.5\n"
	}
	path := filepath.Join(g.t.TempDir(), "findings")
	write(g.t, path, findings, 0o644)
	return g.sh(reportScript, env, release, path)
}

// sectionFor is the description that the script creates for these findings.
func sectionFor(t *testing.T, release string, ids ...string) string {
	t.Helper()
	g := newGh(t)
	if out, status := g.report(release, ids); status != 0 {
		t.Fatalf("status = %d: %s", status, out)
	}
	return g.file("written-create")
}

func TestFirstFinding(t *testing.T) {
	g := newGh(t)
	out, status := g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
	if status != 0 || g.file("writes") != "create\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	if got, want := g.file("args-create"), "--title\n"+issueTitle+"\n--label\n01-to_plan\n"; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	for _, want := range []string{
		"<!-- vulnerabilities:start v2.0.0 -->\n",
		"| [GO-2026-0001](https://pkg.go.dev/vuln/GO-2026-0001) | `net/http` | go1.27.5 |\n",
		"| [GO-2026-0002](",
		"<!-- vulnerabilities:end -->\n",
	} {
		if !strings.Contains(g.file("written-create"), want) {
			t.Errorf("description lacks %q: %s", want, g.file("written-create"))
		}
	}
}

func TestSameFinding(t *testing.T) {
	// A description saved from the web page has carriage returns.
	body := strings.ReplaceAll("Plan.\n"+sectionFor(t, "v2.0.0", "GO-2026-0001"), "\n", "\r\n")
	g := newGh(t, issue{5, "open", bot, body})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestNewFinding(t *testing.T) {
	body := "Before.\n\n" + sectionFor(t, "v2.0.0", "GO-2026-0001") + "\n## Plan\n\nAbout GO-2026-0002.\n"
	g := newGh(t, issue{5, "open", bot, body})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
	if status != 0 || g.file("writes") != "comment\nedit\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	want := "Before.\n\n" + sectionFor(t, "v2.0.0", "GO-2026-0001", "GO-2026-0002") + "\n## Plan\n\nAbout GO-2026-0002.\n"
	if got := g.file("written-edit"); got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
	comment := g.file("written-comment")
	if !strings.Contains(comment, "- GO-2026-0002\n") || strings.Contains(comment, "GO-2026-0001") ||
		!strings.Contains(comment, "approved again") {
		t.Errorf("comment = %q", comment)
	}
}

func TestFixedVersionPublished(t *testing.T) {
	section := sectionFor(t, "v2.0.0", "GO-2026-0001")
	old := strings.Replace(section, "| go1.27.5 |", "| N/A |", 1)
	g := newGh(t, issue{5, "open", bot, old + "\nPlan.\n"})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "comment\nedit\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	if got, want := g.file("written-edit"), section+"\nPlan.\n"; got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
	if comment := g.file("written-comment"); !strings.Contains(comment, "was updated") ||
		strings.Contains(comment, "approved again") {
		t.Errorf("comment = %q", comment)
	}
}

func TestOtherTitlesIgnored(t *testing.T) {
	g := newGh(t)
	write(t, filepath.Join(g.dir, "list"),
		"5\topen\t"+bot+"\tCommit on master to keep the daily vulnerability scan running\n"+
			"6\topen\t"+bot+"\tUpdate 1.0.x to fix known vulnerabilities\n", 0o644)
	for _, number := range []string{"5", "6"} {
		write(t, filepath.Join(g.dir, "body-"+number), "Text.\n", 0o644)
	}
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "create\n" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestHighestOpenIssueUpdated(t *testing.T) {
	body := sectionFor(t, "v2.0.0", "GO-2026-0001")
	// The highest number is neither the first nor the last of the list.
	g := newGh(t, issue{5, "open", bot, body}, issue{12, "open", bot, body}, issue{7, "open", bot, body})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
	if status != 0 || g.file("writes") != "comment\nedit\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	for _, command := range []string{"comment", "edit"} {
		if got := g.file("args-" + command); got != "12\n" {
			t.Errorf("args of %s = %q, want 12", command, got)
		}
	}
}

func TestSectionRemovedByHand(t *testing.T) {
	text := "Plan.\n<!-- vulnerabilities:start v2.0.0 -->\nkept, without the end marker\n"
	g := newGh(t, issue{5, "open", bot, text})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	want := text + "\n" + sectionFor(t, "v2.0.0", "GO-2026-0001")
	if got := g.file("written-edit"); status != 0 || got != want {
		t.Errorf("status = %d, description = %q, want %q: %s", status, got, want, out)
	}
}

func TestListedInClosedIssue(t *testing.T) {
	g := newGh(t, issue{5, "closed", bot, sectionFor(t, "v2.0.0", "GO-2026-0001", "GO-2026-0002")})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestOtherFindingAfterClosing(t *testing.T) {
	closed := issue{5, "closed", bot, sectionFor(t, "v2.0.0", "GO-2026-0001")}
	g := newGh(t, closed)
	out, status := g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
	if status != 0 || g.file("writes") != "create\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	if got, want := g.file("written-create"), sectionFor(t, "v2.0.0", "GO-2026-0002"); got != want {
		t.Errorf("description = %q, want %q", got, want)
	}

	// The next day, the new issue is open and nothing is new.
	g = newGh(t, closed, issue{6, "open", bot, g.file("written-create")})
	out, status = g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
	if status != 0 || g.file("writes") != "" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestNewReleaseAfterClosing(t *testing.T) {
	g := newGh(t, issue{5, "closed", bot, sectionFor(t, "v2.0.0", "GO-2026-0001")})
	out, status := g.report("v2.0.1", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "create\n" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestNewReleaseStillAffected(t *testing.T) {
	g := newGh(t, issue{5, "open", bot, sectionFor(t, "v2.0.0", "GO-2026-0001")})
	out, status := g.report("v2.0.1", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "comment\nedit\n" {
		t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	if got, want := g.file("written-edit"), sectionFor(t, "v2.0.1", "GO-2026-0001"); got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
	if comment := g.file("written-comment"); !strings.Contains(comment, "`v2.0.1` is still affected") {
		t.Errorf("comment = %q", comment)
	}
}

func TestIssueOfAUserIgnored(t *testing.T) {
	body := sectionFor(t, "v2.0.0", "GO-2026-0001")
	g := newGh(t, issue{5, "open", "someone", body}, issue{4, "closed", "someone", body})
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"})
	if status != 0 || g.file("writes") != "create\n" {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestReportDryRun(t *testing.T) {
	g := newGh(t)
	out, status := g.report("v2.0.0", []string{"GO-2026-0001"}, "DRY_RUN=1")
	if status != 0 || g.file("writes") != "" || !strings.Contains(out, "dry run: gh issue create") ||
		!strings.Contains(out, "GO-2026-0001") {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
}

func TestReportFailures(t *testing.T) {
	old := sectionFor(t, "v2.0.0", "GO-2026-0001")
	tests := []struct {
		command string
		issues  []issue
	}{
		{"list", nil},
		{"create", nil},
		{"view", []issue{{5, "open", bot, old}}},
		{"view", []issue{{5, "closed", bot, old}}},
		{"comment", []issue{{5, "open", bot, old}}},
		{"edit", []issue{{5, "open", bot, old}}},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			g := newGh(t, test.issues...)
			write(t, filepath.Join(g.dir, "fail-"+test.command), "", 0o644)
			out, status := g.report("v2.0.0", []string{"GO-2026-0001", "GO-2026-0002"})
			if status == 0 {
				t.Errorf("the script succeeded: %s", out)
			}
			if test.command == "list" || test.command == "view" {
				if writes := g.file("writes"); writes != "" {
					t.Errorf("writes = %q", writes)
				}
			}
		})
	}
}

const commit = "69bbca3454ca0c4bca17b5b4edcbbf08b56ee712"

func daysAgo(days int, offset time.Duration) string {
	return strconv.FormatInt(time.Now().Add(-time.Duration(days)*24*time.Hour+offset).Unix(), 10)
}

// reminders is a repository whose list holds the given lines, in the columns of
// report-inactivity.sh.
func reminders(t *testing.T, lines string) gh {
	t.Helper()
	g := newGh(t)
	write(t, filepath.Join(g.dir, "list"), lines, 0o644)
	return g
}

func TestInactivity(t *testing.T) {
	marker := "<!-- inactivity:" + commit + " -->"
	tests := []struct {
		name, list, date, writes string
	}{
		{"recent commit", "", daysAgo(1, 0), ""},
		{"45 days", "", daysAgo(45, time.Hour), ""},
		{"older than 45 days", "", daysAgo(45, -time.Hour), "create\n"},
		{"already reminded", "7\t" + bot + "\t" + marker + "\n", daysAgo(50, 0), ""},
		{"reminder of another commit", "7\t" + bot + "\t<!-- inactivity:0123456 -->\n", daysAgo(50, 0), "create\n"},
		{"issue of a user", "7\tsomeone\t" + marker + "\n", daysAgo(50, 0), "create\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := reminders(t, test.list)
			out, status := g.sh(inactivityScript, nil, commit, test.date)
			if status != 0 || g.file("writes") != test.writes {
				t.Fatalf("status = %d, writes = %q: %s", status, g.file("writes"), out)
			}
			if test.writes == "" {
				return
			}
			if !strings.Contains(g.file("written-create"), marker) {
				t.Errorf("description lacks the marker: %s", g.file("written-create"))
			}
			if !strings.Contains(g.file("args-create"), "--label\n01-to_plan\n") {
				t.Errorf("args = %q", g.file("args-create"))
			}
		})
	}
}

func TestInactivityDryRunAndFailures(t *testing.T) {
	g := reminders(t, "")
	out, status := g.sh(inactivityScript, []string{"DRY_RUN=1"}, commit, daysAgo(50, 0))
	if status != 0 || g.file("writes") != "" || !strings.Contains(out, "dry run: gh issue create") {
		t.Errorf("status = %d, writes = %q: %s", status, g.file("writes"), out)
	}
	for _, command := range []string{"list", "create"} {
		g := reminders(t, "")
		write(t, filepath.Join(g.dir, "fail-"+command), "", 0o644)
		if out, status := g.sh(inactivityScript, nil, commit, daysAgo(50, 0)); status == 0 {
			t.Errorf("%s: the script succeeded: %s", command, out)
		}
	}
}
