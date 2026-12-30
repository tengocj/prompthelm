package settings

import (
	"strconv"
	"strings"
	"testing"
)

// setSpecValue writes a user-facing setting value onto a Settings document so
// tests can check that FieldSpecs choices/ranges agree with Validate.
func setSpecValue(s *Settings, key, value string) error {
	switch key {
	case "planner":
		s.Planner = value
	case "planner_model":
		s.PlannerModel = value
	case "executor_model":
		s.ExecutorModel = value
	case "executor_agent":
		s.ExecutorAgent = value
	case "permissions":
		s.Permissions = value
	case "git_policy":
		s.GitPolicy = value
	case "workspace":
		s.Workspace = value
	case "auto_commit":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.AutoCommit = b
	case "hands_free":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.HandsFree = b
	case "keep_awake":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.KeepAwake = b
	case "delegation":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.Delegation = b
	case "concurrency":
		n, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		s.Concurrency = n
	case "log_level":
		s.LogLevel = value
	case "theme":
		s.Display.Theme = value
	case "compact":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.Display.Compact = b
	case "transcripts":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.Privacy.Transcripts = b
	case "telemetry":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return err
		}
		s.Privacy.Telemetry = b
	case "key_palette":
		s.Keys.Palette = value
	case "key_help":
		s.Keys.Help = value
	case "retention_max_runs":
		n, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		s.Retention.MaxRuns = n
	case "retention_max_events":
		n, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		s.Retention.MaxEvents = n
	case "retention_max_disk_mb":
		n, err := strconv.Atoi(value)
		if err != nil {
			return err
		}
		s.Retention.MaxDiskMB = n
	case "favorites":
		var out []string
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		s.Favorites = out
	default:
		return &unknownKeyError{key}
	}
	return nil
}

type unknownKeyError struct{ key string }

func (e *unknownKeyError) Error() string { return "unknown key " + e.key }

func validateSpecValue(key, value string) error {
	s := Defaults()
	if err := setSpecValue(&s, key, value); err != nil {
		return err
	}
	return s.Validate()
}

func TestFieldSpecsMatchValidationDefaultsAndBounds(t *testing.T) {
	defaults := Defaults()
	expectedDefaults := map[string]string{
		"planner":               defaults.Planner,
		"planner_model":         defaults.PlannerModel,
		"executor_model":        defaults.ExecutorModel,
		"executor_agent":        defaults.ExecutorAgent,
		"permissions":           defaults.Permissions,
		"git_policy":            defaults.GitPolicy,
		"workspace":             defaults.Workspace,
		"auto_commit":           strconv.FormatBool(defaults.AutoCommit),
		"hands_free":            strconv.FormatBool(defaults.HandsFree),
		"keep_awake":            strconv.FormatBool(defaults.KeepAwake),
		"delegation":            strconv.FormatBool(defaults.Delegation),
		"concurrency":           strconv.Itoa(defaults.Concurrency),
		"log_level":             defaults.LogLevel,
		"theme":                 defaults.Display.Theme,
		"compact":               strconv.FormatBool(defaults.Display.Compact),
		"transcripts":           strconv.FormatBool(defaults.Privacy.Transcripts),
		"telemetry":             strconv.FormatBool(defaults.Privacy.Telemetry),
		"key_palette":           "ctrl+k",
		"key_help":              "?",
		"retention_max_runs":    strconv.Itoa(defaults.Retention.MaxRuns),
		"retention_max_events":  strconv.Itoa(defaults.Retention.MaxEvents),
		"retention_max_disk_mb": strconv.Itoa(defaults.Retention.MaxDiskMB),
		"favorites":             strings.Join(defaults.Favorites, ","),
	}
	specs := FieldSpecs()
	seen := map[string]bool{}
	for _, spec := range specs {
		if seen[spec.Key] {
			t.Errorf("duplicate FieldSpec %q", spec.Key)
		}
		seen[spec.Key] = true
		if spec.Label == "" || spec.Hint == "" {
			t.Errorf("%s missing label/hint: %+v", spec.Key, spec)
		}
		wantDefault, ok := expectedDefaults[spec.Key]
		if !ok {
			t.Errorf("FieldSpec %q has no default expectation in test", spec.Key)
			continue
		}
		if spec.DefaultValue != wantDefault {
			t.Errorf("%s default=%q want %q", spec.Key, spec.DefaultValue, wantDefault)
		}
		if got, ok := DefaultValue(spec.Key); !ok || got != spec.DefaultValue {
			t.Errorf("DefaultValue(%q)=%q,%v want %q", spec.Key, got, ok, spec.DefaultValue)
		}
		if got, ok := FieldSpecFor(spec.Key); !ok || got.Key != spec.Key || got.DefaultValue != spec.DefaultValue {
			t.Errorf("FieldSpecFor(%q)=%+v,%v", spec.Key, got, ok)
		}
		if err := validateSpecValue(spec.Key, spec.DefaultValue); err != nil {
			t.Errorf("%s default %q rejected by Validate: %v", spec.Key, spec.DefaultValue, err)
		}

		switch spec.Kind {
		case FieldChoice:
			if len(spec.Choices) == 0 {
				t.Errorf("%s choice spec has no choices", spec.Key)
			}
			hasDefault := false
			for _, choice := range spec.Choices {
				if choice == spec.DefaultValue {
					hasDefault = true
				}
				if err := validateSpecValue(spec.Key, choice); err != nil {
					t.Errorf("%s choice %q rejected by Validate: %v", spec.Key, choice, err)
				}
			}
			if !hasDefault {
				t.Errorf("%s choices %v omit default %q", spec.Key, spec.Choices, spec.DefaultValue)
			}
		case FieldBool:
			if strings.Join(spec.Choices, ",") != "false,true" {
				t.Errorf("%s bool choices=%v, want false,true", spec.Key, spec.Choices)
			}
			for _, choice := range spec.Choices {
				if err := validateSpecValue(spec.Key, choice); err != nil {
					t.Errorf("%s bool %q rejected: %v", spec.Key, choice, err)
				}
			}
		case FieldInt:
			if !spec.HasRange {
				t.Errorf("%s int spec missing range", spec.Key)
				continue
			}
			for _, v := range []string{strconv.Itoa(spec.Min), strconv.Itoa(spec.Max)} {
				if err := validateSpecValue(spec.Key, v); err != nil {
					t.Errorf("%s bound %s rejected: %v", spec.Key, v, err)
				}
			}
			for _, v := range []string{strconv.Itoa(spec.Min - 1), strconv.Itoa(spec.Max + 1)} {
				err := validateSpecValue(spec.Key, v)
				if err == nil {
					t.Errorf("%s out-of-range %s accepted", spec.Key, v)
				} else if !strings.Contains(err.Error(), strconv.Itoa(spec.Min)) || !strings.Contains(err.Error(), strconv.Itoa(spec.Max)) {
					t.Errorf("%s range error lacks %d..%d: %v", spec.Key, spec.Min, spec.Max, err)
				}
			}
		case FieldText:
			if spec.Format == "" {
				t.Errorf("%s text spec missing format guidance", spec.Key)
			}
		}
	}
	for key := range expectedDefaults {
		if !seen[key] {
			t.Errorf("FieldSpecs missing key %q", key)
		}
	}
	if len(specs) != len(expectedDefaults) {
		t.Errorf("FieldSpecs returned %d specs, want %d", len(specs), len(expectedDefaults))
	}

	// Choices that callers expose must be the same values Valid* accepts, so
	// TUI/CLI option displays cannot drift from validation.
	for _, tc := range []struct {
		key   string
		bad   string
		valid func(string) bool
	}{
		{"planner", "bogus", ValidPlanner},
		{"permissions", "yolo", ValidPermissions},
		{"git_policy", "sometimes", ValidGitPolicy},
		{"theme", "neon", ValidTheme},
		{"log_level", "trace", ValidLogLevel},
	} {
		for _, choice := range mustSpec(t, tc.key).Choices {
			if !tc.valid(choice) {
				t.Errorf("%s displayed choice %q not accepted by validator", tc.key, choice)
			}
		}
		if tc.valid(tc.bad) {
			t.Errorf("%s validator accepted bad value %q", tc.key, tc.bad)
		}
		if err := validateSpecValue(tc.key, tc.bad); err == nil {
			t.Errorf("%s Validate accepted bad value %q", tc.key, tc.bad)
		}
	}

	// Dynamic agent choices accept discovered names but still apply format
	// constraints from the spec.
	agentSpec := mustSpec(t, "executor_agent")
	if !agentSpec.DynamicChoices {
		t.Fatal("executor_agent must advertise dynamic discovered choices")
	}
	if err := validateSpecValue("executor_agent", "build"); err != nil {
		t.Errorf("discovered agent name rejected: %v", err)
	}
	for _, bad := range []string{"-flag", "bad\x1bname"} {
		if err := validateSpecValue("executor_agent", bad); err == nil {
			t.Errorf("executor_agent accepted invalid %q", bad)
		}
	}
	if err := validateSpecValue("executor_model", "bad model"); err == nil {
		t.Errorf("executor_model accepted whitespace")
	}
	if err := validateSpecValue("key_help", "ctrl+k"); err == nil {
		t.Errorf("key conflict accepted")
	}
}

func mustSpec(t *testing.T, key string) FieldSpec {
	t.Helper()
	spec, ok := FieldSpecFor(key)
	if !ok {
		t.Fatalf("missing FieldSpec for %q", key)
	}
	return spec
}
