// Package cases loads and validates self-contained eval cases under cases/<kind>/<role>/<id>/,
// where kind is generic (invented) or prod (taken from a real flow run).
package cases

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Roles lists the supported evaluation roles, in the order suites run and are shown.
var Roles = []string{"review", "impl", "visual"}

// Case kinds, each a directory under the cases root. KindAll selects both.
const (
	KindGeneric = "generic"
	KindProd    = "prod"
	KindAll     = "all"
)

// Kinds lists the case kinds.
var Kinds = []string{KindGeneric, KindProd}

// Source names the repository and flow change a prod case comes from.
type Source struct {
	Repo   string `json:"repo"`
	Change string `json:"change,omitempty"`
}

// Case is one eval case's case.json plus its directory on disk.
type Case struct {
	ID          string   `json:"id"`
	Role        string   `json:"role"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Verify      []string `json:"verify,omitempty"` // impl only: shell commands that must exit 0
	Files       []string `json:"files,omitempty"`  // impl only: optional expected scope
	Source      Source   `json:"source,omitzero"`  // prod only

	Kind string `json:"-"` // set by the loader from the directory
	Dir  string `json:"-"`
}

// ReviewDefect is one labelled defect in a review case's labels.json.
type ReviewDefect struct {
	ID       string `json:"id"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitzero"`
	Severity string `json:"severity,omitempty"`
	Summary  string `json:"summary"`
}

// ReviewLabels is a review case's labels.json. Empty Defects means a clean diff.
type ReviewLabels struct {
	Defects []ReviewDefect `json:"defects"`
}

// VisualDefect is one labelled departure in a visual case's labels.json.
type VisualDefect struct {
	Summary string `json:"summary"`
}

// VisualLabels is a visual case's labels.json.
type VisualLabels struct {
	Verdict string         `json:"verdict"` // "match" or "mismatch"
	Defects []VisualDefect `json:"defects,omitempty"`
}

// Numbered gives the defects the ids D1, D2 and so on, by their place in labels.json, in the form a
// judge compares with.
func (l VisualLabels) Numbered() ReviewLabels {
	var out ReviewLabels
	for i, d := range l.Defects {
		out.Defects = append(out.Defects, ReviewDefect{ID: fmt.Sprintf("D%d", i+1), Summary: d.Summary})
	}
	return out
}

// LoadAll loads and validates cases under root/<kind>/<role>/<id>/. An empty kind or KindAll loads
// both kinds; an empty role loads every role. Invalid cases are returned in invalid rather than
// aborting discovery; an id present in both kinds is invalid whichever kind is asked for.
func LoadAll(root, kind, role string) (valid []Case, invalid []error, err error) {
	kinds := Kinds
	if kind != "" && kind != KindAll {
		if !slices.Contains(Kinds, kind) {
			return nil, nil, fmt.Errorf("unknown case kind %q: want all, generic, or prod", kind)
		}
		kinds = []string{kind}
	}
	roles := Roles
	if role != "" {
		if !slices.Contains(Roles, role) {
			return nil, nil, fmt.Errorf("unknown role %q: want one of %s", role, strings.Join(Roles, ", "))
		}
		roles = []string{role}
	}
	if _, err := os.Stat(root); err != nil {
		return nil, nil, err
	}
	generic := map[string]string{} // id -> directory, to catch a prod case reusing the id
	for _, k := range Kinds {
		for _, r := range Roles {
			ids, err := caseIDs(filepath.Join(root, k, r))
			if err != nil {
				return nil, nil, err
			}
			for _, id := range ids {
				dir := filepath.Join(root, k, r, id)
				if k == KindGeneric {
					generic[id] = dir
				} else if other, ok := generic[id]; ok {
					invalid = append(invalid, fmt.Errorf("%s: id %q is already used by %s", dir, id, other))
					continue
				}
				if !slices.Contains(kinds, k) || !slices.Contains(roles, r) {
					continue
				}
				c, problems := loadOne(dir, r, id)
				if len(problems) > 0 {
					invalid = append(invalid, fmt.Errorf("%s: %s", dir, strings.Join(problems, "; ")))
					continue
				}
				c.Kind = k
				valid = append(valid, c)
			}
		}
	}
	slices.SortFunc(valid, func(a, b Case) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Role, b.Role), cmp.Compare(a.ID, b.ID))
	})
	return valid, invalid, nil
}

// caseIDs lists the case directories in dir; a missing dir holds none.
func caseIDs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// Filter narrows cs to the comma-separated IDs in only (returning all cs when only is empty).
func Filter(cs []Case, only string) ([]Case, error) {
	if strings.TrimSpace(only) == "" {
		return cs, nil
	}
	want := map[string]bool{}
	for raw := range strings.SplitSeq(only, ",") {
		if id := strings.TrimSpace(raw); id != "" {
			want[id] = true
		}
	}
	var out []Case
	found := map[string]bool{}
	for _, c := range cs {
		if want[c.ID] {
			out = append(out, c)
			found[c.ID] = true
		}
	}
	var missing []string
	for id := range want {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("unknown case id(s): %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// LoadReviewLabels reads a review case's labels.json.
func LoadReviewLabels(dir string) (ReviewLabels, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "labels.json"))
	if err != nil {
		return ReviewLabels{}, err
	}
	var l ReviewLabels
	if err := json.Unmarshal(raw, &l); err != nil {
		return ReviewLabels{}, fmt.Errorf("labels.json: %w", err)
	}
	return l, nil
}

// LoadVisualLabels reads a visual case's labels.json.
func LoadVisualLabels(dir string) (VisualLabels, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "labels.json"))
	if err != nil {
		return VisualLabels{}, err
	}
	var l VisualLabels
	if err := json.Unmarshal(raw, &l); err != nil {
		return VisualLabels{}, fmt.Errorf("labels.json: %w", err)
	}
	return l, nil
}

func loadOne(dir, roleDir, id string) (Case, []string) {
	c := Case{Dir: dir}
	raw, err := os.ReadFile(filepath.Join(dir, "case.json"))
	if err != nil {
		return c, []string{err.Error()}
	}
	if err := json.Unmarshal(raw, &c, json.RejectUnknownMembers(true)); err != nil {
		return c, []string{"case.json: " + err.Error()}
	}
	var problems []string
	if c.ID != id {
		problems = append(problems, fmt.Sprintf("id %q does not match directory %q", c.ID, id))
	}
	if c.Role != roleDir {
		problems = append(problems, fmt.Sprintf("role %q does not match directory %q", c.Role, roleDir))
	}
	if strings.TrimSpace(c.Title) == "" {
		problems = append(problems, "title is empty")
	}
	switch c.Role {
	case "impl":
		if len(c.Verify) == 0 {
			problems = append(problems, "verify is empty")
		}
		if !isFile(filepath.Join(dir, "task.md")) {
			problems = append(problems, "missing task.md")
		}
		if !isDir(filepath.Join(dir, "fixture")) {
			problems = append(problems, "missing fixture/ directory")
		}
	case "review":
		if !isFile(filepath.Join(dir, "diff.patch")) {
			problems = append(problems, "missing diff.patch")
		}
		if _, err := LoadReviewLabels(dir); err != nil {
			problems = append(problems, err.Error())
		}
	case "visual":
		if !isFile(filepath.Join(dir, "mockup.png")) {
			problems = append(problems, "missing mockup.png")
		}
		if !isFile(filepath.Join(dir, "capture.png")) {
			problems = append(problems, "missing capture.png")
		}
		l, err := LoadVisualLabels(dir)
		if err != nil {
			problems = append(problems, err.Error())
		} else {
			if slices.ContainsFunc(l.Defects, func(d VisualDefect) bool { return strings.TrimSpace(d.Summary) == "" }) {
				problems = append(problems, "every defect needs a summary")
			}
			switch l.Verdict {
			case "match":
				if len(l.Defects) > 0 {
					problems = append(problems, "match verdict must not list defects")
				}
			case "mismatch":
				if len(l.Defects) == 0 {
					problems = append(problems, "mismatch verdict must list at least one defect")
				}
			default:
				problems = append(problems, fmt.Sprintf("verdict %q must be match or mismatch", l.Verdict))
			}
		}
	}
	return c, problems
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
