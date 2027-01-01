package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const sampleWorkflow = `name: Example
on:
  workflow_dispatch:
    inputs:
      level:
        type: choice
        options: [one, two]
        default: one
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - name: Run
        run: echo example
`

type fixture struct {
	t          *testing.T
	pool       string
	source     string
	target     string
	remote     string
	workflow   string
	dispatcher string
	config     string
	template   string
	env        map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		t:          t,
		pool:       filepath.Join(root, "pool"),
		source:     filepath.Join(root, "pool", "templates"),
		target:     filepath.Join(root, "working"),
		remote:     filepath.Join(root, "origin"),
		workflow:   ".github/workflows/sample.yml",
		dispatcher: ".github/workflows/siphon-pool.yml",
		config:     "siphon-config.yml",
	}
	f.template = filepath.Join(f.source, "sample.yml")

	if err := os.MkdirAll(f.source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.target, ".github/workflows"), 0o755); err != nil {
		t.Fatal(err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(f.target); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	f.git("init", "--bare", f.remote)
	f.git("init", "-b", "trunk")
	f.git("config", "user.name", "fixture")
	f.git("config", "user.email", "fixture@example.test")
	f.git("remote", "add", "origin", f.remote)

	f.write(f.dispatcher, "consumer dispatcher")
	f.write(f.config, "actions:\n  - sample\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.write(f.template, sampleWorkflow)

	f.env = map[string]string{
		"ACTION_PATH":       f.pool,
		"ACTIONS_LIST":      "",
		"CONFIG_PATH":       "siphon-config.yml",
		"DEFAULT_BRANCH":    "trunk",
		"GITHUB_REF":        "refs/heads/trunk",
		"GH_TOKEN":          "fixture",
		"GITHUB_REPOSITORY": "fixture/consumer",
		"WORKDIR":           "",
	}
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, errOut, code, err := runCmd("git", "", args...)
	if err != nil || code != 0 {
		f.t.Fatalf("git %v failed (%d): %v %s", args, code, err, errOut)
	}
	return strings.TrimSpace(out)
}

func (f *fixture) write(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) save() {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-m", "Fixture change")
}

func (f *fixture) syncWith(r *runner, overrides map[string]string) error {
	f.t.Helper()
	for k, v := range f.env {
		f.t.Setenv(k, v)
	}
	for k, v := range overrides {
		f.t.Setenv(k, v)
	}
	return r.run()
}

func (f *fixture) sync(overrides map[string]string) {
	f.t.Helper()
	if err := f.syncWith(newFakeGH().runner(), overrides); err != nil {
		f.t.Fatalf("sync failed: %v", err)
	}
}

type fakePR struct {
	Number      int    `json:"number"`
	HeadRefName string `json:"headRefName"`
	URL         string `json:"url"`
}

// fakeGH stands in for the gh CLI: it keeps a list of open pull requests.
type fakeGH struct {
	open        []fakePR
	created     [][]string
	closed      []int
	comments    []string
	failCreates int
	next        int
}

func newFakeGH() *fakeGH { return &fakeGH{next: 1} }

func (g *fakeGH) runner() *runner {
	r := defaultRunner()
	r.ghFn = g.call
	return r
}

func argAfter(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func (g *fakeGH) call(args ...string) (string, string, int, error) {
	if len(args) < 2 || args[0] != "pr" {
		return "", "unexpected gh call", 1, nil
	}
	switch args[1] {
	case "list":
		head := argAfter(args, "--head")
		out := []fakePR{}
		for _, pr := range g.open {
			if head == "" || pr.HeadRefName == head {
				out = append(out, pr)
			}
		}
		data, _ := json.Marshal(out)
		return string(data), "", 0, nil
	case "create":
		g.created = append(g.created, append([]string(nil), args...))
		if g.failCreates > 0 {
			g.failCreates--
			return "", "create failed", 1, nil
		}
		pr := fakePR{Number: g.next, HeadRefName: argAfter(args, "--head"), URL: fmt.Sprintf("https://example.test/pull/%d", g.next)}
		g.next++
		g.open = append(g.open, pr)
		return pr.URL + "\n", "", 0, nil
	case "close":
		n, _ := strconv.Atoi(args[2])
		g.closed = append(g.closed, n)
		g.comments = append(g.comments, argAfter(args, "--comment"))
		for i, pr := range g.open {
			if pr.Number == n {
				g.open = append(g.open[:i], g.open[i+1:]...)
				break
			}
		}
		return "", "", 0, nil
	}
	return "", "unexpected gh call", 1, nil
}

func TestInstallNoopAndMergePreserveCustomDefaults(t *testing.T) {
	f := newFixture(t)
	f.sync(nil)

	head := f.git("rev-parse", "HEAD")
	remote := strings.Fields(f.git("ls-remote", "origin", "refs/heads/trunk"))[0]
	if head != remote {
		t.Fatalf("expected HEAD %s to match remote %s", head, remote)
	}
	if message := f.git("log", "-1", "--format=%B"); !strings.Contains(message, "[skip ci]") {
		t.Fatalf("expected the pushed sync to start no workflows, got message %q", message)
	}
	if got := f.read(f.workflow); got != sampleWorkflow {
		t.Fatalf("unexpected workflow content:\n%s", got)
	}
	if got := f.read(f.dispatcher); got != "consumer dispatcher" {
		t.Fatalf("dispatcher modified: %q", got)
	}
	changes, reviews, err := propose(f.source, "all")
	if err != nil || len(changes) != 0 || len(reviews) != 0 {
		t.Fatalf("expected no-op, got changes=%d reviews=%d err=%v", len(changes), len(reviews), err)
	}

	custom := strings.ReplaceAll(sampleWorkflow, "default: one", "default: 'two'")
	custom = strings.ReplaceAll(custom, "echo example", "echo local")
	f.write(f.workflow, custom)
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")

	upstream := strings.ReplaceAll(sampleWorkflow, "[one, two]", "[one, two, three]")
	upstream = strings.ReplaceAll(upstream, "default: one", "default: three\n      extra:\n        type: boolean\n        default: false")
	upstream += "      - name: New upstream step\n        run: echo upstream\n"
	f.write(f.template, upstream)

	f.sync(nil)
	merged := f.read(f.workflow)
	for _, want := range []string{"default: 'two'", "extra:", "echo local", "echo upstream"} {
		if !strings.Contains(merged, want) {
			t.Fatalf("merged workflow missing %q:\n%s", want, merged)
		}
	}
	changes, reviews, err = propose(f.source, "sample")
	if err != nil || len(changes) != 0 || len(reviews) != 0 {
		t.Fatalf("expected clean state after merge, got changes=%d reviews=%d err=%v", len(changes), len(reviews), err)
	}
}

func TestConflictReviewReusedWithoutPushingOrAdvancingBaseline(t *testing.T) {
	f := newFixture(t)
	f.sync(nil)

	f.write(f.workflow, strings.ReplaceAll(sampleWorkflow, "echo example", "echo local"))
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	previous := f.git("rev-parse", "HEAD")

	f.write(f.template, strings.ReplaceAll(sampleWorkflow, "echo example", "echo upstream"))

	gh := newFakeGH()
	r := gh.runner()

	if err := f.syncWith(r, nil); err != nil {
		t.Fatalf("first conflict sync failed: %v", err)
	}
	f.git("reset", "--hard", previous)
	if err := f.syncWith(r, nil); err != nil {
		t.Fatalf("second conflict sync failed: %v", err)
	}

	createCalls := gh.created
	if len(gh.closed) != 0 {
		t.Fatalf("the current review must not be superseded, closed %v", gh.closed)
	}
	if len(createCalls) != 1 {
		t.Fatalf("expected 1 PR creation, got %d", len(createCalls))
	}
	for _, arg := range createCalls[0] {
		if arg == "--draft" {
			t.Fatal("review PR must not be a draft")
		}
	}

	reviewSHA := strings.Fields(f.git("ls-remote", "origin", "refs/heads/siphon/review-*"))[0]
	reportRaw := f.git("show", reviewSHA+":.github/siphon/review/sample.json")
	var report reviewReport
	if err := json.Unmarshal([]byte(reportRaw), &report); err != nil {
		t.Fatalf("invalid review JSON: %v", err)
	}
	if !strings.Contains(report.Candidate[f.workflow].Text, "echo local") {
		t.Fatalf("expected candidate to preserve local edit")
	}
	if !strings.Contains(report.NextBaseline.Files[f.workflow].Text, "echo upstream") {
		t.Fatalf("expected next_baseline to hold upstream template")
	}
	if remote := strings.Fields(f.git("ls-remote", "origin", "refs/heads/trunk"))[0]; remote != previous {
		t.Fatalf("default branch should not have advanced: got %s want %s", remote, previous)
	}
}

func TestRemovalAndIncompatibleDefaultKeepCustomizedFiles(t *testing.T) {
	f := newFixture(t)
	f.sync(nil)

	f.write(f.workflow, strings.ReplaceAll(sampleWorkflow, "default: one", "default: two"))
	f.write(f.template, strings.ReplaceAll(sampleWorkflow, "[one, two]", "[one]"))
	changes, reviews, err := propose(f.source, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 || len(reviews) != 1 {
		t.Fatalf("expected 0 changes and 1 review, got %d and %d", len(changes), len(reviews))
	}
	for _, rev := range reviews {
		if !strings.Contains(rev.Text, "no longer compatible") {
			t.Fatalf("expected incompatibility message, got: %s", rev.Text)
		}
	}
	_, noneReviews, err := propose(f.source, "none")
	if err != nil || len(noneReviews) == 0 {
		t.Fatalf("expected customized file deselection to trigger review, err=%v reviews=%d", err, len(noneReviews))
	}

	f.write(f.workflow, sampleWorkflow)
	if err := os.Remove(f.template); err != nil {
		t.Fatal(err)
	}
	changes, reviews, err = propose(f.source, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if val, ok := changes[f.workflow]; !ok || val != nil {
		t.Fatalf("expected workflow deletion, got ok=%v val=%v", ok, val)
	}
	baselinePath := ".github/siphon/baselines/sample.json"
	if val, ok := changes[baselinePath]; !ok || val != nil {
		t.Fatalf("expected baseline deletion, got ok=%v val=%v", ok, val)
	}
	if len(reviews) != 0 {
		t.Fatalf("expected no reviews on clean removal, got %d", len(reviews))
	}
}

func TestPreexistingCompanionAndUntrustedSelection(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.source, "claude-replies.yml"), sampleWorkflow)
	f.write(filepath.Join(f.source, "scripts/review-replies.sh"), "#!/usr/bin/env bash\nprintf 'safe\\n'\n")
	companion := ".github/scripts/review-replies.sh"

	f.sync(map[string]string{"ACTIONS_LIST": "sample, claude-replies"})
	info, err := os.Stat(companion)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable companion script, err=%v mode=%v", err, info)
	}

	if err := os.Remove(filepath.Join(f.source, "scripts/review-replies.sh")); err != nil {
		t.Fatal(err)
	}
	changes, _, err := propose(f.source, "sample claude-replies")
	if err != nil || changes[companion] != nil {
		t.Fatalf("expected companion deletion, err=%v val=%v", err, changes[companion])
	}

	f.write(filepath.Join(f.source, "claude-replies.yml"), strings.ReplaceAll(sampleWorkflow, "echo example", "bash "+companion))
	changes, reviews, err := propose(f.source, "sample claude-replies")
	if err != nil || len(changes) != 0 || len(reviews) != 1 {
		t.Fatalf("expected review for missing referenced companion, err=%v changes=%d reviews=%d", err, len(changes), len(reviews))
	}
	for _, rev := range reviews {
		if !strings.Contains(rev.Text, "still references") {
			t.Fatalf("unexpected review text: %s", rev.Text)
		}
	}

	if _, _, err := propose(f.source, "sample, ../other"); err == nil || !strings.Contains(err.Error(), "Invalid actions selection") {
		t.Fatalf("expected invalid selection error, got: %v", err)
	}
	if err := f.syncWith(defaultRunner(), map[string]string{"GITHUB_REF": "refs/heads/topic"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("expected default branch guard error, got: %v", err)
	}

	f.write(".github/workflows/legacy.yml", strings.ReplaceAll(sampleWorkflow, "Example", "Local"))
	f.write(filepath.Join(f.source, "legacy.yml"), sampleWorkflow)
	_, reviews, err = propose(f.source, "all")
	if err != nil || reviews[".github/siphon/review/legacy.json"] == nil {
		t.Fatalf("expected pre-existing customized workflow to require review, err=%v", err)
	}
}

func TestSharedCompanionFollowsEveryTemplateThatUsesIt(t *testing.T) {
	f := newFixture(t)
	script := ".github/scripts/semver.mjs"
	source := filepath.Join(f.source, "scripts/semver.mjs")
	uses := strings.ReplaceAll(sampleWorkflow, "echo example", "node "+script)
	f.write(filepath.Join(f.source, "semver-label.yml"), uses)
	f.write(filepath.Join(f.source, "android-release.yml"), uses)
	f.write(filepath.Join(f.source, "scripts/android-sign.sh"), "#!/usr/bin/env bash\n")
	f.write(source, "export const a = 1\n\n\n\nexport const b = 1\n")
	f.sync(map[string]string{"ACTIONS_LIST": "semver-label"})

	// Adding the second template while the shared script also changes upstream
	// is a clean update, and keeps a local edit to it.
	f.write(script, "export const a = 2\n\n\n\nexport const b = 1\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.write(source, "export const a = 1\n\n\n\nexport const b = 3\n")
	_, reviews, err := propose(f.source, "semver-label android-release")
	if err != nil || len(reviews) != 0 {
		t.Fatalf("expected a clean update, err=%v reviews=%v", err, reviews)
	}
	f.sync(map[string]string{"ACTIONS_LIST": "semver-label android-release"})
	want := "export const a = 2\n\n\n\nexport const b = 3\n"
	if got, err := os.ReadFile(script); err != nil || string(got) != want {
		t.Fatalf("unexpected merged script: %q err=%v", got, err)
	}

	// Deselecting one keeps the script for the other; deselecting both removes it.
	f.write(script, "export const a = 1\n\n\n\nexport const b = 3\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")

	// A customized workflow is kept for review, and so is the script it needs.
	customized := ".github/workflows/android-release.yml"
	f.write(customized, strings.ReplaceAll(uses, "Example", "Mine"))
	changes, reviews, err := propose(f.source, "none")
	if err != nil || len(reviews) != 1 {
		t.Fatalf("expected one review, err=%v reviews=%d", err, len(reviews))
	}
	if _, ok := changes[script]; ok {
		t.Fatal("shared script would be removed while a kept workflow uses it")
	}
	if value, ok := changes[".github/workflows/semver-label.yml"]; !ok || value != nil {
		t.Fatal("expected the unmodified workflow to be removed")
	}
	f.write(customized, uses)

	f.sync(map[string]string{"ACTIONS_LIST": "android-release"})
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("shared script was removed while still in use: %v", err)
	}
	if _, err := os.Stat(".github/workflows/semver-label.yml"); !os.IsNotExist(err) {
		t.Fatalf("expected the deselected workflow to be removed, err=%v", err)
	}
	f.sync(map[string]string{"ACTIONS_LIST": "none"})
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Fatalf("expected the unused script to be removed, err=%v", err)
	}

	if err := validateScript(script, "export const = 1\n"); err == nil {
		t.Fatal("expected invalid JavaScript to be refused")
	}
}

func TestConfigFileLoadingAndValidation(t *testing.T) {
	f := newFixture(t)
	got, err := loadConfig("siphon-config.yml")
	if err != nil || got != "sample" {
		t.Fatalf("expected 'sample', got %q err=%v", got, err)
	}
	f.write(f.config, "actions: all\n")
	if got, err = loadConfig("siphon-config.yml"); err != nil || got != "all" {
		t.Fatalf("expected 'all', got %q err=%v", got, err)
	}
	f.write(f.config, "other: []\n")
	if _, err = loadConfig("siphon-config.yml"); err == nil || !strings.Contains(err.Error(), "must be a YAML mapping with an 'actions' key") {
		t.Fatalf("expected missing actions key error, got: %v", err)
	}
	if err := os.Remove(f.config); err != nil {
		t.Fatal(err)
	}
	if _, err = loadConfig("siphon-config.yml"); err == nil || !strings.Contains(err.Error(), "Copy config/siphon-config.yml") {
		t.Fatalf("expected missing config error, got: %v", err)
	}
}

func TestProtectedBranchFallsBackToReview(t *testing.T) {
	f := newFixture(t)
	r := defaultRunner()
	realGit := r.gitFn
	r.gitFn = func(args ...string) (string, string, int, error) {
		if len(args) == 3 && args[0] == "push" && args[1] == "origin" && args[2] == "HEAD:refs/heads/trunk" {
			return "", "remote: GH013", 1, nil
		}
		return realGit(args...)
	}
	gh := newFakeGH()
	r.ghFn = gh.call
	if err := f.syncWith(r, nil); err != nil {
		t.Fatalf("expected protected branch fallback to succeed, got: %v", err)
	}
	if len(gh.open) != 1 {
		t.Fatal("expected review PR to be opened on protected branch rejection")
	}
	if message := f.git("log", "-1", "--format=%B"); message != syncMessage {
		t.Fatalf("expected the review PR's checks to run, got message %q", message)
	}
}

func TestRealPoolTemplatesAndConfigTemplate(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repoRoot); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	cfg, err := loadConfig("config/siphon-config.yml")
	if err != nil || cfg != "claude claude-pr claude-replies" {
		t.Fatalf("unexpected config/siphon-config.yml value: %q err=%v", cfg, err)
	}

	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	changes, reviews, err := propose(filepath.Join(repoRoot, "templates"), "all")
	if err != nil || len(reviews) != 0 {
		t.Fatalf("unexpected error or reviews on real templates: err=%v reviews=%d", err, len(reviews))
	}
	var workflows, scripts, baselines int
	for p := range changes {
		switch {
		case strings.HasPrefix(p, ".github/workflows/"):
			workflows++
		case strings.HasPrefix(p, ".github/scripts/"):
			scripts++
		case strings.HasPrefix(p, ".github/siphon/baselines/"):
			baselines++
		}
	}
	if workflows != 12 || scripts != 3 || baselines != 12 {
		t.Fatalf("expected 12 workflows, 3 scripts, 12 baselines; got %d, %d, %d", workflows, scripts, baselines)
	}
}

const twoJobWorkflow = `name: Example
on: push
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - run: echo check
  lint:
    runs-on: ubuntu-latest
    steps:
      - run: echo lint
`

func TestMergeThatBreaksJobGraphGoesToReview(t *testing.T) {
	f := newFixture(t)
	f.write(f.template, twoJobWorkflow)
	f.sync(nil)

	// Locally the lint job is removed; upstream adds a job that needs it.
	local := strings.Replace(twoJobWorkflow, "  lint:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo lint\n", "", 1)
	f.write(f.workflow, local)
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.write(f.template, twoJobWorkflow+"  report:\n    needs: [check, lint]\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo report\n")

	changes, reviews, err := propose(f.source, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 || len(reviews) != 1 {
		t.Fatalf("expected the merge to go to review, got changes=%d reviews=%d", len(changes), len(reviews))
	}
	for _, rev := range reviews {
		if !strings.Contains(rev.Text, "needs job lint") {
			t.Fatalf("expected a missing-job message, got: %s", rev.Text)
		}
	}
	if got := f.read(f.workflow); got != local {
		t.Fatalf("workflow must not change before review:\n%s", got)
	}
}

func TestValidateWorkflowJobGraph(t *testing.T) {
	for name, tc := range map[string]struct {
		jobs string
		want string
	}{
		"valid":   {"  a:\n    runs-on: x\n  b:\n    needs: a\n    runs-on: x\n", ""},
		"missing": {"  a:\n    needs: [b]\n    runs-on: x\n", "needs job b"},
		"cycle":   {"  a:\n    needs: b\n    runs-on: x\n  b:\n    needs: [a]\n    runs-on: x\n", "cycle"},
		"self":    {"  a:\n    needs: a\n    runs-on: x\n", "cycle"},
	} {
		err := validateWorkflow("on: push\njobs:\n" + tc.jobs)
		if tc.want == "" && err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
		if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: expected error containing %q, got %v", name, tc.want, err)
		}
	}
}

func TestRetiredTemplateDoesNotBlockLaterSyncs(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.source, "other.yml")
	f.write(other, sampleWorkflow)
	f.write(f.config, "actions: [sample, other]\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.sync(nil)

	// sample is retired upstream: its unmodified copy is removed and recorded.
	if err := os.Remove(f.template); err != nil {
		t.Fatal(err)
	}
	f.sync(nil)
	marker := ".github/siphon/retired/sample.json"
	if _, err := os.Stat(f.workflow); !os.IsNotExist(err) {
		t.Fatalf("expected retired workflow removed, err=%v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected retirement record: %v", err)
	}

	// The config still names it; other templates keep syncing.
	f.write(other, strings.ReplaceAll(sampleWorkflow, "echo example", "echo newer"))
	f.sync(nil)
	if got := f.read(".github/workflows/other.yml"); !strings.Contains(got, "echo newer") {
		t.Fatalf("expected other template to update after a retirement:\n%s", got)
	}
	changes, reviews, err := propose(f.source, "sample other")
	if err != nil || len(changes) != 0 || len(reviews) != 0 {
		t.Fatalf("expected a clean no-op, got changes=%d reviews=%d err=%v", len(changes), len(reviews), err)
	}

	// Back upstream: installed again and the record dropped.
	f.write(f.template, sampleWorkflow)
	f.sync(nil)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected retirement record removed, err=%v", err)
	}
	if got := f.read(f.workflow); got != sampleWorkflow {
		t.Fatalf("expected template reinstalled:\n%s", got)
	}

	// Retired again, then dropped from the config: the record goes too, and the
	// name is unknown again.
	if err := os.Remove(f.template); err != nil {
		t.Fatal(err)
	}
	f.sync(nil)
	f.write(f.config, "actions: [other]\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.sync(nil)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("expected retirement record removed after deselection, err=%v", err)
	}
	if _, _, err := propose(f.source, "sample"); err == nil {
		t.Fatal("expected an unknown name once the retirement record is gone")
	}
}

func TestReviewRetriedAfterDefaultBranchMoves(t *testing.T) {
	f := newFixture(t)
	f.sync(nil)
	f.write(f.workflow, strings.ReplaceAll(sampleWorkflow, "echo example", "echo local"))
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	f.write(f.template, strings.ReplaceAll(sampleWorkflow, "echo example", "echo upstream"))

	// The review branch is pushed, then creating the PR fails.
	gh := newFakeGH()
	gh.failCreates = 1
	if err := f.syncWith(gh.runner(), nil); err == nil {
		t.Fatal("expected the failed PR creation to fail the run")
	}

	// An unrelated commit lands on the default branch before the retry.
	f.git("fetch", "origin", "trunk")
	f.git("reset", "--hard", "FETCH_HEAD")
	f.write("NOTES.md", "unrelated\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")

	if err := f.syncWith(gh.runner(), nil); err != nil {
		t.Fatalf("expected the retry to reuse the review branch, got: %v", err)
	}
	if len(gh.open) != 1 || len(gh.created) != 2 {
		t.Fatalf("expected one open review after 2 create attempts, got open=%d created=%d", len(gh.open), len(gh.created))
	}
}

func TestStaleReviewSupersededWhenNoLongerProposed(t *testing.T) {
	f := newFixture(t)
	r := newFakeGH()
	run := r.runner()
	realGit := run.gitFn
	run.gitFn = func(args ...string) (string, string, int, error) {
		if len(args) == 3 && args[0] == "push" && args[2] == "HEAD:refs/heads/trunk" {
			return "", "remote: GH013", 1, nil
		}
		return realGit(args...)
	}
	resync := func() {
		t.Helper()
		f.git("fetch", "origin", "trunk")
		f.git("reset", "--hard", "FETCH_HEAD")
		if err := f.syncWith(run, nil); err != nil {
			t.Fatalf("sync failed: %v", err)
		}
	}

	// Protected branch: the install goes to a review PR.
	resync()
	if len(r.open) != 1 {
		t.Fatalf("expected an install review, got %d open", len(r.open))
	}
	first := r.open[0]

	// Rerunning with the same proposal keeps it.
	resync()
	if len(r.open) != 1 || r.open[0].Number != first.Number || len(r.closed) != 0 {
		t.Fatalf("expected the same review kept, open=%v closed=%v", r.open, r.closed)
	}

	// The template changes: a new review replaces the old one.
	f.write(f.template, strings.ReplaceAll(sampleWorkflow, "echo example", "echo v2"))
	resync()
	if len(r.open) != 1 || r.open[0].Number == first.Number || len(r.closed) != 1 || r.closed[0] != first.Number {
		t.Fatalf("expected the first review superseded, open=%v closed=%v", r.open, r.closed)
	}
	if !strings.Contains(r.comments[0], r.open[0].URL) || !strings.Contains(r.comments[0], "is kept") {
		t.Fatalf("unexpected superseded comment: %s", r.comments[0])
	}

	// Deselected before merging: nothing to propose, so the review is closed.
	f.git("fetch", "origin", "trunk")
	f.git("reset", "--hard", "FETCH_HEAD")
	f.write(f.config, "actions: none\n")
	f.save()
	f.git("push", "origin", "HEAD:refs/heads/trunk")
	resync()
	if len(r.open) != 0 || len(r.closed) != 2 {
		t.Fatalf("expected every review closed after deselection, open=%v closed=%v", r.open, r.closed)
	}
	if !strings.Contains(r.comments[1], "no longer has changes") {
		t.Fatalf("unexpected superseded comment: %s", r.comments[1])
	}
	// Review branches stay on origin.
	if refs := f.git("ls-remote", "origin", "refs/heads/siphon/review-*"); len(strings.Split(refs, "\n")) != 2 {
		t.Fatalf("expected both review branches kept, got:\n%s", refs)
	}
}
