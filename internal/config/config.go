// Package config loads and validates evalgate suite definitions.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Message is a single chat message in the OpenAI wire format.
type Message struct {
	Role    string `yaml:"role" json:"role"`
	Content string `yaml:"content" json:"content"`
}

// Suite is one golden dataset: a named collection of cases.
type Suite struct {
	Name        string `yaml:"suite"`
	Description string `yaml:"description"`
	Cases       []Case `yaml:"cases"`
}

// Case is one prompt plus the checks its response must satisfy.
type Case struct {
	ID       string  `yaml:"id"`
	Required bool    `yaml:"required"`
	Input    Input   `yaml:"input"`
	Checks   []Check `yaml:"checks"`
}

// Input is either a plain prompt (sent as a single user message) or a full
// messages array. Exactly one must be set.
type Input struct {
	Prompt   string    `yaml:"prompt"`
	Messages []Message `yaml:"messages"`
}

// ToMessages returns the input in chat form.
func (in Input) ToMessages() []Message {
	if len(in.Messages) > 0 {
		return in.Messages
	}
	return []Message{{Role: "user", Content: in.Prompt}}
}

// Text returns a flat text rendering of the input, used in judge prompts.
func (in Input) Text() string {
	if len(in.Messages) == 0 {
		return in.Prompt
	}
	var b strings.Builder
	for _, m := range in.Messages {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Content)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Check is one assertion against a case's response.
type Check struct {
	Type          string         `yaml:"type"`
	Value         string         `yaml:"value"`          // exact, contains, not_contains
	Pattern       string         `yaml:"pattern"`        // regex
	CaseSensitive bool           `yaml:"case_sensitive"` // exact, contains, not_contains
	Min           *float64       `yaml:"min"`            // numeric_range
	Max           *float64       `yaml:"max"`            // numeric_range
	Schema        map[string]any `yaml:"schema"`         // json_schema
	Rubric        string         `yaml:"rubric"`         // llm_judge, llm_judge_pairwise
	MinScore      int            `yaml:"min_score"`      // llm_judge, defaults to 4
}

// CheckTypes lists every supported check type.
var CheckTypes = []string{
	"exact", "contains", "not_contains", "regex",
	"json_schema", "numeric_range",
	"llm_judge", "llm_judge_pairwise",
}

func validCheckType(t string) bool {
	for _, k := range CheckTypes {
		if t == k {
			return true
		}
	}
	return false
}

// Load reads suites from the given paths. A directory contributes every
// .yaml/.yml file directly inside it, in sorted order. Suite names must be
// unique across all files.
func Load(paths []string) ([]Suite, error) {
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			entries, err := os.ReadDir(p)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if ext := filepath.Ext(e.Name()); ext == ".yaml" || ext == ".yml" {
					files = append(files, filepath.Join(p, e.Name()))
				}
			}
		} else {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no suite files found in %v", paths)
	}

	seen := map[string]string{}
	var suites []Suite
	for _, f := range files {
		s, err := LoadFile(f)
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[s.Name]; dup {
			return nil, fmt.Errorf("%s: duplicate suite name %q (also in %s)", f, s.Name, prev)
		}
		seen[s.Name] = f
		suites = append(suites, s)
	}
	return suites, nil
}

// LoadFile reads and validates a single suite file.
func LoadFile(path string) (Suite, error) {
	f, err := os.Open(path)
	if err != nil {
		return Suite{}, err
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	var s Suite
	if err := dec.Decode(&s); err != nil {
		return Suite{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := s.validate(); err != nil {
		return Suite{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s *Suite) validate() error {
	if s.Name == "" {
		return fmt.Errorf("suite name is required")
	}
	if len(s.Cases) == 0 {
		return fmt.Errorf("suite %q has no cases", s.Name)
	}
	ids := map[string]bool{}
	for i := range s.Cases {
		c := &s.Cases[i]
		if c.ID == "" {
			return fmt.Errorf("suite %q: case %d has no id", s.Name, i)
		}
		if ids[c.ID] {
			return fmt.Errorf("suite %q: duplicate case id %q", s.Name, c.ID)
		}
		ids[c.ID] = true
		if (c.Input.Prompt == "") == (len(c.Input.Messages) == 0) {
			return fmt.Errorf("suite %q case %q: input needs exactly one of prompt or messages", s.Name, c.ID)
		}
		for _, m := range c.Input.Messages {
			if m.Role == "" {
				return fmt.Errorf("suite %q case %q: message with empty role", s.Name, c.ID)
			}
		}
		if len(c.Checks) == 0 {
			return fmt.Errorf("suite %q case %q: at least one check is required", s.Name, c.ID)
		}
		for j := range c.Checks {
			if err := validateCheck(&c.Checks[j]); err != nil {
				return fmt.Errorf("suite %q case %q check %d: %w", s.Name, c.ID, j, err)
			}
		}
	}
	return nil
}

func validateCheck(ck *Check) error {
	if !validCheckType(ck.Type) {
		return fmt.Errorf("unknown check type %q (valid: %s)", ck.Type, strings.Join(CheckTypes, ", "))
	}
	switch ck.Type {
	case "exact", "contains", "not_contains":
		if ck.Value == "" {
			return fmt.Errorf("%s check requires value", ck.Type)
		}
	case "regex":
		if ck.Pattern == "" {
			return fmt.Errorf("regex check requires pattern")
		}
		if _, err := regexp.Compile(ck.Pattern); err != nil {
			return fmt.Errorf("invalid pattern: %w", err)
		}
	case "numeric_range":
		if ck.Min == nil && ck.Max == nil {
			return fmt.Errorf("numeric_range check requires min and/or max")
		}
		if ck.Min != nil && ck.Max != nil && *ck.Min > *ck.Max {
			return fmt.Errorf("numeric_range: min %g > max %g", *ck.Min, *ck.Max)
		}
	case "json_schema":
		if ck.Schema == nil {
			return fmt.Errorf("json_schema check requires schema")
		}
	case "llm_judge":
		if ck.Rubric == "" {
			return fmt.Errorf("llm_judge check requires rubric")
		}
		if ck.MinScore == 0 {
			ck.MinScore = 4
		}
		if ck.MinScore < 1 || ck.MinScore > 5 {
			return fmt.Errorf("llm_judge min_score must be in 1..5, got %d", ck.MinScore)
		}
	case "llm_judge_pairwise":
		if ck.Rubric == "" {
			return fmt.Errorf("llm_judge_pairwise check requires rubric")
		}
	}
	return nil
}
