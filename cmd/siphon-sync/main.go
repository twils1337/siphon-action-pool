package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const stateDir = ".github/siphon"

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	protectedRe = regexp.MustCompile(`(?i)GH006|GH013|protected branch`)
	companions  = map[string]map[string]string{
		"android-release": {
			"scripts/android-sign.sh": ".github/scripts/android-sign.sh",
			"scripts/semver.mjs":      ".github/scripts/semver.mjs",
		},
		"claude-replies": {"scripts/review-replies.sh": ".github/scripts/review-replies.sh"},
		"semver-label":   {"scripts/semver.mjs": ".github/scripts/semver.mjs"},
	}
	reserved = map[string]bool{
		"siphon-pool": true,
		"all":         true,
		"none":        true,
	}
)

type conflictError struct {
	msg string
}

func (e conflictError) Error() string { return e.msg }

type fileSnapshot struct {
	Text       string `json:"text"`
	Executable bool   `json:"executable"`
}

type baselineRecord struct {
	Version int                     `json:"version"`
	Files   map[string]fileSnapshot `json:"files"`
}

type reviewReport struct {
	Conflicts    map[string]string        `json:"conflicts"`
	Base         map[string]fileSnapshot  `json:"base"`
	Local        map[string]fileSnapshot  `json:"local"`
	Candidate    map[string]*fileSnapshot `json:"candidate"`
	NextBaseline *baselineRecord          `json:"next_baseline"`
}

type runner struct {
	gitFn func(args ...string) (string, string, int, error)
	ghFn  func(args ...string) (string, string, int, error)
}

func defaultRunner() *runner {
	return &runner{
		gitFn: func(args ...string) (string, string, int, error) {
			return runCmd("git", "", args...)
		},
		ghFn: func(args ...string) (string, string, int, error) {
			return runCmd("gh", "", args...)
		},
	}
}

func runCmd(name, stdin string, args ...string) (string, string, int, error) {
	cmd := exec.Command(name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			return outBuf.String(), errBuf.String(), -1, err
		}
	}
	return outBuf.String(), errBuf.String(), code, nil
}

func (r *runner) gitMust(args ...string) (string, error) {
	out, errOut, code, err := r.gitFn(args...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = fmt.Sprintf("git %s failed with exit code %d", strings.Join(args, " "), code)
		}
		return "", errors.New(msg)
	}
	return out, nil
}

func safePath(p string) (string, error) {
	if filepath.IsAbs(p) {
		return "", fmt.Errorf("Unsafe path: %s", p)
	}
	clean := filepath.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("Unsafe path: %s", p)
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return "", fmt.Errorf("Unsafe path: %s", p)
		}
	}
	cur := clean
	for cur != "." && cur != string(filepath.Separator) && cur != "" {
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("Symlinked sync path: %s", cur)
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if info, err := os.Lstat(clean); err == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("Expected a regular file: %s", p)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return clean, nil
}

func readFile(p string) (*fileSnapshot, error) {
	clean, err := safePath(p)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(clean)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("File is not valid UTF-8: %s", p)
	}
	return &fileSnapshot{
		Text:       string(data),
		Executable: info.Mode().Perm()&0o111 != 0,
	}, nil
}

func writeFile(p string, value *fileSnapshot) error {
	clean, err := safePath(p)
	if err != nil {
		return err
	}
	if value == nil {
		if err := os.Remove(clean); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if value.Executable {
		mode = 0o755
	}
	if err := os.WriteFile(clean, []byte(value.Text), mode); err != nil {
		return err
	}
	return os.Chmod(clean, mode)
}

func renderJSON(data any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func jsonFile(data any) (*fileSnapshot, error) {
	text, err := renderJSON(data)
	if err != nil {
		return nil, err
	}
	return &fileSnapshot{Text: text, Executable: false}, nil
}

func snapshotsEqual(a, b *fileSnapshot) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Text == b.Text && a.Executable == b.Executable
}

func pathsFor(name string) map[string]string {
	out := map[string]string{
		name + ".yml": ".github/workflows/" + name + ".yml",
	}
	for src, dst := range companions[name] {
		out[src] = dst
	}
	return out
}

func loadBaselines() (map[string]map[string]fileSnapshot, error) {
	baselines := map[string]map[string]fileSnapshot{}
	dir := filepath.Join(stateDir, "baselines")
	if _, err := safePath(filepath.Join(dir, ".check")); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return baselines, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !namePattern.MatchString(name) || reserved[name] {
			return nil, fmt.Errorf("Invalid baseline name: %s", name)
		}
		fullPath := filepath.Join(dir, entry.Name())
		snap, err := readFile(fullPath)
		if err != nil {
			return nil, err
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(snap.Text), &raw); err != nil {
			return nil, fmt.Errorf("Invalid baseline: %s", fullPath)
		}
		var record baselineRecord
		if err := json.Unmarshal([]byte(snap.Text), &record); err != nil {
			return nil, fmt.Errorf("Invalid baseline: %s", fullPath)
		}
		if record.Version != 1 || record.Files == nil {
			return nil, fmt.Errorf("Invalid baseline: %s", fullPath)
		}
		allowed := map[string]bool{}
		for _, dst := range pathsFor(name) {
			allowed[dst] = true
		}
		var rawFiles map[string]map[string]any
		if err := json.Unmarshal(raw["files"], &rawFiles); err != nil {
			return nil, fmt.Errorf("Invalid baseline: %s", fullPath)
		}
		for dst, fields := range rawFiles {
			if !allowed[dst] {
				return nil, fmt.Errorf("Invalid baseline: %s", fullPath)
			}
			if _, ok := fields["text"].(string); !ok {
				return nil, fmt.Errorf("Invalid file snapshot: %s", fullPath)
			}
			if _, ok := fields["executable"].(bool); !ok {
				return nil, fmt.Errorf("Invalid file snapshot: %s", fullPath)
			}
		}
		baselines[name] = record.Files
	}
	return baselines, nil
}

// loadRetired lists templates recorded under .github/siphon/retired/: ones that
// disappeared upstream and whose copies were removed. Their names stay valid in
// the config, so a known removal doesn't make the selection invalid.
func loadRetired() (map[string]bool, error) {
	retired := map[string]bool{}
	dir := filepath.Join(stateDir, "retired")
	if _, err := safePath(filepath.Join(dir, ".check")); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return retired, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if !namePattern.MatchString(name) || reserved[name] {
			return nil, fmt.Errorf("Invalid retirement record name: %s", name)
		}
		retired[name] = true
	}
	return retired, nil
}

func loadConfig(path string) (string, error) {
	file, err := readFile(path)
	if err != nil {
		return "", err
	}
	if file == nil {
		return "", fmt.Errorf(
			"Config file '%s' not found. Copy config/siphon-config.yml from siphon-action-pool to '%s' in your repository root.",
			path, path,
		)
	}
	var data any
	if err := yaml.Unmarshal([]byte(file.Text), &data); err != nil {
		return "", fmt.Errorf("Invalid YAML in %s: %v", path, err)
	}
	mapping, ok := data.(map[string]any)
	if !ok {
		return "", fmt.Errorf("Config file '%s' must be a YAML mapping with an 'actions' key.", path)
	}
	actions, exists := mapping["actions"]
	if !exists {
		return "", fmt.Errorf("Config file '%s' must be a YAML mapping with an 'actions' key.", path)
	}
	if s, ok := actions.(string); ok {
		return s, nil
	}
	if list, ok := actions.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return "", fmt.Errorf("'actions' in '%s' must be a list of action names or a string ('all', 'none', or names).", path)
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, " "), nil
	}
	return "", fmt.Errorf("'actions' in '%s' must be a list of action names or a string ('all', 'none', or names).", path)
}

func selection(raw string, available, tracked map[string]bool) (map[string]bool, error) {
	names := map[string]bool{}
	for _, word := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		word = strings.TrimSuffix(word, ".yml")
		word = strings.TrimSuffix(word, ".yaml")
		if word != "" {
			names[word] = true
		}
	}
	if len(names) == 1 && names["all"] {
		out := map[string]bool{}
		for k := range available {
			out[k] = true
		}
		return out, nil
	}
	if len(names) == 1 && names["none"] {
		return map[string]bool{}, nil
	}
	var invalid []string
	badName := false
	for name := range names {
		if !available[name] && !tracked[name] {
			invalid = append(invalid, name)
		}
		if !namePattern.MatchString(name) {
			badName = true
		}
	}
	if len(names) == 0 || len(invalid) > 0 || badName {
		sort.Strings(invalid)
		var avail []string
		for k := range available {
			avail = append(avail, k)
		}
		sort.Strings(avail)
		label := strings.Join(invalid, ", ")
		if label == "" {
			label = fmt.Sprintf("%q", raw)
		}
		return nil, fmt.Errorf("Invalid actions selection: %s. Available: %s", label, strings.Join(avail, ", "))
	}
	return names, nil
}

// --- YAML-aware three-way merge ---

func unwrapDoc(node *yaml.Node) *yaml.Node {
	if node != nil && node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		return node.Content[0]
	}
	return node
}

func cloneNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, c := range n.Content {
			cp.Content[i] = cloneNode(c)
		}
	}
	return &cp
}

func decodeNode(n *yaml.Node) any {
	if n == nil {
		return nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return n.Value
	}
	return v
}

func sameValue(a, b any) bool {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			bvItem, exists := bv[k]
			if !exists || !sameValue(v, bvItem) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !sameValue(av[i], bv[i]) {
				return false
			}
		}
		return true
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	default:
		if _, ok := b.(bool); ok {
			return false
		}
		return reflect.DeepEqual(a, b)
	}
}

func sameNode(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameValue(decodeNode(a), decodeNode(b))
}

func mapGet(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func mapKeys(m *yaml.Node) []string {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	keys := make([]string, 0, len(m.Content)/2)
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i].Value)
	}
	return keys
}

func mapSet(m *yaml.Node, keyNode, valNode *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == keyNode.Value {
			m.Content[i+1] = valNode
			return
		}
	}
	m.Content = append(m.Content, cloneNode(keyNode), valNode)
}

func mapDelete(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func scalarKind(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "bool"
	case int, int64, uint64:
		return "int"
	case float64:
		return "float"
	default:
		return ""
	}
}

func configured(path []string, base, local, upstream, upstreamParent, baseParent *yaml.Node) bool {
	bv, lv, uv := decodeNode(base), decodeNode(local), decodeNode(upstream)
	lk := scalarKind(lv)
	if lk == "" || scalarKind(bv) != lk || scalarKind(uv) != lk {
		return false
	}
	if len(path) >= 2 && (path[len(path)-2] == "env" || path[len(path)-2] == "with") {
		return true
	}
	if len(path) == 5 && path[0] == "on" && (path[1] == "workflow_dispatch" || path[1] == "workflow_call") &&
		path[2] == "inputs" && path[4] == "default" {
		_, baseType := mapGet(baseParent, "type")
		_, upType := mapGet(upstreamParent, "type")
		if !sameNode(baseType, upType) {
			return false
		}
		if _, optsNode := mapGet(upstreamParent, "options"); optsNode != nil {
			opts, ok := decodeNode(optsNode).([]any)
			if !ok {
				return false
			}
			for _, opt := range opts {
				if sameValue(lv, opt) {
					return true
				}
			}
			return false
		}
		return true
	}
	return false
}

func stepIdentity(step *yaml.Node) (string, bool) {
	if step == nil || step.Kind != yaml.MappingNode {
		return "", false
	}
	if _, idNode := mapGet(step, "id"); idNode != nil {
		if s, ok := decodeNode(idNode).(string); ok && s != "" {
			return s, true
		}
	}
	if _, nameNode := mapGet(step, "name"); nameNode != nil {
		if s, ok := decodeNode(nameNode).(string); ok && s != "" {
			return s, true
		}
	}
	return "", false
}

func appendSteps(before, current, upstream *yaml.Node) *yaml.Node {
	if before.Kind != yaml.SequenceNode || current.Kind != yaml.SequenceNode || upstream.Kind != yaml.SequenceNode {
		return nil
	}
	if len(upstream.Content) <= len(before.Content) {
		return nil
	}
	for i := range before.Content {
		if !sameNode(upstream.Content[i], before.Content[i]) {
			return nil
		}
	}
	added := upstream.Content[len(before.Content):]
	addedIDs := map[string]bool{}
	for _, step := range added {
		id, ok := stepIdentity(step)
		if !ok || addedIDs[id] {
			return nil
		}
		addedIDs[id] = true
	}
	for _, step := range current.Content {
		if id, ok := stepIdentity(step); ok && addedIDs[id] {
			return nil
		}
	}
	result := cloneNode(current)
	for _, step := range added {
		result.Content = append(result.Content, cloneNode(step))
	}
	return result
}

func mergeMapping(base, local, upstream *yaml.Node, path []string) (*yaml.Node, error) {
	if len(path) == 4 && path[0] == "on" && (path[1] == "workflow_dispatch" || path[1] == "workflow_call") &&
		path[2] == "inputs" {
		if _, localDefault := mapGet(local, "default"); localDefault != nil {
			_, baseDefault := mapGet(base, "default")
			if !sameNode(localDefault, baseDefault) {
				_, baseType := mapGet(base, "type")
				_, upType := mapGet(upstream, "type")
				compatible := sameNode(baseType, upType)
				if compatible {
					if _, optsNode := mapGet(upstream, "options"); optsNode != nil {
						compatible = false
						if opts, ok := decodeNode(optsNode).([]any); ok {
							lv := decodeNode(localDefault)
							for _, opt := range opts {
								if sameValue(lv, opt) {
									compatible = true
									break
								}
							}
						}
					}
				}
				if !compatible {
					return nil, conflictError{fmt.Sprintf("Local default is no longer compatible at %s", strings.Join(path, "."))}
				}
			}
		}
	}

	result := cloneNode(local)
	seen := map[string]bool{}
	var allKeys []string
	for _, m := range []*yaml.Node{base, local, upstream} {
		for _, k := range mapKeys(m) {
			if !seen[k] {
				seen[k] = true
				allKeys = append(allKeys, k)
			}
		}
	}

	for _, key := range allKeys {
		_, before := mapGet(base, key)
		_, current := mapGet(local, key)
		upKey, upVal := mapGet(upstream, key)
		child := append(append([]string(nil), path...), key)

		if sameNode(current, upVal) || sameNode(before, upVal) {
			continue
		}
		if sameNode(before, current) {
			if upVal == nil {
				mapDelete(result, key)
			} else {
				mapSet(result, upKey, cloneNode(upVal))
			}
		} else if before != nil && current != nil && upVal != nil && configured(child, before, current, upVal, upstream, base) {
			continue
		} else if before != nil && current != nil && upVal != nil &&
			before.Kind == yaml.MappingNode && current.Kind == yaml.MappingNode && upVal.Kind == yaml.MappingNode {
			merged, err := mergeMapping(before, current, upVal, child)
			if err != nil {
				return nil, err
			}
			mapSet(result, upKey, merged)
		} else if len(child) == 3 && child[0] == "jobs" && key == "steps" &&
			before != nil && current != nil && upVal != nil {
			if steps := appendSteps(before, current, upVal); steps != nil {
				mapSet(result, upKey, steps)
				continue
			}
			return nil, conflictError{fmt.Sprintf("Overlapping change at %s", strings.Join(child, "."))}
		} else {
			return nil, conflictError{fmt.Sprintf("Overlapping change at %s", strings.Join(child, "."))}
		}
	}
	return result, nil
}

func textMerge(base, local, upstream string, ours bool) (string, bool, error) {
	dir, err := os.MkdirTemp("", "siphon-merge-*")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)

	localPath := filepath.Join(dir, "local")
	basePath := filepath.Join(dir, "base")
	upPath := filepath.Join(dir, "upstream")
	for p, content := range map[string]string{localPath: local, basePath: base, upPath: upstream} {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			return "", false, err
		}
	}
	args := []string{"merge-file", "-p"}
	if ours {
		args = append(args, "--ours")
	}
	args = append(args, localPath, basePath, upPath)
	out, errOut, code, err := runCmd("git", "", args...)
	if err != nil || code < 0 || errOut != "" {
		return "", false, errors.New("git merge-file failed")
	}
	return out, code == 0, nil
}

func yamlDocument(text string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	root := unwrapDoc(&doc)
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, errors.New("Expected a workflow with on and jobs")
	}
	_, onNode := mapGet(root, "on")
	_, jobsNode := mapGet(root, "jobs")
	if onNode == nil || (onNode.Kind != yaml.MappingNode && onNode.Kind != yaml.SequenceNode && onNode.Kind != yaml.ScalarNode) {
		return nil, errors.New("Expected a workflow with on and jobs")
	}
	if jobsNode == nil || jobsNode.Kind != yaml.MappingNode {
		return nil, errors.New("Expected a workflow with on and jobs")
	}
	return &doc, nil
}

// validateJobGraph checks that every `needs` names a job in the workflow and that
// the jobs don't need each other in a cycle. Each side of a merge can be valid on
// its own while the merge is not: a job removed locally can still be needed by a
// job added upstream.
func validateJobGraph(doc *yaml.Node) error {
	_, jobs := mapGet(unwrapDoc(doc), "jobs")
	ids := mapKeys(jobs)
	exists := map[string]bool{}
	for _, id := range ids {
		exists[id] = true
	}
	deps := map[string][]string{}
	for _, id := range ids {
		_, job := mapGet(jobs, id)
		_, needsNode := mapGet(job, "needs")
		if needsNode == nil {
			continue
		}
		var needs []string
		switch v := decodeNode(needsNode).(type) {
		case string:
			needs = []string{v}
		case []any:
			for _, item := range v {
				s, ok := item.(string)
				if !ok {
					return conflictError{fmt.Sprintf("Job %s has a needs entry that is not a job name", id)}
				}
				needs = append(needs, s)
			}
		default:
			return conflictError{fmt.Sprintf("Job %s has needs that is not a job name or list", id)}
		}
		for _, dep := range needs {
			if !exists[dep] {
				return conflictError{fmt.Sprintf("Job %s needs job %s, which is not in the workflow", id, dep)}
			}
		}
		deps[id] = needs
	}

	const (
		unvisited = iota
		visiting
		done
	)
	state := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return conflictError{fmt.Sprintf("Jobs need each other in a cycle through %s", id)}
		case done:
			return nil
		}
		state[id] = visiting
		for _, dep := range deps[id] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = done
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

// validateWorkflow checks that a workflow parses with `on` and `jobs` and that
// its job graph is consistent.
func validateWorkflow(text string) error {
	doc, err := yamlDocument(text)
	if err != nil {
		return err
	}
	return validateJobGraph(doc)
}

// validateScript checks the syntax of a companion script: Node for .mjs, else Bash.
func validateScript(path, text string) error {
	if filepath.Ext(path) != ".mjs" {
		if _, _, code, err := runCmd("bash", text, "-n"); err != nil || code != 0 {
			return conflictError{"Companion script did not pass Bash syntax validation"}
		}
		return nil
	}
	// Node only checks a module's syntax from a file.
	dir, err := os.MkdirTemp("", "siphon-script-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "script.mjs")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return err
	}
	if _, _, code, err := runCmd("node", "", "--check", file); err != nil || code != 0 {
		return conflictError{"Companion script did not pass Node syntax validation"}
	}
	return nil
}

func encodeYAML(doc *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func workflowMerge(base, local, upstream string) (string, error) {
	localDoc, err := yamlDocument(local)
	if err != nil {
		return "", err
	}
	baseDoc, err := yamlDocument(base)
	if err != nil {
		return "", err
	}
	upDoc, err := yamlDocument(upstream)
	if err != nil {
		return "", err
	}
	expectedRoot, err := mergeMapping(unwrapDoc(baseDoc), unwrapDoc(localDoc), unwrapDoc(upDoc), nil)
	if err != nil {
		return "", err
	}
	// A textual merge keeps comments and formatting intact when its structure matches.
	if textual, clean, err := textMerge(base, local, upstream, false); err == nil && clean {
		if parsed, err := yamlDocument(textual); err == nil && sameNode(expectedRoot, unwrapDoc(parsed)) {
			return textual, nil
		}
	}
	outDoc := &yaml.Node{
		Kind:        yaml.DocumentNode,
		HeadComment: localDoc.HeadComment,
		FootComment: localDoc.FootComment,
		Content:     []*yaml.Node{expectedRoot},
	}
	return encodeYAML(outDoc)
}

func mergeFile(path string, base, local, upstream *fileSnapshot) (*fileSnapshot, error) {
	if snapshotsEqual(local, upstream) || snapshotsEqual(base, upstream) {
		return local, nil
	}
	if snapshotsEqual(base, local) {
		return upstream, nil
	}
	if base == nil || local == nil || upstream == nil {
		return nil, conflictError{"Independent addition, deletion, or pre-existing customization"}
	}
	var text string
	if strings.HasPrefix(path, ".github/workflows/") {
		merged, err := workflowMerge(base.Text, local.Text, upstream.Text)
		if err != nil {
			var ce conflictError
			if errors.As(err, &ce) {
				return nil, ce
			}
			return nil, conflictError{fmt.Sprintf("Could not safely merge: %v", err)}
		}
		text = merged
	} else {
		merged, clean, err := textMerge(base.Text, local.Text, upstream.Text, false)
		if err != nil {
			return nil, conflictError{fmt.Sprintf("Could not safely merge: %v", err)}
		}
		if !clean {
			return nil, conflictError{"Overlapping edits"}
		}
		text = merged
	}
	executable := local.Executable
	if local.Executable == base.Executable {
		executable = upstream.Executable
	}
	return &fileSnapshot{Text: text, Executable: executable}, nil
}

func propose(templatesDir, requested string) (map[string]*fileSnapshot, map[string]*fileSnapshot, error) {
	info, err := os.Stat(templatesDir)
	if err != nil || !info.IsDir() {
		return nil, nil, errors.New("Could not locate the pool's templates")
	}
	baselines, err := loadBaselines()
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(templatesDir)
	if err != nil {
		return nil, nil, err
	}
	available := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yml") {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ".yml")
		if namePattern.MatchString(stem) && !reserved[stem] {
			available[stem] = true
		}
	}
	retired, err := loadRetired()
	if err != nil {
		return nil, nil, err
	}
	tracked := map[string]bool{}
	for k := range baselines {
		tracked[k] = true
	}
	known := map[string]bool{}
	for k := range tracked {
		known[k] = true
	}
	for k := range retired {
		known[k] = true
	}
	selected, err := selection(requested, available, known)
	if err != nil {
		return nil, nil, err
	}

	allNamesMap := map[string]bool{}
	for k := range selected {
		allNamesMap[k] = true
	}
	for k := range baselines {
		allNamesMap[k] = true
	}
	for k := range retired {
		allNamesMap[k] = true
	}
	retirementMarker, err := jsonFile(map[string]int{"version": 1})
	if err != nil {
		return nil, nil, err
	}
	allNames := make([]string, 0, len(allNamesMap))
	for k := range allNamesMap {
		allNames = append(allNames, k)
	}
	sort.Strings(allNames)

	changes := map[string]*fileSnapshot{}
	reviews := map[string]*fileSnapshot{}

	// Templates can share a companion. Which paths the selected templates still
	// bring decides whether deselecting another one may remove its copy.
	wanted := map[string]bool{}
	for name := range selected {
		if !available[name] {
			continue
		}
		for src, dst := range pathsFor(name) {
			if info, err := os.Stat(filepath.Join(templatesDir, src)); err == nil && info.Mode().IsRegular() {
				wanted[dst] = true
			}
		}
	}

	// Files of templates whose changes wait for a review, so they stay as they are.
	held := map[string]bool{}

	for _, name := range allNames {
		paths := pathsFor(name)
		baseline := baselines[name]
		if baseline == nil {
			baseline = map[string]fileSnapshot{}
		}
		statePath := filepath.ToSlash(filepath.Join(stateDir, "baselines", name+".json"))
		reviewPath := filepath.ToSlash(filepath.Join(stateDir, "review", name+".json"))
		retiredPath := filepath.ToSlash(filepath.Join(stateDir, "retired", name+".json"))
		// A template still selected after it disappeared upstream is retired.
		wantRetired := selected[name] && !available[name]

		if !tracked[name] && !(selected[name] && available[name]) {
			// Nothing installed: only the retirement record may need updating.
			if retired[name] && !wantRetired {
				changes[retiredPath] = nil
			} else if wantRetired {
				fmt.Printf("%s: retired upstream; you can remove it from the config\n", name)
			}
			continue
		}

		desired := map[string]fileSnapshot{}
		if selected[name] && available[name] {
			for src, dst := range paths {
				sourcePath := filepath.Join(templatesDir, src)
				if srcInfo, err := os.Stat(sourcePath); err == nil && srcInfo.Mode().IsRegular() {
					data, err := os.ReadFile(sourcePath)
					if err != nil {
						return nil, nil, err
					}
					if !utf8.Valid(data) {
						return nil, nil, fmt.Errorf("Template is not valid UTF-8: %s", sourcePath)
					}
					desired[dst] = fileSnapshot{
						Text:       string(data),
						Executable: src != name+".yml",
					}
				}
			}
		}

		// A companion that another template already installed has that template's
		// baseline, so it isn't mistaken for a pre-existing customized file.
		for p := range desired {
			if _, ok := baseline[p]; ok {
				continue
			}
			for _, other := range allNames {
				if snap, ok := baselines[other][p]; ok {
					baseline[p] = snap
					break
				}
			}
		}

		// Deselection must not touch a companion that was never owned, or that
		// another selected template still uses.
		targetSet := map[string]bool{}
		for p := range baseline {
			if _, ok := desired[p]; ok || !wanted[p] {
				targetSet[p] = true
			}
		}
		for p := range desired {
			targetSet[p] = true
		}
		targets := make([]string, 0, len(targetSet))
		for p := range targetSet {
			targets = append(targets, p)
		}
		sort.Strings(targets)

		local := map[string]fileSnapshot{}
		for _, p := range targets {
			content, err := readFile(p)
			if err != nil {
				return nil, nil, err
			}
			if content != nil {
				local[p] = *content
			}
		}

		errs := map[string]string{}
		candidate := map[string]*fileSnapshot{}

		for _, p := range targets {
			var before, current, upstream *fileSnapshot
			if v, ok := baseline[p]; ok {
				cp := v
				before = &cp
			}
			if v, ok := local[p]; ok {
				cp := v
				current = &cp
			}
			if v, ok := desired[p]; ok {
				cp := v
				upstream = &cp
			}

			val, mergeErr := mergeFile(p, before, current, upstream)
			if mergeErr == nil && val != nil && !snapshotsEqual(val, current) {
				if strings.HasPrefix(p, ".github/workflows/") {
					if err := validateWorkflow(val.Text); err != nil {
						mergeErr = err
					}
				} else if val.Executable {
					mergeErr = validateScript(p, val.Text)
				}
			}
			if mergeErr != nil {
				errs[p] = mergeErr.Error()
				if before != nil && current != nil && upstream != nil {
					if oursText, _, err := textMerge(before.Text, current.Text, upstream.Text, true); err == nil {
						candidate[p] = &fileSnapshot{Text: oursText, Executable: current.Executable}
					} else {
						candidate[p] = current
					}
				} else {
					candidate[p] = current
				}
			} else {
				candidate[p] = val
			}
		}

		workflow := candidate[".github/workflows/"+name+".yml"]
		for _, script := range companions[name] {
			if workflow != nil && strings.Contains(workflow.Text, script) {
				var companion *fileSnapshot
				if v, ok := candidate[script]; ok {
					companion = v
				} else {
					var err error
					companion, err = readFile(script)
					if err != nil {
						return nil, nil, err
					}
				}
				if companion == nil {
					errs[script] = "The updated workflow still references a missing companion script"
				}
			}
		}

		var record *baselineRecord
		if len(desired) > 0 {
			record = &baselineRecord{Version: 1, Files: desired}
		}

		if len(errs) > 0 {
			for p := range baseline {
				held[p] = true
			}
			report, err := jsonFile(reviewReport{
				Conflicts:    errs,
				Base:         baseline,
				Local:        local,
				Candidate:    candidate,
				NextBaseline: record,
			})
			if err != nil {
				return nil, nil, err
			}
			existingReview, err := readFile(reviewPath)
			if err != nil {
				return nil, nil, err
			}
			if !snapshotsEqual(existingReview, report) {
				reviews[reviewPath] = report
			}
			errKeys := make([]string, 0, len(errs))
			for k := range errs {
				errKeys = append(errKeys, k)
			}
			sort.Strings(errKeys)
			fmt.Printf("%s: needs review (%s)\n", name, strings.Join(errKeys, ", "))
			continue
		}

		for p, val := range candidate {
			var cur *fileSnapshot
			if v, ok := local[p]; ok {
				cp := v
				cur = &cp
			}
			if !snapshotsEqual(val, cur) {
				changes[p] = val
			}
		}
		var newState *fileSnapshot
		if record != nil {
			var err error
			newState, err = jsonFile(record)
			if err != nil {
				return nil, nil, err
			}
		}
		existingState, err := readFile(statePath)
		if err != nil {
			return nil, nil, err
		}
		if !snapshotsEqual(existingState, newState) {
			changes[statePath] = newState
		}
		existingReview, err := readFile(reviewPath)
		if err != nil {
			return nil, nil, err
		}
		if existingReview != nil {
			changes[reviewPath] = nil
		}
		// Record the retirement only once its copies are gone; drop the record
		// when the template is back upstream or no longer selected.
		if wantRetired && !retired[name] {
			changes[retiredPath] = retirementMarker
		} else if !wantRetired && retired[name] {
			changes[retiredPath] = nil
		}
	}
	// A workflow kept for review still needs the companion it shares with
	// another template, even when that one is being removed.
	for p := range held {
		if value, ok := changes[p]; ok && value == nil {
			delete(changes, p)
		}
	}
	return changes, reviews, nil
}

func (r *runner) commit(files map[string]*fileSnapshot, message string) error {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if err := writeFile(p, files[p]); err != nil {
			return err
		}
	}
	addArgs := append([]string{"add", "-A", "--"}, paths...)
	if _, err := r.gitMust(addArgs...); err != nil {
		return err
	}
	_, err := r.gitMust(
		"-c", "user.name=github-actions[bot]",
		"-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
		"commit", "-m", message,
	)
	return err
}

const syncMessage = "Sync workflows from Siphon Action Pool"

// skipWorkflows, in the message of the commit pushed to the default branch,
// tells GitHub not to start any workflows for it. The push is made with a
// personal or app token, so it would otherwise run the consumer's CI, and even
// the workflows it just added.
const skipWorkflows = "\n\n[skip ci]"

const reviewPrefix = "siphon/review-"

// reviewHead names the review branch after the proposal itself, so rerunning
// with the same proposal finds the same branch and pull request.
func reviewHead(proposal map[string]*fileSnapshot) (string, error) {
	fingerprint, err := renderJSON(proposal)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fingerprint))
	return reviewPrefix + hex.EncodeToString(sum[:])[:24], nil
}

// reviewPR opens (or finds) the review pull request for a proposal and returns
// its branch and URL.
func (r *runner) reviewPR(branch string, changes, reviews map[string]*fileSnapshot) (string, string, error) {
	token := os.Getenv("GH_TOKEN")
	repo := os.Getenv("GITHUB_REPOSITORY")
	if token == "" || repo == "" {
		return "", "", errors.New("Review requires the action's token input and GITHUB_REPOSITORY")
	}
	combined := map[string]*fileSnapshot{}
	for k, v := range changes {
		combined[k] = v
	}
	for k, v := range reviews {
		combined[k] = v
	}
	head, err := reviewHead(combined)
	if err != nil {
		return "", "", err
	}

	out, errOut, code, err := r.ghFn("pr", "list", "--repo", repo, "--head", head, "--base", branch, "--json", "url")
	if err != nil {
		return "", "", err
	}
	if code != 0 {
		return "", "", errors.New(strings.TrimSpace(errOut))
	}
	var prs []struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return "", "", err
	}
	if len(prs) > 0 {
		fmt.Printf("Sync review: %s\n", prs[0].URL)
		return head, prs[0].URL, nil
	}

	ref := "refs/heads/" + head
	if len(reviews) > 0 {
		if err := r.commit(reviews, "Record Siphon sync changes that need review"); err != nil {
			return "", "", err
		}
	}
	_, _, lsCode, err := r.gitFn("ls-remote", "--exit-code", "origin", ref)
	if err != nil {
		return "", "", err
	}
	switch lsCode {
	case 2:
		if _, err := r.gitMust("push", "origin", "HEAD:"+ref); err != nil {
			return "", "", err
		}
	case 0:
		// Recover from a push that succeeded before PR creation failed, without
		// rewriting the branch. Compare only the proposed paths: the default
		// branch may have moved on since, which changes the rest of the tree but
		// not the proposal.
		if _, err := r.gitMust("fetch", "--no-tags", "origin", ref); err != nil {
			return "", "", err
		}
		paths := make([]string, 0, len(combined))
		for p := range combined {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		diffArgs := append([]string{"diff", "--quiet", "HEAD", "FETCH_HEAD", "--"}, paths...)
		_, _, diffCode, err := r.gitFn(diffArgs...)
		if err != nil {
			return "", "", err
		}
		if diffCode != 0 {
			return "", "", fmt.Errorf("Cannot reuse %s: it contains different changes", head)
		}
	default:
		return "", "", fmt.Errorf("Could not check %s on origin", head)
	}

	body := "Siphon could not apply all changes automatically. Review the diff and any JSON reports under " +
		"`.github/siphon/review/`. The reports contain an inert best-effort candidate, not live workflow edits.\n\n" +
		"Resolve the listed files on this branch. For each resolved report, save `next_baseline` as " +
		"`.github/siphon/baselines/<name>.json` (delete that baseline if `next_baseline` is `null`) " +
		"and remove the report before merging."

	out, errOut, code, err = r.ghFn(
		"pr", "create", "--repo", repo, "--head", head, "--base", branch,
		"--title", "Review Siphon workflow sync", "--body", body,
	)
	if err != nil {
		return "", "", err
	}
	if code != 0 {
		return "", "", errors.New(strings.TrimSpace(errOut))
	}
	url := strings.TrimSpace(out)
	fmt.Printf("Sync review: %s\n", url)
	return head, url, nil
}

// supersede closes open review pull requests that no longer match what Siphon
// would propose (keep is the current proposal's branch, or "" if there is
// none), so a stale one can't be merged. Their branches are kept, so edits
// made on them are not lost.
func (r *runner) supersede(branch, keep, keepURL string) error {
	repo := os.Getenv("GITHUB_REPOSITORY")
	if os.Getenv("GH_TOKEN") == "" || repo == "" {
		// Without a token Siphon can't have opened review pull requests.
		return nil
	}
	out, errOut, code, err := r.ghFn(
		"pr", "list", "--repo", repo, "--base", branch, "--state", "open",
		"--json", "number,headRefName,url", "--limit", "100",
	)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("Could not list review pull requests: %s", strings.TrimSpace(errOut))
	}
	var prs []struct {
		Number      int    `json:"number"`
		HeadRefName string `json:"headRefName"`
		URL         string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return err
	}
	for _, pr := range prs {
		if !strings.HasPrefix(pr.HeadRefName, reviewPrefix) || pr.HeadRefName == keep {
			continue
		}
		reason := "Siphon no longer has changes to propose here (for example, the template was deselected or " +
			"the default branch already has these changes)."
		if keepURL != "" {
			reason = "Siphon's proposed changes have changed since this pull request was opened. They are now in " +
				keepURL + "."
		}
		comment := "Superseded: " + reason + " Closing so this proposal can't be merged. Its branch `" +
			pr.HeadRefName + "` is kept, so any edits made here are not lost."
		_, errOut, code, err := r.ghFn("pr", "close", fmt.Sprint(pr.Number), "--repo", repo, "--comment", comment)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("Could not close superseded review %s: %s", pr.URL, strings.TrimSpace(errOut))
		}
		fmt.Printf("Closed superseded review: %s\n", pr.URL)
	}
	return nil
}

func (r *runner) run() error {
	if workdir := os.Getenv("WORKDIR"); workdir != "" {
		if err := os.Chdir(workdir); err != nil {
			return err
		}
	}
	branch := os.Getenv("DEFAULT_BRANCH")
	_, _, refCode, err := r.gitFn("check-ref-format", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if branch == "" || os.Getenv("GITHUB_REF") != "refs/heads/"+branch || refCode != 0 {
		return errors.New("Run Siphon on the repository's default branch")
	}
	status, err := r.gitMust("status", "--porcelain")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("Siphon needs a clean checkout")
	}
	remoteOut, err := r.gitMust("ls-remote", "--exit-code", "origin", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	remoteFields := strings.Fields(remoteOut)
	headOut, err := r.gitMust("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if len(remoteFields) == 0 || remoteFields[0] != strings.TrimSpace(headOut) {
		return errors.New("Checkout does not match origin's default branch; rerun with a fresh checkout")
	}

	requested := strings.TrimSpace(os.Getenv("ACTIONS_LIST"))
	if requested == "" {
		cfgPath := os.Getenv("CONFIG_PATH")
		if cfgPath == "" {
			cfgPath = "siphon-config.yml"
		}
		requested, err = loadConfig(cfgPath)
		if err != nil {
			return err
		}
	}

	changes, reviews, err := propose(filepath.Join(os.Getenv("ACTION_PATH"), "templates"), requested)
	if err != nil {
		return err
	}
	// The review pull request for the current proposal, if any; every other open
	// one is superseded at the end of the run.
	var keep, keepURL string
	if len(changes) > 0 {
		if err := r.commit(changes, syncMessage+skipWorkflows); err != nil {
			return err
		}
		_, pushErr, pushCode, err := r.gitFn("push", "origin", "HEAD:refs/heads/"+branch)
		if err != nil {
			return err
		}
		if pushCode != 0 {
			if !protectedRe.MatchString(pushErr) {
				return fmt.Errorf("Could not push sync changes:\n%s", pushErr)
			}
			// In a pull request, skipped checks that the branch requires would
			// stay pending and block the merge, so let them run there.
			if _, err := r.gitMust(
				"-c", "user.name=github-actions[bot]",
				"-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
				"commit", "--amend", "-m", syncMessage,
			); err != nil {
				return err
			}
			if keep, keepURL, err = r.reviewPR(branch, changes, reviews); err != nil {
				return err
			}
			return r.supersede(branch, keep, keepURL)
		}
		fmt.Printf("Synced %d managed paths to %s.\n", len(changes), branch)
	}
	if len(reviews) > 0 {
		if keep, keepURL, err = r.reviewPR(branch, map[string]*fileSnapshot{}, reviews); err != nil {
			return err
		}
	}
	if len(changes) == 0 && len(reviews) == 0 {
		fmt.Println("No new sync changes.")
	}
	return r.supersede(branch, keep, keepURL)
}

func main() {
	if err := defaultRunner().run(); err != nil {
		fmt.Fprintf(os.Stderr, "Siphon: %s\n", err)
		os.Exit(1)
	}
}
