package ivr

// DefaultFlow is a minimal smoke-test flow. It is replaced by a database-backed
// flow provider later; keeping it in code lets the Flow Actor and event
// correlation be validated against a real FreeSWITCH first.
func DefaultFlow() *Flow {
	return &Flow{
		ID:      "default",
		Name:    "default smoke flow",
		Version: 1,
		Start:   "start",
		Nodes: []Node{
			{
				ID:      "start",
				Title:   "start",
				Runable: "start",
				Nexts:   []Next{{Result: ResultSuccess, Target: "welcome"}},
			},
			{
				ID:      "welcome",
				Title:   "welcome",
				Runable: "playback",
				Args:    map[string]any{"sound": "spec/incoming_welcome.wav"},
				Nexts: []Next{
					{Result: ResultSuccess, Target: "menu"},
					{Result: ResultError, Target: "hangup"},
				},
			},
			{
				ID:      "menu",
				Title:   "main menu",
				Runable: "menu",
				Args: map[string]any{
					"sound":          "spec/playmusic_tip.wav",
					"store_variable": "menu_choice",
					"min":            1,
					"max":            1,
					"tries":          2,
					"timeout":        5000,
					"terminator":     "#",
					"invalid_sound":  "silence_stream://250",
					"regexp":         "[12]",
				},
				Nexts: []Next{
					{Result: "1", Target: "pressed"},
					{Result: "2", Target: "pressed"},
					{Result: ResultTimeout, Target: "hangup"},
					{Result: ResultError, Target: "hangup"},
				},
			},
			{
				ID:      "pressed",
				Title:   "pressed",
				Runable: "playback",
				Args:    map[string]any{"sound": "spec/incoming_welcome.wav"},
				Nexts:   []Next{{Result: ResultSuccess, Target: "hangup"}, {Result: ResultError, Target: "hangup"}},
			},
			{
				ID:      "hangup",
				Title:   "hangup",
				Runable: "hangup",
				Args:    map[string]any{"cause": "NORMAL_CLEARING"},
			},
		},
	}
}
