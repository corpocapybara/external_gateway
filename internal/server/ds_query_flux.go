package server

import (
	"fmt"
	"regexp"
	"strings"
)

// The read-only guard for Flux queries (EG0115). It tokenizes the text the way
// Flux's scanner does and refuses whatever could read two ways.

// Any other key is refused: Grafana pastes options.bucket and its siblings into
// the text unescaped.
var fluxQueryKeys = map[string]bool{
	"refId": true, "datasource": true, "query": true, "rawQuery": true,
	"intervalMs": true, "maxDataPoints": true, "resultFormat": true, "hide": true,
}

// Packages that export no write and no network function under an unguarded
// name: schema's _from takes a host and is refused by name (D5).
var fluxImports = map[string]bool{
	"array": true, "date": true, "experimental/aggregate": true, "influxdata/influxdb/schema": true, "join": true,
	"math": true, "regexp": true, "strings": true, "timezone": true, "types": true,
}

// The prelude functions that write or take a host (D5). A name is refused
// wherever it stands unless fluxTokensRefusal knows a harmless form of it.
var fluxGuarded = map[string]bool{"to": true, "wideTo": true, "cardinality": true, "from": true, "buckets": true}

var fluxClosers = map[string]string{"(": ")", "[": "]", "{": "}"}

var (
	fluxIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)
	// Longest form first: a time, a duration, then a plain number.
	fluxNumber = regexp.MustCompile(`^(?:\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})?)?` +
		`|(?:\d+(?:mo|ms|us|ns|[ywdhms]))+|\d+(?:\.\d*)?)`)
	// No $: besides interpolation, Flux reads $\ as one unit, so "$\\" is not closed there.
	fluxString = regexp.MustCompile(`^"(?:[^"\\$]|\\[nrt\\"])*"`)
	fluxRegex  = regexp.MustCompile(`^/[^/"\r\n]+/`)
	fluxPunct  = regexp.MustCompile(`^(?:\|>|<-|=>|==|!=|<=|>=|=~|!~|[-+*%^=<>()\[\]{}:,.])`)
	// The names Grafana replaces in the text, strings included, before Flux reads it.
	fluxMacro      = regexp.MustCompile(`\.(?:timeRangeStart|timeRangeStop|windowPeriod|bucket|defaultBucket|organization)`)
	fluxMacroStart = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])v$`)
	fluxMacroEnd   = regexp.MustCompile(`^\.(?:timeRangeStart|timeRangeStop|windowPeriod)(?:$|[^A-Za-z0-9_])`)
)

type fluxKind int

const (
	fluxPunctToken fluxKind = iota
	fluxIdentToken
	fluxKeywordToken
	fluxStringToken
	fluxLiteralToken
)

type fluxToken struct {
	kind fluxKind
	text string
}

func (t fluxToken) is(text string) bool {
	return t.text == text && (t.kind == fluxPunctToken || t.kind == fluxIdentToken || t.kind == fluxKeywordToken)
}

// fluxRefusal says why a query may not run on a Flux datasource, "" when it may.
func fluxRefusal(query map[string]interface{}) string {
	for key := range query {
		if !fluxQueryKeys[key] {
			return fmt.Sprintf("key %q is not accepted on a Flux datasource", key)
		}
	}
	raw, _ := query["rawQuery"].(bool)
	text, _ := query["query"].(string)
	if !raw || strings.TrimSpace(text) == "" {
		return "a Flux query needs rawQuery true and a query text"
	}
	if !fluxMacrosAccepted(text) {
		return "Flux: of Grafana's variables only v.timeRangeStart, v.timeRangeStop and v.windowPeriod are accepted, and no other .bucket, .defaultBucket or .organization; write the bucket name out and read such a column as r[\"bucket\"]"
	}
	tokens, why := fluxTokens(text)
	if why == "" {
		why = fluxTokensRefusal(tokens)
	}
	if why != "" {
		return "Flux: " + why
	}
	return ""
}

// fluxMacrosAccepted reports whether every variable Grafana would replace is an
// accepted v.<name> that touches no other word: the replacement is textual, so
// with v.bucket in use v.bucketto( would become "<bucket>"to(.
func fluxMacrosAccepted(text string) bool {
	for _, at := range fluxMacro.FindAllStringIndex(text, -1) {
		if !fluxMacroStart.MatchString(text[max(at[0]-2, 0):at[0]]) || !fluxMacroEnd.MatchString(text[at[0]:]) {
			return false
		}
	}
	return true
}

func fluxTokens(text string) ([]fluxToken, string) {
	var tokens []fluxToken
	for {
		text = strings.TrimLeft(text, " \t\r\n")
		if text == "" {
			return tokens, ""
		}
		// Between tokens // is always a comment: a regex body cannot be empty.
		if strings.HasPrefix(text, "//") {
			_, text, _ = strings.Cut(text, "\n")
			continue
		}
		var token fluxToken
		switch c := text[0]; {
		case c == '"':
			token = fluxToken{fluxStringToken, fluxString.FindString(text)}
			if token.text == "" {
				return nil, `a string is not closed, holds a $ or uses an escape other than \n \r \t \\ \"`
			}
		case c == '/':
			divides, regex := fluxSlash(tokens)
			switch {
			case divides:
				token = fluxToken{fluxPunctToken, "/"}
			case regex:
				token = fluxToken{fluxLiteralToken, fluxRegex.FindString(text)}
				if token.text == "" || strings.HasSuffix(token.text, `\/`) {
					return nil, `a regex must close on its line and hold no quote and no \/`
				}
			default:
				return nil, "a / here could divide or open a regex"
			}
		case c >= '0' && c <= '9':
			token = fluxToken{fluxLiteralToken, fluxNumber.FindString(text)}
			if rest := text[len(token.text):]; fluxIdent.MatchString(rest) || rest != "" && rest[0] >= '0' && rest[0] <= '9' {
				return nil, "a number runs into a name"
			}
		default:
			if name := fluxIdent.FindString(text); name != "" {
				token = fluxToken{fluxIdentToken, name}
				if fluxKeyword(name) {
					token.kind = fluxKeywordToken
				}
			} else if token = (fluxToken{fluxPunctToken, fluxPunct.FindString(text)}); token.text == "" {
				return nil, fmt.Sprintf("character %q is not accepted outside a string", []rune(text)[0])
			}
		}
		tokens = append(tokens, token)
		text = text[len(token.text):]
	}
}

func fluxKeyword(name string) bool {
	switch name {
	case "and", "or", "not", "import", "package", "return", "option", "builtin", "testcase", "if", "then", "else", "exists":
		return true
	}
	return false
}

// fluxSlash says how Flux reads a / after these tokens: as a division, as the
// start of a regex, or neither when it cannot be told.
func fluxSlash(tokens []fluxToken) (divides, regex bool) {
	if len(tokens) == 0 {
		return false, false
	}
	last := tokens[len(tokens)-1]
	switch last.kind {
	case fluxStringToken:
		// The statement after an import path may open with a regex.
		n := len(tokens)
		imported := n > 1 && tokens[n-2].is("import") || n > 2 && tokens[n-3].is("import")
		return !imported, false
	case fluxIdentToken, fluxLiteralToken:
		return true, false
	case fluxKeywordToken:
		return false, true
	}
	switch last.text {
	case ")", "]":
		return true, false
	case "}", "<-", ".":
		return false, false
	}
	return false, true
}

func fluxTokensRefusal(tokens []fluxToken) string {
	at := func(i int) fluxToken {
		if i < 0 || i >= len(tokens) {
			return fluxToken{}
		}
		return tokens[i]
	}
	var open []string
	for i, t := range tokens {
		switch t.kind {
		case fluxPunctToken:
			switch t.text {
			case "(", "[", "{":
				open = append(open, t.text)
			case ")", "]", "}":
				if len(open) == 0 || fluxClosers[open[len(open)-1]] != t.text {
					return "unbalanced brackets"
				}
				open = open[:len(open)-1]
			}
		case fluxStringToken:
			// x["_from"] is member access: schema["_from"] is from under another name.
			if name := strings.Trim(t.text, `"`); strings.HasPrefix(name, "_") && fluxGuarded[strings.TrimLeft(name, "_")] {
				return fmt.Sprintf("the string %s names a guarded function", t.text)
			}
		case fluxKeywordToken:
			switch t.text {
			case "option", "builtin", "package", "testcase":
				return t.text + " is not accepted"
			case "import":
				path := at(i + 1)
				if path.kind == fluxIdentToken {
					path = at(i + 2)
				}
				if path.kind != fluxStringToken || !fluxImports[strings.Trim(path.text, `"`)] {
					return fmt.Sprintf("import %s is not accepted", path.text)
				}
			}
		case fluxIdentToken:
			// An argument or record label; a key in [key: value] is a reference.
			if at(i+1).is(":") && len(open) > 0 && open[len(open)-1] != "[" {
				continue
			}
			// schema._from is from under another name.
			name := strings.TrimLeft(t.text, "_")
			if !fluxGuarded[name] {
				continue
			}
			switch name {
			default:
				return fmt.Sprintf(`%s is not accepted; read a column of that name as r["%s"]`, t.text, t.text)
			case "from":
				plain := t.text == "from" && at(i+1).is("(") && at(i+2).is("bucket") && at(i+3).is(":") && at(i+4).kind == fluxStringToken && at(i+5).is(")")
				// Only the exact name: array may be an alias of schema, whose _from is from.
				if !plain && !(t.text == "from" && at(i-1).is(".") && at(i-2).is("array") && at(i+1).is("(")) {
					return `from must read from(bucket: "<name>")`
				}
			case "buckets":
				if !at(i+1).is("(") || !at(i+2).is(")") {
					return "buckets must read buckets()"
				}
			}
		}
	}
	if len(open) != 0 {
		return "unbalanced brackets"
	}
	return ""
}
