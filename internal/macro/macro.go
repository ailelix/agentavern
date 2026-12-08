// Package macro defines the set of SillyTavern and MVU macros supported by AgenTavern.
package macro

import "strings"

var supported = map[string]bool{
	// Static macros
	"char":            true,
	"user":            true,
	"description":     true,
	"personality":     true,
	"scenario":        true,
	"persona":         true,
	"mesexamples":     true,
	"mesexamplesraw":  true,
	"charprompt":      true,
	"charjailbreak":   true,
	"charinstruction": true,
	"newline":         true,
	"noop":            true,
	"original":        true,
	"model":           true,

	// Dynamic macros
	"random":                    true,
	"pick":                      true,
	"roll":                      true,
	"lastmessage":               true,
	"lastusermessage":           true,
	"lastcharmessage":           true,
	"lastmessageid":             true,
	"input":                     true,
	"time":                      true,
	"date":                      true,
	"weekday":                   true,
	"isotime":                   true,
	"isodate":                   true,
	"get_message_variable":      true,
	"get_chat_variable":         true,
	"get_character_variable":    true,
	"get_global_variable":       true,
	"format_message_variable":   true,
	"format_chat_variable":      true,
	"format_character_variable": true,
	"format_global_variable":    true,
}

// IsSupported reports whether the macro name (case-insensitive) is supported.
func IsSupported(name string) bool {
	return supported[strings.ToLower(strings.TrimSpace(name))]
}
