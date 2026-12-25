package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsValidateAndNormalize(t *testing.T) {
	s := Defaults()
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	s.Permissions = "yolo"
	if err := s.Validate(); err == nil {
		t.Fatal("expected invalid permissions")
	}
	s = Defaults()
	s.Planner = "unknown"
	if err := s.Validate(); err == nil {
		t.Fatal("expected invalid planner")
	}
	s = Defaults()
	s.Keys.Help = s.Keys.Palette
	if err := s.Validate(); err == nil {
		t.Fatal("expected duplicate key error")
	}
	s = Defaults()
	s.ExecutorModel = "provider/model/with/slashes#variant"
	if err := s.Validate(); err != nil {
		t.Fatalf("multi-slash model rejected: %v", err)
	}
	s.ExecutorModel = "bad model"
	if err := s.Validate(); err == nil {
		t.Fatal("expected whitespace model error")
	}
	s = Settings{}
	s.Normalize()
	if s.Version != 1 || s.Permissions != PermissionsStandard || s.Display.Theme != "harbor" || s.Retention.MaxEvents != 2000 {
		t.Fatalf("normalize failed: %+v", s)
	}
}

func TestSaveLoadGlobalRestrictiveAndCorruptRecovery(t *testing.T) {
	dir := t.TempDir()
	s := Defaults()
	s.Planner = PlannerDemo
	s.ExecutorModel = "openrouter/anthropic/claude-sonnet#high"
	s.AutoCommit = true
	if err := SaveGlobal(dir, s); err != nil {
		t.Fatal(err)
	}
	path := GlobalPath(dir)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v", fi.Mode().Perm())
	}
	got, err := LoadGlobal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Planner != PlannerDemo || got.ExecutorModel != s.ExecutorModel || !got.AutoCommit {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err == nil {
		t.Fatal("expected parse error")
	}
	if got.Planner != "" || got.Permissions != PermissionsStandard {
		t.Fatalf("expected defaults on corrupt file: %+v", got)
	}
	// Missing dir/file is not an error.
	got, err = LoadGlobal(filepath.Join(dir, "missing"))
	if err != nil || got.Display.Theme != "harbor" {
		t.Fatalf("missing config: %+v %v", got, err)
	}
}

func TestProjectOverridesAndTrust(t *testing.T) {
	ws := t.TempDir()
	base := Defaults()
	auto := true
	perm := PermissionsAuto
	model := "p/m/x"
	p := Project{Planner: strPtr(PlannerClaude), ExecutorModel: &model, Permissions: &perm, AutoCommit: &auto, Concurrency: intPtr(2)}
	if err := SaveProject(ws, base, p); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(ProjectPath(ws))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("project file mode: %v %v", fi, err)
	}
	loaded, exists, err := LoadProject(ws)
	if err != nil || !exists || loaded.Planner == nil || *loaded.Planner != PlannerClaude {
		t.Fatalf("load project: %+v %v %v", loaded, exists, err)
	}
	if base.IsTrusted(ws) {
		t.Fatal("should not be trusted by default")
	}
	base.Trust(ws)
	if !base.IsTrusted(ws) || len(base.TrustedList()) != 1 {
		t.Fatal("trust failed")
	}
	merged, err := ApplyProject(base, loaded)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Planner != PlannerClaude || merged.ExecutorModel != model || merged.Permissions != PermissionsAuto || !merged.AutoCommit || merged.Concurrency != 2 {
		t.Fatalf("overlay failed: %+v", merged)
	}
	bad := Project{Permissions: strPtr("bad")}
	if _, err := ApplyProject(base, bad); err == nil {
		t.Fatal("expected invalid override rejection")
	}
}

func TestFavorites(t *testing.T) {
	s := Defaults()
	if s.IsFavorite("a/b") {
		t.Fatal("unexpected favorite")
	}
	if !s.ToggleFavorite("a/b") || !s.IsFavorite("a/b") {
		t.Fatal("favorite add failed")
	}
	if s.ToggleFavorite("a/b") || s.IsFavorite("a/b") {
		t.Fatal("favorite removal failed")
	}
	if s.DefaultWorkspace("/cwd") != "/cwd" {
		t.Fatal("default workspace")
	}
	s.Workspace = "/configured"
	if s.DefaultWorkspace("/cwd") != "/configured" {
		t.Fatal("configured workspace")
	}
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestValidateRejectsControlCharactersAndOptionPrefixes(t *testing.T) {
	cases := []func(*Settings){
		func(s *Settings) { s.Workspace = "/tmp/work\x1b[2J" },
		func(s *Settings) { s.ExecutorAgent = "build\x1b" },
		func(s *Settings) { s.ExecutorAgent = "-auto" },
		func(s *Settings) { s.ExecutorModel = "-auto" },
		func(s *Settings) { s.ExecutorModel = "model\x7f" },
		func(s *Settings) { s.PlannerModel = "model\u009b" },
	}
	for i, mutate := range cases {
		s := Defaults()
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, s)
		}
	}
}
