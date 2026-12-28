package flow

import (
	"encoding/json"
	"errors"
	"strings"
)

// Scalar is an argument that accepts a JSON string, number or boolean. The
// JSON text is kept verbatim, so a number such as 13800138000 never passes
// through float64 and comes back as 1.3800138e+10.
type Scalar string

func (s *Scalar) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	switch {
	case text == "null":
		*s = ""
	case strings.HasPrefix(text, `"`):
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*s = Scalar(value)
	case text == "true", text == "false":
		*s = Scalar(text)
	default:
		var number json.Number
		if err := json.Unmarshal(data, &number); err != nil {
			return errors.New("must be a string, number or boolean")
		}
		*s = Scalar(number.String())
	}
	return nil
}
