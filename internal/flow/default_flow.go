package flow

import "encoding/json"

// DefaultFlow is the built-in smoke test flow. It seeds an empty database and
// stands in when the default flow cannot be loaded.
func DefaultFlow() *FlowDef {
	return &FlowDef{
		ID:       "default",
		Name:     "default smoke flow",
		Version:  1,
		Start:    "welcome",
		Fallback: "hangup",
		Nodes: []NodeDef{
			{
				ID:          "welcome",
				Title:       "welcome",
				Runnable:    "playback",
				Arguments:   rawArgs(`{"sound":"spec/incoming_welcome.wav"}`),
				Transitions: []Transition{{Result: ResultSuccess, Next: "menu"}, {Result: ResultError, Next: "hangup"}},
			},
			{
				ID:        "menu",
				Title:     "main menu",
				Runnable:  "input",
				Arguments: rawArgs(`{"sound":"spec/playmusic_tip.wav","store_variable":"menu_choice","min":1,"max":1,"tries":2,"timeout_ms":5000,"terminator":"#","invalid_sound":"silence_stream://250","regexp":"[12]"}`),
				Transitions: []Transition{
					{Result: "1", Next: "pressed"},
					{Result: "2", Next: "pressed"},
					{Result: ResultTimeout, Next: "hangup"},
					{Result: ResultInvalid, Next: "hangup"},
					{Result: ResultError, Next: "hangup"},
				},
			},
			{
				ID:          "pressed",
				Title:       "pressed",
				Runnable:    "playback",
				Arguments:   rawArgs(`{"sound":"spec/incoming_welcome.wav"}`),
				Transitions: []Transition{{Result: ResultSuccess, Next: "hangup"}, {Result: ResultError, Next: "hangup"}},
			},
			{
				ID:        "hangup",
				Title:     "hangup",
				Runnable:  "hangup",
				Arguments: rawArgs(`{"cause":"NORMAL_CLEARING"}`),
			},
		},
	}
}

func rawArgs(object string) json.RawMessage { return json.RawMessage(object) }
