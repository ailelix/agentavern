package prompt

import (
	"maps"
	"time"

	"github.com/ailelix/AgenTavern/internal/ejs"
	"github.com/ailelix/AgenTavern/internal/macro"
	"github.com/ailelix/AgenTavern/internal/model"
)

// StaticMacros holds chat-invariant values for static macro substitution and
// the segment source identifier used to seed deterministic {{pick}} macros.
type StaticMacros struct {
	Char                string
	User                string
	Description         string
	Personality         string
	Scenario            string
	Persona             string
	MesExamples         string
	CharPrompt          string
	CharJailbreak       string
	CharCreatorNotes    string
	CharFirstMessage    string
	CharVersion         string
	Model               string
	Source              string
	MaxContext          int
	MaxPrompt           int
	MaxResponse         int
	LastGenerationType  string
	InstalledExtensions map[string]bool
}

func defaultInstalledExtensions() map[string]bool {
	return map[string]bool{
		"TavernHelper":       true,
		"MVU":                true,
		"ST-Prompt-Template": true,
	}
}

// StaticMacrosFrom constructs StaticMacros from a character, optional persona, and model name.
func StaticMacrosFrom(ch *model.Character, p *model.Persona, modelName string) StaticMacros {
	userName := "User"
	personaDesc := ""
	if p != nil {
		if p.Name != "" {
			userName = p.Name
		}
		personaDesc = p.Description
	}
	st := StaticMacros{
		User:                userName,
		Persona:             personaDesc,
		Model:               modelName,
		InstalledExtensions: defaultInstalledExtensions(),
	}
	if ch != nil {
		st.Char = ch.Name
		st.Description = ch.Description
		st.Personality = ch.Personality
		st.Scenario = ch.Scenario
		st.MesExamples = ch.MesExample
		st.CharPrompt = ch.SystemPrompt
		st.CharJailbreak = ch.PostHistoryInstructions
		st.CharCreatorNotes = ch.CreatorNotes
		st.CharFirstMessage = ch.FirstMes
		st.CharVersion = ch.CharacterVersion
	}
	return st
}

// MacroEnvFrom merges StaticMacros, branch messages, and an optional ejs.Renderer's Env
// into a complete macro.Env. When r provides non-empty Messages they are preferred;
// otherwise user/assistant messages from branch are used as a fallback.
func MacroEnvFrom(st StaticMacros, branch []model.Message, r *ejs.Renderer) macro.Env {
	exts := defaultInstalledExtensions()
	if len(st.InstalledExtensions) > 0 {
		maps.Copy(exts, st.InstalledExtensions)
	}
	env := macro.Env{
		Char:                st.Char,
		User:                st.User,
		Description:         st.Description,
		Personality:         st.Personality,
		Scenario:            st.Scenario,
		Persona:             st.Persona,
		MesExamples:         st.MesExamples,
		CharPrompt:          st.CharPrompt,
		CharJailbreak:       st.CharJailbreak,
		CharCreatorNotes:    st.CharCreatorNotes,
		CharFirstMessage:    st.CharFirstMessage,
		CharVersion:         st.CharVersion,
		Model:               st.Model,
		MaxContext:          st.MaxContext,
		MaxPrompt:           st.MaxPrompt,
		MaxResponse:         st.MaxResponse,
		LastGenerationType:  st.LastGenerationType,
		InstalledExtensions: exts,
	}
	if r != nil {
		re := r.Env()
		if env.Char == "" && re.CharName != "" {
			env.Char = re.CharName
		}
		if env.User == "" && re.UserName != "" {
			env.User = re.UserName
		}
		env.ChatID = re.ChatID
		env.Now = re.Now
		env.ChatVarsRaw = re.Chat
		env.Vars = macro.Vars{
			Message:   re.Message,
			Chat:      re.Chat,
			Character: re.Character,
			Global:    re.Global,
			Initial:   re.Initial,
		}
		if len(re.Messages) > 0 {
			env.Messages = make([]macro.Message, len(re.Messages))
			for i, m := range re.Messages {
				env.Messages[i] = macro.Message{
					Role:    m.Role,
					Content: m.Content,
				}
			}
		}
	}
	if len(branch) > 0 {
		var lastTime time.Time
		for i := len(branch) - 1; i >= 0; i-- {
			if !branch[i].CreatedAt.IsZero() {
				lastTime = branch[i].CreatedAt
				break
			}
		}
		env.LastMessageTime = lastTime
	}
	if len(env.Messages) == 0 && len(branch) > 0 {
		msgs := make([]macro.Message, 0, len(branch))
		for _, m := range branch {
			if m.Role != "user" && m.Role != "assistant" {
				continue
			}
			msgs = append(msgs, macro.Message{
				Role:    m.Role,
				Content: string(m.Content),
			})
		}
		env.Messages = msgs
	}
	return env
}

// IsSupportedMacro reports whether the macro name (case-insensitive) is supported by the macro engine.
func IsSupportedMacro(name string) bool {
	return macro.IsSupported(name)
}

// ExpandMacros evaluates static and dynamic macros using the pure-Go macro engine.
func ExpandMacros(text string, st StaticMacros) string {
	if text == "" {
		return ""
	}
	env := MacroEnvFrom(st, nil, nil)
	return macro.New(env).Eval(text, macro.EvalOptions{
		Source: st.Source,
	}).Text
}

// ExpandDynamicMacros evaluates only dynamic/comment/trim/variable macros while preserving static macros verbatim.
func ExpandDynamicMacros(text, source string) string {
	if text == "" {
		return ""
	}
	return macro.New(macro.Env{}).Eval(text, macro.EvalOptions{
		Source:      source,
		DynamicOnly: true,
	}).Text
}

// ExpandStaticMacros replaces only static macros while preserving dynamic and unknown macros.
func ExpandStaticMacros(text string, st StaticMacros) string {
	if text == "" {
		return ""
	}
	env := MacroEnvFrom(st, nil, nil)
	return macro.New(env).Eval(text, macro.EvalOptions{
		Source:     st.Source,
		StaticOnly: true,
	}).Text
}
