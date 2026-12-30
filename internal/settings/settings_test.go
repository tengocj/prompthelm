package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultsValidateAndNormalize(t *testing.T) {
	s := Defaults()
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	if s.Planner != "" || s.PlannerModel != "" || s.ExecutorModel != "" {
		t.Fatalf("defaults should not pre-select a planner or model: %+v", s)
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
	s.ExecutorModel = "provider-b/team/model-b#high"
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

func TestExecutorAgentExplicitEmptyRoundTripsDistinctFromAuto(t *testing.T) {
	dir := t.TempDir()
	// Defaults persist Auto explicitly rather than omitting the field.
	if err := SaveGlobal(dir, Defaults()); err != nil {
		t.Fatal(err)
	}
	got, err := LoadGlobal(dir)
	if err != nil || got.ExecutorAgent != AgentAuto {
		t.Fatalf("defaults round trip agent=%q err=%v", got.ExecutorAgent, err)
	}
	// Explicit empty is the manual OpenCode default primary and must survive a
	// save/load cycle rather than reverting to Auto.
	s := Defaults()
	s.ExecutorAgent = ""
	if err := SaveGlobal(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err != nil || got.ExecutorAgent != "" {
		t.Fatalf("explicit empty round trip agent=%q err=%v", got.ExecutorAgent, err)
	}
	// A legacy settings document that omits executor_agent loads as Auto.
	legacy := `{"version":1,"planner":"demo","permissions":"standard"}`
	if err := os.WriteFile(GlobalPath(dir), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err != nil || got.ExecutorAgent != AgentAuto {
		t.Fatalf("legacy omitted agent=%q err=%v", got.ExecutorAgent, err)
	}
	// A repository override can explicitly select the default primary.
	empty := ""
	merged, err := ApplyProject(Defaults(), Project{ExecutorAgent: &empty})
	if err != nil || merged.ExecutorAgent != "" {
		t.Fatalf("project default primary override agent=%q err=%v", merged.ExecutorAgent, err)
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

func boolPtr(v bool) *bool { return &v }

func TestGitPolicyAndHandsFreeNormalizeAndProjectOverrides(t *testing.T) {
	// Legacy auto_commit=true upgrades to end.
	s := Settings{AutoCommit: true}
	s.Normalize()
	if s.GitPolicy != GitPolicyEnd || !s.AutoCommit {
		t.Fatalf("legacy normalize: %+v", s)
	}
	for _, tc := range []struct {
		policy string
		auto   bool
	}{
		{GitPolicyOff, false},
		{GitPolicyEnd, true},
		{GitPolicyStep, true},
	} {
		s := Defaults()
		s.GitPolicy = tc.policy
		s.Normalize()
		if s.AutoCommit != tc.auto {
			t.Fatalf("policy %q auto=%v want %v", tc.policy, s.AutoCommit, tc.auto)
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("policy %q invalid: %v", tc.policy, err)
		}
	}
	bad := Defaults()
	bad.GitPolicy = "sometimes"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid git policy error")
	}
	if !ValidGitPolicy(GitPolicyOff) || !ValidGitPolicy(GitPolicyEnd) || !ValidGitPolicy(GitPolicyStep) || ValidGitPolicy("bad") {
		t.Fatal("ValidGitPolicy mismatch")
	}
	if got := GitPolicies(); len(got) != 3 || got[0] != GitPolicyOff || got[2] != GitPolicyStep {
		t.Fatalf("GitPolicies=%v", got)
	}

	// Repository overrides for git_policy and hands_free apply when trusted.
	base := Defaults()
	ws := t.TempDir()
	policy := GitPolicyStep
	hf := true
	p := Project{Version: 1, GitPolicy: &policy, HandsFree: &hf}
	merged, err := ApplyProject(base, p)
	if err != nil {
		t.Fatal(err)
	}
	if merged.GitPolicy != GitPolicyStep || !merged.AutoCommit || !merged.HandsFree {
		t.Fatalf("project override merge: %+v", merged)
	}
	if err := SaveProject(ws, base, p); err != nil {
		t.Fatal(err)
	}
	loaded, exists, err := LoadProject(ws)
	if err != nil || !exists || loaded.GitPolicy == nil || *loaded.GitPolicy != GitPolicyStep || loaded.HandsFree == nil || !*loaded.HandsFree {
		t.Fatalf("project round trip: %+v exists=%v err=%v", loaded, exists, err)
	}
	// Legacy project auto_commit=false overrides an inherited end policy.
	legacy := Project{Version: 1, AutoCommit: boolPtr(false)}
	merged, err = ApplyProject(merged, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if merged.GitPolicy != GitPolicyOff || merged.AutoCommit {
		t.Fatalf("legacy project auto_commit override: %+v", merged)
	}
}

func TestDelegationDefaultLegacyFalseAndProjectOverride(t *testing.T) {
	if !Defaults().Delegation {
		t.Fatal("delegation must default to enabled")
	}
	dir := t.TempDir()
	// Legacy file omits delegation and keeps the implicit true default.
	legacy := `{"version":1,"planner":"demo","permissions":"standard"}`
	if err := os.WriteFile(GlobalPath(dir), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadGlobal(dir)
	if err != nil || !got.Delegation {
		t.Fatalf("legacy omitted delegation=%v err=%v", got.Delegation, err)
	}
	// Explicit false round-trips distinctly from the default.
	s := Defaults()
	s.Delegation = false
	if err := SaveGlobal(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err != nil || got.Delegation {
		t.Fatalf("explicit false delegation=%v err=%v", got.Delegation, err)
	}
	// Repository overrides can disable or re-enable delegation independently.
	off := false
	base := Defaults()
	merged, err := ApplyProject(base, Project{Delegation: &off})
	if err != nil || merged.Delegation {
		t.Fatalf("project false delegation=%v err=%v", merged.Delegation, err)
	}
	on := true
	merged, err = ApplyProject(merged, Project{Delegation: &on})
	if err != nil || !merged.Delegation {
		t.Fatalf("project true delegation=%v err=%v", merged.Delegation, err)
	}
	// Missing project file has no overrides and preserves base delegation.
	p, ok, err := LoadProject(t.TempDir())
	if err != nil || ok || p.Delegation != nil {
		t.Fatalf("missing project=%+v ok=%v err=%v", p, ok, err)
	}
}

func TestKeepAwakePreferenceDefaultsOffAndPersists(t *testing.T) {
	if Defaults().KeepAwake {
		t.Fatal("keep_awake must default off")
	}
	spec, ok := FieldSpecFor("keep_awake")
	if !ok || spec.Kind != FieldBool || spec.DefaultValue != "false" ||
		strings.Join(spec.Choices, ",") != "false,true" {
		t.Fatalf("keep_awake spec unexpected: %+v ok=%v", spec, ok)
	}
	dir := t.TempDir()
	s := Defaults()
	s.KeepAwake = true
	if err := SaveGlobal(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err := LoadGlobal(dir)
	if err != nil || !got.KeepAwake {
		t.Fatalf("keep_awake true round trip=%v err=%v", got.KeepAwake, err)
	}
	s.KeepAwake = false
	if err := SaveGlobal(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err != nil || got.KeepAwake {
		t.Fatalf("keep_awake false round trip=%v err=%v", got.KeepAwake, err)
	}
	// Legacy documents that omit the field load with the off default.
	legacy := `{"version":1,"planner":"demo","permissions":"standard"}`
	if err := os.WriteFile(GlobalPath(dir), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = LoadGlobal(dir)
	if err != nil || got.KeepAwake {
		t.Fatalf("legacy omitted keep_awake=%v err=%v", got.KeepAwake, err)
	}
}
