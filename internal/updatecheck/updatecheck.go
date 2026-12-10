package updatecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type result struct {
	CurrentBranch string `json:"currentBranch"`
	RemoteBranch  string `json:"remoteBranch"`
	LocalCommit   string `json:"localCommit"`
	RemoteCommit  string `json:"remoteCommit"`
	CommitsAhead  int    `json:"commitsAhead"`
	CommitsBehind int    `json:"commitsBehind"`
	RepoRelation  string `json:"repoRelation"`
	CommitLog     string `json:"commitLog"`
	LatestMessage string `json:"latestMessage"`
	FetchError    string `json:"fetchError,omitempty"`
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "filter.lfs.process=", "-c", "filter.lfs.required=false",
		"-c", "filter.lfs.smudge=", "-c", "filter.lfs.clean=", "-c", "gc.auto=0",
		"-C", repo,
	}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func check(ctx context.Context, repo string) (r result, err error) {
	r.RepoRelation = "unknown"
	if _, err = git(ctx, repo, "fetch", "origin", "--quiet", "--no-tags"); err != nil {
		r.FetchError = err.Error()
		return r, err
	}
	if r.CurrentBranch, err = git(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return r, err
	}
	if r.LocalCommit, err = git(ctx, repo, "rev-parse", "--short", "HEAD"); err != nil {
		return r, err
	}
	for _, branch := range []string{r.CurrentBranch, "main", "master"} {
		if r.RemoteCommit, err = git(ctx, repo, "rev-parse", "--verify", "--short", "refs/remotes/origin/"+branch); err == nil {
			r.RemoteBranch = branch
			break
		}
	}
	if r.RemoteBranch == "" {
		return r, fmt.Errorf("no matching remote branch: %w", err)
	}
	remote := "refs/remotes/origin/" + r.RemoteBranch
	counts, err := git(ctx, repo, "rev-list", "--left-right", "--count", "HEAD..."+remote)
	if err != nil {
		return r, err
	}
	if _, err = fmt.Sscan(counts, &r.CommitsAhead, &r.CommitsBehind); err != nil {
		return r, err
	}
	switch {
	case r.CommitsAhead > 0 && r.CommitsBehind > 0:
		r.RepoRelation = "diverged"
	case r.CommitsAhead > 0:
		r.RepoRelation = "ahead"
	case r.CommitsBehind > 0:
		r.RepoRelation = "behind"
	default:
		r.RepoRelation = "current"
	}
	if r.CommitsBehind > 0 {
		r.CommitLog, err = git(ctx, repo, "log", "--pretty=format:%h|%s|%cr|%an", "HEAD.."+remote)
		if err != nil {
			return r, err
		}
		line, _, _ := strings.Cut(r.CommitLog, "\n")
		parts := strings.SplitN(line, "|", 3)
		if len(parts) > 1 {
			r.LatestMessage = parts[0] + " " + parts[1]
		}
	}
	return r, nil
}

func Command(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		fmt.Fprintln(stderr, "usage: inir cli update-check REPO")
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	r, err := check(ctx, args[0])
	if encodeErr := json.NewEncoder(stdout).Encode(r); encodeErr != nil {
		fmt.Fprintln(stderr, "update check:", encodeErr)
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "update check:", err)
		return 1
	}
	return 0
}
