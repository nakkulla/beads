package main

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
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/steveyegge/beads/internal/beads"
	"github.com/steveyegge/beads/internal/git"
	"github.com/steveyegge/beads/internal/storage/uow"
	"github.com/steveyegge/beads/internal/types"
)

const writeCheckTimeout = 10 * time.Second

type writeCheckRequest struct {
	Version int               `json:"version"`
	Kind    string            `json:"kind"`
	CWD     string            `json:"cwd"`
	RigRoot string            `json:"rig_root"`
	Issues  []writeCheckIssue `json:"issues,omitempty"`
	Git     *writeCheckGit    `json:"git,omitempty"`
}

type writeCheckIssue struct {
	ID     string            `json:"id"`
	Before *writeCheckBefore `json:"before,omitempty"`
	Change map[string]any    `json:"change"`
}

type writeCheckBefore struct {
	Status      types.Status    `json:"status"`
	Metadata    json.RawMessage `json:"metadata"`
	Labels      []string        `json:"labels"`
	Description string          `json:"description"`
	Notes       string          `json:"notes"`
}

type writeCheckGit struct {
	RepoRoot     string              `json:"repo_root"`
	WorktreeRoot string              `json:"worktree_root"`
	Remote       *string             `json:"remote,omitempty"`
	Refs         *[]writeCheckGitRef `json:"refs,omitempty"`
}

type writeCheckGitRef struct {
	LocalRef  string `json:"local_ref"`
	LocalSHA  string `json:"local_sha"`
	RemoteRef string `json:"remote_ref"`
	RemoteSHA string `json:"remote_sha"`
}

func writeCheckExecutable() string {
	file := os.Getenv("BD_WRITE_CHECK")
	if file == "" {
		return ""
	}
	if !filepath.IsAbs(file) {
		fmt.Fprintln(os.Stderr, "warning: BD_WRITE_CHECK must be an absolute path")
		return ""
	}
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return file
}

func runWriteCheck(ctx context.Context, file string, request writeCheckRequest) error {
	request.Version = 1
	request.CWD, _ = os.Getwd()
	if request.RigRoot == "" {
		if beadsDir := beads.FindBeadsDir(); beadsDir != "" {
			request.RigRoot = filepath.Dir(beadsDir)
		}
	}
	input, err := json.Marshal(request)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: BD_WRITE_CHECK input: %v\n", err)
		return nil
	}

	checkCtx, cancel := context.WithTimeout(ctx, writeCheckTimeout)
	defer cancel()
	// #nosec G204 -- the caller explicitly supplies the checker executable.
	cmd := exec.CommandContext(checkCtx, file)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 100 * time.Millisecond
	err = cmd.Run()
	if err == nil {
		return nil
	}
	if checkCtx.Err() != nil {
		fmt.Fprintln(os.Stderr, "BD_WRITE_CHECK did not finish within 10 seconds")
		return SilentExit()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
		_, _ = os.Stderr.Write(stderr.Bytes())
		return SilentExit()
	}
	fmt.Fprintf(os.Stderr, "warning: BD_WRITE_CHECK failed: %v\n", err)
	return nil
}

func checkCreate(ctx context.Context, rigRoot string, issues ...*types.Issue) error {
	file := writeCheckExecutable()
	if file == "" {
		return nil
	}
	return checkCreateWithFile(ctx, file, rigRoot, issues)
}

func checkCreateWithFile(ctx context.Context, file, rigRoot string, issues []*types.Issue) error {
	changes := make([]writeCheckIssue, 0, len(issues))
	for _, issue := range issues {
		changes = append(changes, writeCheckIssue{ID: issue.ID, Change: map[string]any{"fields": issue}})
	}
	return runWriteCheck(ctx, file, writeCheckRequest{Kind: "create", RigRoot: rigRoot, Issues: changes})
}

func checkGraphCreate(ctx context.Context, plan *GraphApplyPlan, opts GraphApplyOptions) error {
	file := writeCheckExecutable()
	if file == "" {
		return nil
	}
	changes := make([]writeCheckIssue, 0, len(plan.Nodes))
	for _, node := range plan.Nodes {
		issueType := node.Type
		if issueType == "" {
			issueType = string(types.TypeTask)
		}
		priority := 2
		if node.Priority != nil {
			priority = *node.Priority
		}
		metadata := make(map[string]any, len(node.Metadata)+len(node.MetadataRefs))
		for key, value := range node.Metadata {
			metadata[key] = value
		}
		for key := range node.MetadataRefs {
			// IDs are assigned during graph creation. Expose the symbolic
			// reference and its pending metadata key before opening a write.
			metadata[key] = nil
		}
		fields := map[string]any{
			"title": node.Title, "description": node.Description, "issue_type": issueType,
			"status": types.StatusOpen, "priority": priority, "labels": node.Labels,
			"metadata": metadata, "ephemeral": opts.Ephemeral, "no_history": opts.NoHistory,
			"assignee": node.Assignee, "assign_after_create": node.AssignAfterCreate,
			"key": node.Key, "parent_key": node.ParentKey, "parent_id": node.ParentID,
		}
		if len(node.MetadataRefs) > 0 {
			fields["metadata_refs"] = node.MetadataRefs
		}
		var edges []GraphApplyEdge
		for _, edge := range plan.Edges {
			if edge.FromKey == node.Key {
				edges = append(edges, edge)
			}
		}
		if len(edges) > 0 {
			fields["dependencies"] = edges
		}
		changes = append(changes, writeCheckIssue{Change: map[string]any{"fields": fields}})
	}
	return runWriteCheck(ctx, file, writeCheckRequest{Kind: "create", Issues: changes})
}

func writeCheckChange(issue *types.Issue, change map[string]any) writeCheckIssue {
	metadata := issue.Metadata
	if len(metadata) == 0 || string(metadata) == "null" {
		metadata = json.RawMessage("{}")
	}
	return writeCheckIssue{
		ID: issue.ID,
		Before: &writeCheckBefore{
			Status: issue.Status, Metadata: metadata, Labels: append([]string{}, issue.Labels...),
			Description: issue.Description, Notes: issue.Notes,
		},
		Change: change,
	}
}

func checkIssueBatch(ctx context.Context, kind string, ids []string, lookup func(string) (*types.Issue, error), change func(int, *types.Issue) (map[string]any, error)) error {
	file := writeCheckExecutable()
	if file == "" {
		return nil
	}
	return checkIssueBatchWithFile(ctx, file, kind, ids, lookup, change)
}

func checkIssueBatchWithFile(ctx context.Context, file, kind string, ids []string, lookup func(string) (*types.Issue, error), change func(int, *types.Issue) (map[string]any, error)) error {
	var changes []writeCheckIssue
	for i, id := range ids {
		issue, err := lookup(id)
		if err != nil {
			return HandleErrorRespectJSON("%v", err)
		}
		if issue == nil {
			continue
		}
		fields, err := change(i, issue)
		if err != nil {
			return err
		}
		if fields != nil {
			changes = append(changes, writeCheckChange(issue, fields))
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return runWriteCheck(ctx, file, writeCheckRequest{Kind: kind, Issues: changes})
}

func writeCheckClose(reasons []string) func(int, *types.Issue) (map[string]any, error) {
	return func(i int, _ *types.Issue) (map[string]any, error) {
		return map[string]any{"status": types.StatusClosed, "close_reason": reasonForCloseIndex(reasons, i)}, nil
	}
}

func writeCheckReopen(eligible func(types.Status) bool) func(int, *types.Issue) (map[string]any, error) {
	return func(_ int, issue *types.Issue) (map[string]any, error) {
		if !eligible(issue.Status) {
			return nil, nil
		}
		return map[string]any{"status": types.StatusOpen, "close_reason": ""}, nil
	}
}

func resolveWriteCheckIssue(ctx context.Context, id string) (*types.Issue, error) {
	result, err := resolveAndGetIssueWithRouting(ctx, store, id)
	if err != nil {
		return nil, nil // Preserve the mutation command's own handling of unresolved IDs.
	}
	defer result.Close()
	return result.Issue, nil
}

func proxiedWriteCheckLabels(ctx context.Context, uw uow.UnitOfWork, id string, isWisp bool) ([]string, error) {
	if isWisp {
		return uw.LabelUseCase().GetWispLabels(ctx, id)
	}
	return uw.LabelUseCase().GetLabels(ctx, id)
}

func resolveProxiedWriteCheckIssue(ctx context.Context, uw uow.UnitOfWork, id string) (*types.Issue, error) {
	issue, isWisp := proxiedResolveIssueOrWisp(ctx, uw, id)
	if issue == nil {
		return nil, nil
	}

	labels, err := proxiedWriteCheckLabels(ctx, uw, issue.ID, isWisp)
	if err != nil {
		return nil, err
	}
	snapshot := *issue
	snapshot.Labels = labels
	return &snapshot, nil
}

func checkDirectUpdate(ctx context.Context, file string, ids []string, updates map[string]any, claim, clearDeferStatus bool) error {
	in := &updateInput{
		fields:           make(map[string]any),
		claim:            claim,
		clearDeferStatus: clearDeferStatus,
	}
	for _, key := range []string{"status", "description", "notes"} {
		if v, ok := updates[key]; ok {
			in.fields[key] = v
		}
	}
	in.appendNotes, in.hasAppendNotes = updates["append_notes"].(string)
	in.mergeMetadataIn, _ = updates["metadata"].(json.RawMessage)
	in.setMetadata, _ = updates["_set_metadata"].([]string)
	in.setMetadataJSON, _ = updates["_set_metadata_json"].([]string)
	in.unsetMetadata, _ = updates["_unset_metadata"].([]string)
	in.unsetMetaPrefix, _ = updates["_unset_metadata_prefix"].([]string)
	in.addLabels, _ = updates["add_labels"].([]string)
	in.removeLabels, _ = updates["remove_labels"].([]string)
	if set, ok := updates["set_labels"].([]string); ok && len(set) > 0 {
		in.setLabels = &set
	}
	return checkIssueBatchWithFile(ctx, file, "update", ids, func(id string) (*types.Issue, error) {
		return resolveWriteCheckIssue(ctx, id)
	}, func(_ int, issue *types.Issue) (map[string]any, error) {
		if validateIssueUpdatable(issue.ID, issue) != nil {
			return nil, nil
		}
		spec, err := buildUpdateSpecForIssue(issue, in)
		if err != nil {
			return nil, HandleErrorRespectJSON("%v", err)
		}
		return writeCheckUpdate(issue, spec.Fields, in)
	})
}

func writeCheckUpdate(issue *types.Issue, fields map[string]any, in *updateInput) (map[string]any, error) {
	change := make(map[string]any, len(fields))
	for _, key := range []string{"status", "description", "notes", "close_reason"} {
		if value, ok := fields[key]; ok {
			change[key] = value
		}
	}
	if in.claim {
		if _, hasStatus := change["status"]; !hasStatus {
			change["status"] = types.StatusInProgress
		}
	}

	addLabels := slices.Clone(in.addLabels)
	removeLabels := slices.Clone(in.removeLabels)
	if in.setLabels != nil {
		addLabels = append(addLabels, (*in.setLabels)...)
		for _, label := range issue.Labels {
			if !slices.Contains(addLabels, label) {
				removeLabels = append(removeLabels, label)
			}
		}
	}
	if len(addLabels) > 0 {
		change["add_labels"] = addLabels
	}
	if len(removeLabels) > 0 {
		change["remove_labels"] = removeLabels
	}

	var set map[string]json.RawMessage
	switch {
	case len(in.mergeMetadataIn) > 0:
		if err := json.Unmarshal(in.mergeMetadataIn, &set); err != nil {
			return nil, err
		}
	case len(in.setMetadata) > 0 || len(in.setMetadataJSON) > 0:
		raw, err := applyMetadataEditsWithJSON(nil, in.setMetadata, in.setMetadataJSON, nil, nil)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &set); err != nil {
			return nil, err
		}
	}
	unset := slices.Clone(in.unsetMetadata)
	if len(in.unsetMetaPrefix) > 0 {
		var existing map[string]json.RawMessage
		if len(issue.Metadata) > 0 {
			if err := json.Unmarshal(issue.Metadata, &existing); err != nil {
				return nil, err
			}
		}
		for _, prefix := range in.unsetMetaPrefix {
			for key := range existing {
				if strings.HasPrefix(key, prefix) {
					unset = append(unset, key)
				}
			}
			for key := range set {
				if strings.HasPrefix(key, prefix) {
					unset = append(unset, key)
				}
			}
		}
	}
	for _, key := range unset {
		delete(set, key)
	}
	if len(set) > 0 {
		change["set_metadata"] = set
	}
	if len(unset) > 0 {
		sort.Strings(unset)
		change["unset_metadata"] = slices.Compact(unset)
	}
	return change, nil
}

func checkGitWrite(ctx context.Context, hook string, args []string) (io.Reader, error) {
	file := writeCheckExecutable()
	if file == "" {
		return os.Stdin, nil
	}

	repoRoot, _ := git.GetMainRepoRoot()
	gitInput := &writeCheckGit{RepoRoot: repoRoot, WorktreeRoot: git.GetRepoRoot()}
	request := writeCheckRequest{Kind: "git_pre_commit", Git: gitInput}
	var stdin io.Reader = os.Stdin
	if hook == "pre-push" {
		request.Kind = "git_pre_push"
		remote := ""
		if len(args) > 0 {
			remote = args[0]
		}
		gitInput.Remote = &remote

		var input []byte
		if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
			var readErr error
			input, readErr = io.ReadAll(os.Stdin)
			if readErr != nil {
				return nil, fmt.Errorf("reading pre-push refs: %w", readErr)
			}
			stdin = bytes.NewReader(input)
		}

		refs := make([]writeCheckGitRef, 0)
		for _, line := range strings.Split(strings.TrimSpace(string(input)), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 4 {
				return nil, fmt.Errorf("invalid pre-push ref line: expected four fields")
			}
			refs = append(refs, writeCheckGitRef{LocalRef: fields[0], LocalSHA: fields[1], RemoteRef: fields[2], RemoteSHA: fields[3]})
		}
		gitInput.Refs = &refs
	}
	return stdin, runWriteCheck(ctx, file, request)
}
