package updatecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func commit(t *testing.T, dir, subject string) {
	t.Helper()
	runGit(t, dir, "commit", "--allow-empty", "-qm", subject)
}

func checkCommand(t *testing.T, repo string, expectedCode int) result {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Command(context.Background(), []string{repo}, &out, &errOut); code != expectedCode {
		t.Fatalf("exit %d, wanted %d: %s", code, expectedCode, errOut.String())
	}
	var got result
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestUpdateCheck(t *testing.T) {
	tmp := t.TempDir()
	origin := filepath.Join(tmp, "origin")
	local := filepath.Join(tmp, "user's checkout")
	if err := os.Mkdir(origin, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "init", "-q", "-b", "main")
	commit(t, origin, "initial")
	runGit(t, tmp, "clone", "-q", origin, local)
	got := checkCommand(t, local, 0)
	if got.RepoRelation != "current" || got.LocalCommit != got.RemoteCommit || got.CurrentBranch != "main" {
		t.Fatalf("current: %+v", got)
	}
	commit(t, origin, "upstream update")
	got = checkCommand(t, local, 0)
	if got.RepoRelation != "behind" || got.CommitsBehind != 1 || got.CommitsAhead != 0 || !strings.Contains(got.CommitLog, "|upstream update|") || !strings.HasSuffix(got.LatestMessage, " upstream update") {
		t.Fatalf("behind: %+v", got)
	}
	runGit(t, local, "checkout", "-qb", "local-only")
	commit(t, local, "local change")
	got = checkCommand(t, local, 0)
	if got.RepoRelation != "diverged" || got.CommitsBehind != 1 || got.CommitsAhead != 1 || got.RemoteBranch != "main" {
		t.Fatalf("diverged: %+v", got)
	}
	runGit(t, local, "merge", "-q", "--no-edit", "origin/main")
	got = checkCommand(t, local, 0)
	if got.RepoRelation != "ahead" || got.CommitsBehind != 0 || got.CommitsAhead == 0 || got.CommitLog != "" {
		t.Fatalf("ahead: %+v", got)
	}
	runGit(t, local, "remote", "set-url", "origin", filepath.Join(tmp, "missing"))
	got = checkCommand(t, local, 1)
	if got.FetchError == "" {
		t.Fatal("fetch failure not identified")
	}
}
