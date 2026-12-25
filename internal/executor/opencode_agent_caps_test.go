package executor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseAgentsCapabilitiesAndPermissions(t *testing.T) {
	data := []byte("INFO loading [agents] {config}\n" +
		`[{"id":"build","name":"Build","description":"Default agent","mode":" PRIMARY ","permissions":[` +
		`{"action":" EDIT ","resource":"*","effect":"ALLOW","extra":true},` +
		`{"action":"shell","resource":"","effect":" Ask "},` +
		`{"action":"write","resource":"src/**","effect":"DENY"}]},` +
		`{"id":"legacy","name":"Legacy","mode":""},` +
		`{"id":"explore","name":"Explore","description":"Read-only token=supersecret123 search","mode":"Subagent","hidden":true,"permissions":[` +
		`{"action":"edit","resource":"plans/*","effect":"deny"},` +
		`{"action":"grep","effect":"allow"}]},` +
		`{"id":"build","name":"Duplicate","mode":"primary"}]` + "\n")
	agents, err := ParseAgents(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 3 {
		t.Fatalf("agents=%+v", agents)
	}
	build := agents[0]
	if build.ID != "build" || build.Name != "Build" || build.Mode != "primary" || build.Hidden {
		t.Fatalf("build=%+v", build)
	}
	if len(build.Permissions) != 3 {
		t.Fatalf("build permissions=%+v", build.Permissions)
	}
	if build.Permissions[0] != (Permission{Action: "edit", Resource: "*", Effect: "allow"}) {
		t.Fatalf("perm[0]=%+v", build.Permissions[0])
	}
	if build.Permissions[1] != (Permission{Action: "shell", Resource: "", Effect: "ask"}) {
		t.Fatalf("perm[1]=%+v", build.Permissions[1])
	}
	if build.Permissions[2] != (Permission{Action: "write", Resource: "src/**", Effect: "deny"}) {
		t.Fatalf("perm[2]=%+v", build.Permissions[2])
	}

	legacy := agents[1]
	if legacy.ID != "legacy" || legacy.Mode != "" || legacy.Permissions != nil || legacy.Name != "Legacy" {
		t.Fatalf("legacy=%+v", legacy)
	}

	explore := agents[2]
	if explore.Mode != "subagent" || !explore.Hidden || explore.Name != "Explore" {
		t.Fatalf("explore=%+v", explore)
	}
	if len(explore.Permissions) != 2 {
		t.Fatalf("explore permissions=%+v", explore.Permissions)
	}
	if explore.Permissions[0] != (Permission{Action: "edit", Resource: "plans/*", Effect: "deny"}) {
		t.Fatalf("explore perm[0]=%+v", explore.Permissions[0])
	}
	if explore.Permissions[1] != (Permission{Action: "grep", Resource: "", Effect: "allow"}) {
		t.Fatalf("explore perm[1]=%+v", explore.Permissions[1])
	}
	if strings.Contains(explore.Description, "supersecret123") || !strings.Contains(explore.Description, "[REDACTED]") {
		t.Fatalf("description not redacted: %q", explore.Description)
	}
}

func TestParseAgentsPermissionsTolerantAndWrapped(t *testing.T) {
	data := []byte(`{"agents":[` +
		`{"id":"null-perms","mode":"PRIMARY","permissions":null},` +
		`{"id":"bad-type","permissions":"not-an-array"},` +
		`{"id":"mixed","mode":"all","permissions":[` +
		`{"action":"edit","resource":"*","effect":"deny"},null,"bad",{"action":"","resource":"","effect":""},` +
		`{"action":"read","resource":"docs/**","effect":"ALLOW"}]},` +
		`{"id":12,"name":"bad id type"},` +
		`"not-an-object",` +
		`{"id":"","name":"empty id"},` +
		`{"id":"mixed","name":"duplicate"}` +
		`]}`)
	agents, err := ParseAgents(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 3 {
		t.Fatalf("agents=%+v", agents)
	}
	if agents[0].ID != "null-perms" || agents[0].Mode != "primary" || agents[0].Permissions != nil {
		t.Fatalf("null-perms=%+v", agents[0])
	}
	if agents[1].ID != "bad-type" || agents[1].Permissions != nil {
		t.Fatalf("bad-type=%+v", agents[1])
	}
	if agents[2].ID != "mixed" || agents[2].Mode != "all" || len(agents[2].Permissions) != 2 {
		t.Fatalf("mixed=%+v", agents[2])
	}
	if agents[2].Permissions[0] != (Permission{Action: "edit", Resource: "*", Effect: "deny"}) ||
		agents[2].Permissions[1] != (Permission{Action: "read", Resource: "docs/**", Effect: "allow"}) {
		t.Fatalf("mixed permissions=%+v", agents[2].Permissions)
	}

	// JSON round-trip retains the new fields.
	encoded, err := json.Marshal(agents[2])
	if err != nil {
		t.Fatal(err)
	}
	var decoded AgentInfo
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Permissions) != 2 || decoded.Permissions[0].Action != "edit" {
		t.Fatalf("round-trip=%+v", decoded)
	}

	// Malformed top-level arrays that contain no usable agent objects still
	// report an error rather than a suspiciously empty catalog.
	if _, err := ParseAgents([]byte(`[1,2,3]`)); err == nil {
		t.Fatal("expected error for array with no agent objects")
	}
}
