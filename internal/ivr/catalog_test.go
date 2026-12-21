package ivr

import (
	"encoding/json"
	"testing"
)

func TestCatalogCoversEveryKind(t *testing.T) {
	catalog := Catalog()
	names := KindNames()
	if len(catalog.Kinds) != len(names) {
		t.Fatalf("catalog has %d kinds, registry has %d", len(catalog.Kinds), len(names))
	}
	byName := make(map[string]KindInfo, len(catalog.Kinds))
	for i, kind := range catalog.Kinds {
		if kind.Name != names[i] {
			t.Fatalf("kind %d = %q, want %q", i, kind.Name, names[i])
		}
		byName[kind.Name] = kind
		if len(kind.Outcomes) == 0 && !kind.EndsRun {
			t.Fatalf("kind %s has no outcomes and does not end the run", kind.Name)
		}
	}
	if catalog.Limits.MaxNodes != MaxFlowNodes || catalog.Limits.MaxExports != maxFlowExports {
		t.Fatalf("unexpected limits %+v", catalog.Limits)
	}
	if len(catalog.Limits.CallAttributes) == 0 {
		t.Fatal("call attributes missing")
	}

	playback := byName["playback"]
	sound := findField(t, playback, "sound")
	if !sound.Required || !sound.Template || sound.Type != "string" || sound.Pattern != "sound" {
		t.Fatalf("unexpected playback.sound: %+v", sound)
	}
	timeout := findField(t, playback, "timeout_seconds")
	if timeout.Type != "seconds" || timeout.Min == nil || *timeout.Min != 1 ||
		timeout.Max == nil || *timeout.Max != 300 || string(timeout.Default) != "60" {
		t.Fatalf("unexpected playback.timeout_seconds: %+v", timeout)
	}

	condition := byName["condition"]
	if in := findField(t, condition, "in"); in.Type != "scalar_list" {
		t.Fatalf("condition.in type = %q", in.Type)
	}
	if empty := findField(t, condition, "empty"); empty.Type != "bool" {
		t.Fatalf("condition.empty type = %q", empty.Type)
	}

	transfer := byName["transfer"]
	mode := findField(t, transfer, "transfer_mode")
	if len(mode.Enum) != 2 || mode.Enum[0] != "device" || mode.Enum[1] != "dialplan" {
		t.Fatalf("unexpected transfer_mode enum %+v", mode)
	}

	subflow := byName["subflow"]
	if inputs := findField(t, subflow, "inputs"); inputs.Type != "string_map" {
		t.Fatalf("subflow.inputs type = %q", inputs.Type)
	}

	queue := byName["queue"]
	foundDigit := false
	for _, outcome := range queue.Outcomes {
		if outcome.Value == ResultDigit {
			foundDigit = true
		}
	}
	if !foundDigit {
		t.Fatal("queue catalog missing @digit outcome")
	}

	if _, err := json.Marshal(catalog); err != nil {
		t.Fatalf("catalog does not marshal: %v", err)
	}
}

func findField(t *testing.T, kind KindInfo, name string) FieldInfo {
	t.Helper()
	for _, field := range kind.Fields {
		if field.Name == name {
			return field
		}
	}
	t.Fatalf("kind %s has no field %s", kind.Name, name)
	return FieldInfo{}
}

func TestIssueCarriesFieldAndTransitionLocation(t *testing.T) {
	missingDef := &FlowDef{
		Name:  "locate",
		Start: "play",
		Nodes: []NodeDef{
			{ID: "play", Runnable: "playback", Arguments: json.RawMessage(`{}`)},
			{ID: "bye", Runnable: "hangup"},
		},
	}
	_, lint := Compile(missingDef)
	foundMissing := false
	for _, issue := range lint.Errors {
		if issue.NodeID == "play" && issue.Code == "MISSING_SOUND" && issue.Field == "sound" {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("missing field location in %+v", lint.Errors)
	}

	edgeDef := &FlowDef{
		Name:  "locate edge",
		Start: "play",
		Nodes: []NodeDef{
			{
				ID:        "play",
				Runnable:  "playback",
				Arguments: json.RawMessage(`{"sound":"spec/a.wav"}`),
				Transitions: []Transition{
					{Result: "@success", Next: "bye"},
					{Result: "@bogus", Next: "bye"},
				},
			},
			{ID: "bye", Runnable: "hangup"},
		},
	}
	_, lint = Compile(edgeDef)
	foundEdge := false
	for _, issue := range lint.Errors {
		if issue.NodeID == "play" && issue.Code == "IMPOSSIBLE_TRANSITION" &&
			issue.TransitionResult == "@bogus" {
			foundEdge = true
		}
	}
	if !foundEdge {
		t.Fatalf("missing transition location in %+v", lint.Errors)
	}
}

func TestFlowLayoutSurvivesJSONAndCompile(t *testing.T) {
	def := &FlowDef{
		Name:  "layout",
		Start: "bye",
		Nodes: []NodeDef{{ID: "bye", Runnable: "hangup"}},
		Layout: &FlowLayout{Nodes: map[string]NodePosition{
			"bye": {X: 120, Y: 64.5},
		}},
	}
	if flow, lint := Compile(def); flow == nil || !lint.Valid() {
		t.Fatalf("compile with layout failed: %+v", lint)
	}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	var decoded FlowDef
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	position := decoded.Layout.Nodes["bye"]
	if position.X != 120 || position.Y != 64.5 {
		t.Fatalf("layout lost in JSON round-trip: %+v", decoded.Layout)
	}
}
