package updatecheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryUpdateAndRecovery(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	origin := filepath.Join(tmp, "origin")
	if err := os.Mkdir(origin, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "init", "-q", "-b", "main")
	commit(t, origin, "initial")
	initial, err := git(ctx, origin, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(tmp, "checkout with spaces")
	runGit(t, tmp, "clone", "-q", origin, local)
	invoke := func(repo string, want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		argv := append([]string{args[0], repo}, args[1:]...)
		if got := RepositoryCommand(ctx, argv, &out, &stderr); got != want {
			t.Fatalf("%v: code %d want %d: %s %s", argv, got, want, out.String(), stderr.String())
		}
		return strings.TrimSpace(out.String())
	}
	invoke(local, 1, "check")
	commit(t, origin, "published version")
	invoke(local, 0, "check")
	if !strings.Contains(invoke(local, 0, "incoming"), "published version") {
		t.Fatal("lost incoming commit description")
	}
	invoke(local, 0, "pull", "main")
	invoke(local, 1, "check")
	previous, err := git(ctx, local, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	localCommits := filepath.Join(tmp, "local commits")
	dirty := filepath.Join(tmp, "dirty checkout")
	detached := filepath.Join(tmp, "detached checkout")
	for _, clone := range []string{localCommits, dirty, detached} {
		runGit(t, tmp, "clone", "-q", origin, clone)
	}
	commit(t, localCommits, "unpublished")
	unpublished, err := git(ctx, localCommits, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirty, "personal"), []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, detached, "checkout", "--detach", "HEAD")
	// Only the disposable origin fixture is rewritten.
	runGit(t, origin, "reset", "--hard", initial)
	commit(t, origin, "rewritten published version")
	for _, clone := range []string{local, localCommits, dirty, detached} {
		invoke(clone, 4, "check")
	}
	invoke(local, 0, "rewrite", "main")
	invoke(localCommits, 1, "rewrite", "main")
	invoke(localCommits, 6, "realign", "main")
	invoke(dirty, 3, "realign", "main")
	invoke(detached, 6, "realign", "main")
	invoke(detached, 1, "pull", "main")
	if got, _ := git(ctx, localCommits, "rev-parse", "HEAD"); got != unpublished {
		t.Fatal("local commits overwritten")
	}
	if got, _ := os.ReadFile(filepath.Join(dirty, "personal")); string(got) != "untouched" {
		t.Fatal("personal work overwritten")
	}
	ref := invoke(local, 0, "realign", "main")
	if got, _ := git(ctx, local, "rev-parse", ref); got != previous || !strings.HasPrefix(ref, "refs/inir/recovery/") {
		t.Fatalf("invalid recovery ref %q (%q)", ref, got)
	}
	invoke(local, 1, "check")
	runGit(t, local, "checkout", "-qb", "without-remote")
	invoke(local, 2, "check")
	commit(t, local, "ahead")
	runGit(t, local, "checkout", "-q", "main")
	commit(t, local, "ahead")
	invoke(local, 3, "check")
}
