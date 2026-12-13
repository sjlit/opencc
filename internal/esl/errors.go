package esl

import "strings"

// IsGoneChannel reports whether err merely says the target channel no
// longer exists (the peer already hung up), as opposed to a real failure.
func IsGoneChannel(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such channel") ||
		strings.Contains(message, "invalid session id")
}
