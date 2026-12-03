//go:build cgo && !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/steveyegge/beads/internal/storage/domain"
	"github.com/steveyegge/beads/internal/storage/uow"
	"github.com/steveyegge/beads/internal/types"
)

func writeCheckFixture(t *testing.T, file, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func runWriteCheckBD(t *testing.T, bd, dir, checker, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command(bd, args...)
	cmd.Dir = dir
	cmd.Env = append(envWithout(bdEnv(dir), "BD_WRITE_CHECK"), "BD_WRITE_CHECK="+checker)
	cmd.Stdin = strings.NewReader(stdin)
	stdout, stderr, err := runCommandBuffers(t, cmd)
	return stdout.String(), stderr.String(), err
}

func readWriteCheckRequest(t *testing.T, capture string) writeCheckRequest {
	t.Helper()
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	var request writeCheckRequest
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatalf("bad write-check request: %v\n%s", err, data)
	}
	if request.Git == nil {
		envelope := requireWriteCheckKeys(t, data, "version", "kind", "cwd", "rig_root", "issues")
		var issues []json.RawMessage
		if err := json.Unmarshal(envelope["issues"], &issues); err != nil {
			t.Fatal(err)
		}
		for _, issue := range issues {
			if request.Kind == "create" {
				entry := requireWriteCheckKeys(t, issue, "id", "change")
				requireWriteCheckKeys(t, entry["change"], "fields")
			} else {
				entry := requireWriteCheckKeys(t, issue, "id", "before", "change")
				requireWriteCheckKeys(t, entry["before"], "status", "metadata", "labels", "description", "notes")
			}
		}
	} else {
		envelope := requireWriteCheckKeys(t, data, "version", "kind", "cwd", "rig_root", "git")
		if request.Kind == "git_pre_push" {
			entry := requireWriteCheckKeys(t, envelope["git"], "repo_root", "worktree_root", "remote", "refs")
			var refs []json.RawMessage
			if err := json.Unmarshal(entry["refs"], &refs); err != nil {
				t.Fatal(err)
			}
			for _, ref := range refs {
				requireWriteCheckKeys(t, ref, "local_ref", "local_sha", "remote_ref", "remote_sha")
			}
		} else {
			requireWriteCheckKeys(t, envelope["git"], "repo_root", "worktree_root")
		}
	}
	return request
}

// Compare literal wire keys independently of the production JSON tags.
func requireWriteCheckKeys(t *testing.T, data []byte, names ...string) map[string]json.RawMessage {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatalf("expected JSON object for %v: %v\n%s", names, err, data)
	}
	if len(object) != len(names) {
		t.Fatalf("expected keys %v, got %s", names, data)
	}
	for _, name := range names {
		if _, ok := object[name]; !ok {
			t.Fatalf("missing key %q: %s", name, data)
		}
	}
	return object
}

func TestWriteCheckIssueCommands(t *testing.T) {
	t.Parallel()
	bd := buildEmbeddedBD(t)
	dir, _, _ := bdInit(t, bd, "--prefix", "wc")
	first := bdCreate(t, bd, dir, "First check target")
	second := bdCreate(t, bd, dir, "Second check target")
	capture := filepath.Join(dir, "captured.json")
	allow := filepath.Join(dir, "allow.sh")
	deny := filepath.Join(dir, "deny.sh")
	warn := filepath.Join(dir, "warn.sh")
	slow := filepath.Join(dir, "slow.sh")
	metadata := filepath.Join(dir, "metadata.json")

	writeCheckFixture(t, allow, "#!/bin/sh\ncat > captured.json\n", 0700)
	writeCheckFixture(t, deny, "#!/bin/sh\ncat > captured.json\nif grep -q '"+second.ID+"' captured.json || grep -q 'Denied creation' captured.json; then printf 'write denied\n' >&2; exit 2; fi\n", 0700)
	writeCheckFixture(t, warn, "#!/bin/sh\nexit 7\n", 0700)
	writeCheckFixture(t, slow, "#!/bin/sh\nexec sleep 30\n", 0700)
	writeCheckFixture(t, metadata, `{"count":4,"route":"quick_fix"}`, 0600)

	run := func(checker, stdin string, args ...string) (string, string, error) {
		return runWriteCheckBD(t, bd, dir, checker, stdin, args...)
	}
	ok := func(checker, stdin string, args ...string) (string, string) {
		t.Helper()
		stdout, stderr, err := run(checker, stdin, args...)
		if err != nil {
			t.Fatalf("bd %q failed: %v\n%s\n%s", args, err, stdout, stderr)
		}
		return stdout, stderr
	}
	rejected := func(checker, want string, args ...string) {
		t.Helper()
		stdout, stderr, err := run(checker, "", args...)
		if err == nil || stdout != "" || !strings.Contains(stderr, want) {
			t.Fatalf("bd %q = stdout %q, stderr %q, err %v", args, stdout, stderr, err)
		}
		if checker == deny && stderr != want {
			t.Fatalf("checker stderr was changed: got %q want %q", stderr, want)
		}
	}
	show := func(id string) types.Issue {
		t.Helper()
		stdout, _ := ok("", "", "show", id, "--json")
		var issue types.Issue
		if err := json.Unmarshal([]byte(stdout), &issue); err != nil {
			t.Fatalf("show %s: %v\n%s", id, err, stdout)
		}
		return issue
	}

	ok(allow, "body from standard input\n", "create", "Checked issue", "--description=-", "--metadata", "@"+metadata)
	request := readWriteCheckRequest(t, capture)
	mutations := request.Issues
	if request.Version != 1 || request.Kind != "create" || len(mutations) != 1 || mutations[0].Before != nil {
		t.Fatalf("unexpected create request: %+v", request)
	}
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if request.CWD != canonicalDir || request.RigRoot != canonicalDir {
		t.Fatalf("request cwd=%q rig_root=%q, want %q", request.CWD, request.RigRoot, canonicalDir)
	}
	fields := mutations[0].Change["fields"].(map[string]any)
	meta := fields["metadata"].(map[string]any)
	if fields["description"] != "body from standard input\n" || meta["route"] != "quick_fix" || meta["count"] != float64(4) {
		t.Fatalf("create payload did not resolve file/stdin values: %v", fields)
	}

	rejected(deny, "write denied\n", "create", "Denied creation")
	stdout, _ := ok("", "", "list", "--title", "Denied creation", "--json")
	if strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("denied creation persisted: %s", stdout)
	}

	ok("", "", "update", first.ID, "--notes", "original note", "--add-label", "original", "--set-metadata", "old=value")
	rejected(deny, "write denied\n", "update", first.ID, second.ID, "--notes", "must not be written")
	request = readWriteCheckRequest(t, capture)
	if request.Kind != "update" || len(request.Issues) != 2 || request.Issues[0].ID != first.ID || request.Issues[1].ID != second.ID {
		t.Fatalf("unexpected batch update request: %+v", request)
	}
	if first, second := show(first.ID), show(second.ID); first.Notes != "original note" || second.Notes != "" {
		t.Fatalf("rejected batch wrote notes: first %q, second %q", first.Notes, second.Notes)
	}

	ok(allow, "updated from standard input\n", "update", first.ID, "--description=-", "--append-notes", "next note", "--metadata", "@"+metadata, "--set-labels", "new", "--claim")
	update := readWriteCheckRequest(t, capture).Issues[0]
	meta = update.Change["set_metadata"].(map[string]any)
	if update.Before.Notes != "original note" || string(update.Before.Metadata) != `{"old":"value"}` ||
		len(update.Before.Labels) != 1 || update.Before.Labels[0] != "original" ||
		update.Change["status"] != "in_progress" || update.Change["description"] != "updated from standard input\n" ||
		update.Change["notes"] != "original note\nnext note" || meta["count"] != float64(4) ||
		update.Change["add_labels"].([]any)[0] != "new" || update.Change["remove_labels"].([]any)[0] != "original" {
		t.Fatalf("unexpected effective update: %+v before=%+v", update.Change, update.Before)
	}

	ok(allow, "", "update", first.ID, "--set-metadata", "plain=9", "--set-metadata-json", "object={\"ready\":true}", "--unset-metadata", "route", "--unset-metadata-prefix", "ol")
	update = readWriteCheckRequest(t, capture).Issues[0]
	meta = update.Change["set_metadata"].(map[string]any)
	unset := update.Change["unset_metadata"].([]any)
	if meta["plain"] != "9" || meta["object"].(map[string]any)["ready"] != true ||
		len(unset) != 2 || unset[0] != "old" || unset[1] != "route" {
		t.Fatalf("unexpected incremental metadata update: %+v", update.Change)
	}

	rejected(deny, "write denied\n", "close", first.ID, second.ID, "--reason", "one", "--reason", "two")
	request = readWriteCheckRequest(t, capture)
	if request.Kind != "close" || len(request.Issues) != 2 ||
		request.Issues[0].Change["close_reason"] != "one" || request.Issues[1].Change["close_reason"] != "two" ||
		show(first.ID).Status != types.StatusInProgress || show(second.ID).Status != types.StatusOpen {
		t.Fatalf("unexpected close payload or rejected close wrote: %+v", request)
	}
	ok("", "", "close", first.ID, second.ID, "--reason", "done")
	rejected(deny, "write denied\n", "reopen", first.ID, second.ID)
	request = readWriteCheckRequest(t, capture)
	if request.Kind != "reopen" || len(request.Issues) != 2 || request.Issues[0].Change["status"] != "open" ||
		show(first.ID).Status != types.StatusClosed || show(second.ID).Status != types.StatusClosed {
		t.Fatalf("unexpected reopen payload or rejected reopen wrote: %+v", request)
	}

	rejected(slow, "BD_WRITE_CHECK did not finish within 10 seconds", "update", first.ID, "--notes", "timed out")
	if got := show(first.ID).Notes; got != "original note\nnext note" {
		t.Fatalf("timed-out check wrote notes: %q", got)
	}

	stdout, stderr := ok("", "", "update", second.ID, "--notes", "compatible")
	missingOut, missingErr := ok(filepath.Join(dir, "missing"), "", "update", second.ID, "--notes", "compatible")
	if stdout != missingOut || stderr != missingErr {
		t.Fatalf("missing check changed outputs: %q %q vs %q %q", stdout, stderr, missingOut, missingErr)
	}
	for _, file := range []string{warn, metadata} {
		_, warning := ok(file, "", "update", second.ID, "--notes", "warning allows write")
		if !strings.Contains(warning, "warning: BD_WRITE_CHECK failed:") || show(second.ID).Notes != "warning allows write" {
			t.Fatalf("checker failure did not warn and continue: %q", warning)
		}
	}
}

func TestWriteCheckGitHooks(t *testing.T) {
	t.Parallel()
	bd := buildEmbeddedBD(t)
	dir := t.TempDir()
	initGitRepoAt(t, dir)
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q failed: %v\n%s", args, err, out)
		}
	}
	gitRun("config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	gitRun("commit", "--allow-empty", "-m", "initial")
	worktree := filepath.Join(dir, "linked")
	gitRun("worktree", "add", "--detach", worktree, "HEAD")
	const refs = "refs/heads/main 1111 refs/heads/main 2222\n(delete) 0000 refs/heads/old 3333\n"

	checker := filepath.Join(dir, "checker.sh")
	writeCheckFixture(t, checker, "#!/bin/sh\ncat > captured.json\n", 0700)
	chained := filepath.Join(dir, ".git", "hooks", "pre-push.old")
	writeCheckFixture(t, chained, "#!/bin/sh\ncat > chained-refs\n", 0700)
	capture := filepath.Join(worktree, "captured.json")

	_, stderr, err := runWriteCheckBD(t, bd, worktree, checker, "", "hooks", "run", "pre-commit")
	if err != nil {
		t.Fatalf("pre-commit: %v\n%s", err, stderr)
	}
	request := readWriteCheckRequest(t, capture)
	repoRoot, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if request.Kind != "git_pre_commit" || request.Git.RepoRoot != repoRoot ||
		request.Git.WorktreeRoot != filepath.Join(repoRoot, "linked") || request.Git.Remote != nil || request.Git.Refs != nil {
		t.Fatalf("unexpected pre-commit request: %+v git=%+v", request, request.Git)
	}

	_, stderr, err = runWriteCheckBD(t, bd, worktree, checker, refs, "hooks", "run", "pre-push", "upstream", "file:/remote")
	if err != nil {
		t.Fatalf("pre-push: %v\n%s", err, stderr)
	}
	request = readWriteCheckRequest(t, capture)
	gitInput := request.Git
	if request.Kind != "git_pre_push" || *gitInput.Remote != "upstream" || len(*gitInput.Refs) != 2 ||
		(*gitInput.Refs)[0] != (writeCheckGitRef{"refs/heads/main", "1111", "refs/heads/main", "2222"}) ||
		(*gitInput.Refs)[1] != (writeCheckGitRef{"(delete)", "0000", "refs/heads/old", "3333"}) {
		t.Fatalf("unexpected pre-push request: %+v git=%+v", request, gitInput)
	}
	chainedRefs, err := os.ReadFile(filepath.Join(worktree, "chained-refs"))
	if err != nil || string(chainedRefs) != refs {
		t.Fatalf("chained pre-push did not receive original stdin: %q, %v", chainedRefs, err)
	}

	writeCheckFixture(t, checker, "#!/bin/sh\nprintf 'hook denied\n' >&2\nexit 2\n", 0700)
	for _, args := range [][]string{{"hooks", "run", "pre-commit"}, {"hooks", "run", "pre-push", "upstream", "file:/remote"}} {
		_, stderr, err := runWriteCheckBD(t, bd, worktree, checker, refs, args...)
		if err == nil || stderr != "hook denied\n" {
			t.Fatalf("bd %q = stderr %q, err %v", args, stderr, err)
		}
	}
}

type testWriteCheckUOW struct {
	uow.UnitOfWork
	issues domain.IssueUseCase
	labels domain.LabelUseCase
}

func (u testWriteCheckUOW) IssueUseCase() domain.IssueUseCase { return u.issues }
func (u testWriteCheckUOW) LabelUseCase() domain.LabelUseCase { return u.labels }

type testWriteCheckIssues struct {
	domain.IssueUseCase
}

func (testWriteCheckIssues) GetIssue(_ context.Context, id string) (*types.Issue, error) {
	if id == "wisp-id" {
		return nil, nil
	}
	return &types.Issue{ID: id}, nil
}

func (testWriteCheckIssues) GetWisp(_ context.Context, id string) (*types.Issue, error) {
	return &types.Issue{ID: id}, nil
}

type testWriteCheckLabels struct {
	domain.LabelUseCase
}

func (testWriteCheckLabels) GetLabels(_ context.Context, id string) ([]string, error) {
	if id == "read-error" {
		return nil, errors.New("labels unavailable")
	}
	return []string{"regular"}, nil
}

func (testWriteCheckLabels) GetWispLabels(context.Context, string) ([]string, error) {
	return []string{"wisp"}, nil
}

func TestWriteCheckProxiedLabels(t *testing.T) {
	t.Parallel()
	uw := testWriteCheckUOW{issues: testWriteCheckIssues{}, labels: testWriteCheckLabels{}}
	for id, label := range map[string]string{"issue-id": "regular", "wisp-id": "wisp"} {
		issue, err := resolveProxiedWriteCheckIssue(t.Context(), uw, id)
		if err != nil || issue == nil || !reflect.DeepEqual(issue.Labels, []string{label}) {
			t.Fatalf("snapshot for %s = %+v, %v", id, issue, err)
		}
		newLabels := []string{"replacement"}
		change, err := writeCheckUpdate(issue, nil, &updateInput{setLabels: &newLabels})
		if err != nil || !reflect.DeepEqual(change["remove_labels"], []string{label}) {
			t.Fatalf("label replacement for %s = %+v, %v", id, change, err)
		}
	}
	if _, err := resolveProxiedWriteCheckIssue(t.Context(), uw, "read-error"); err == nil {
		t.Fatal("permitted a write-check snapshot despite a label read failure")
	}
}
