package ivr

// DefaultFlow is a minimal smoke-test flow. It is replaced by a database-backed
// flow provider later; keeping it in code lets the Flow Actor and event
// correlation be validated against a real FreeSWITCH first.
func DefaultFlow() *Flow {
	return &Flow{
		ID:       "default",
		Name:     "default smoke flow",
		Version:  1,
		Start:    "start",
		Fallback: "hangup",
		Nodes: []Node{
			{
				ID:          "start",
				Title:       "start",
				Runnable:    "start",
				Transitions: []Transition{{Result: ResultSuccess, Next: "welcome"}},
			},
			{
				ID:        "welcome",
				Title:     "welcome",
				Runnable:  "playback",
				Arguments: map[string]any{"sound": "spec/incoming_welcome.wav"},
				Transitions: []Transition{
					{Result: ResultSuccess, Next: "menu"},
					{Result: ResultError, Next: "hangup"},
				},
			},
			{
				ID:       "menu",
				Title:    "main menu",
				Runnable: "menu",
				Arguments: map[string]any{
					"sound":          "spec/playmusic_tip.wav",
					"store_variable": "menu_choice",
					"min":            1,
					"max":            1,
					"tries":          2,
					"timeout_ms":     5000,
					"terminator":     "#",
					"invalid_sound":  "silence_stream://250",
					"regexp":         "[12]",
				},
				Transitions: []Transition{
					{Result: "1", Next: "pressed"},
					{Result: "2", Next: "pressed"},
					{Result: ResultTimeout, Next: "hangup"},
					{Result: ResultError, Next: "hangup"},
				},
			},
			{
				ID:          "pressed",
				Title:       "pressed",
				Runnable:    "playback",
				Arguments:   map[string]any{"sound": "spec/incoming_welcome.wav"},
				Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}, {Result: ResultError, Next: "hangup"}},
			},
			{
				ID:        "hangup",
				Title:     "hangup",
				Runnable:  "hangup",
				Arguments: map[string]any{"cause": "NORMAL_CLEARING"},
			},
		},
	}
}
