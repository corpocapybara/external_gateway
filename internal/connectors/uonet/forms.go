package uonet

import (
	"html"
	"strings"
)

// formInput is one named <input> inside a <form>.
type formInput struct {
	name, value, typ string
}

// htmlForm is one <form> with its inputs. hasAction is false for a form with
// no action attribute (it posts to the page URL).
type htmlForm struct {
	action    string
	hasAction bool
	method    string
	inputs    []formInput
}

func (f htmlForm) isPost() bool { return strings.EqualFold(f.method, "post") }

func (f htmlForm) has(name string) bool {
	for _, in := range f.inputs {
		if in.name == name {
			return true
		}
	}
	return false
}

// parseForms is a small tokenizer for the login pages: it returns every
// <form> with the <input> tags inside it. Tag and attribute names are
// case-insensitive, attribute values are HTML-unescaped, comments and
// script/style bodies are skipped, inputs outside any form are ignored.
// golang.org/x/net is not a dependency, so there is no full HTML parser.
func parseForms(body []byte) []htmlForm {
	s := string(body)
	low := asciiLower(s) // once: a per-tag lowercase of the rest of the page is quadratic
	var forms []htmlForm
	cur := -1
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			break
		}
		i += lt
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		closing := i+1 < len(s) && s[i+1] == '/'
		j := i + 1
		if closing {
			j++
		}
		k := j
		for k < len(s) && isNameByte(s[k]) {
			k++
		}
		if k == j {
			i++
			continue
		}
		name := strings.ToLower(s[j:k])
		if closing {
			end := strings.IndexByte(s[k:], '>')
			if end < 0 {
				break
			}
			i = k + end + 1
			if name == "form" {
				cur = -1
			}
			continue
		}
		attrs, next := parseAttrs(s, k)
		i = next
		switch name {
		case "script", "style":
			end := strings.Index(low[i:], "</"+name)
			if end < 0 {
				i = len(s)
			} else {
				i += end
			}
		case "form":
			f := htmlForm{}
			f.action, f.hasAction = attrs["action"]
			f.method = attrs["method"]
			forms = append(forms, f)
			cur = len(forms) - 1
		case "input":
			if cur < 0 {
				continue
			}
			n, ok := attrs["name"]
			if !ok || n == "" {
				continue
			}
			forms[cur].inputs = append(forms[cur].inputs, formInput{name: n, value: attrs["value"], typ: strings.ToLower(attrs["type"])})
		}
	}
	return forms
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == ':' || c == '_'
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// parseAttrs reads attributes from s[i:] up to the closing '>' and returns
// them (lower-case names, unescaped values; the first occurrence wins) with
// the index just after the '>'.
func parseAttrs(s string, i int) (map[string]string, int) {
	attrs := map[string]string{}
	for i < len(s) {
		for i < len(s) && (isSpace(s[i]) || s[i] == '/') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '>' {
			return attrs, i + 1
		}
		st := i
		for i < len(s) && !isSpace(s[i]) && s[i] != '=' && s[i] != '>' && s[i] != '/' {
			i++
		}
		name := strings.ToLower(s[st:i])
		for i < len(s) && isSpace(s[i]) {
			i++
		}
		val := ""
		if i < len(s) && s[i] == '=' {
			i++
			for i < len(s) && isSpace(s[i]) {
				i++
			}
			if i < len(s) && (s[i] == '"' || s[i] == '\'') {
				q := s[i]
				i++
				st = i
				for i < len(s) && s[i] != q {
					i++
				}
				val = s[st:i]
				if i < len(s) {
					i++
				}
			} else {
				st = i
				for i < len(s) && !isSpace(s[i]) && s[i] != '>' {
					i++
				}
				val = s[st:i]
			}
		}
		if name == "" {
			if i < len(s) && s[i] != '>' {
				i++
			}
			continue
		}
		if _, dup := attrs[name]; !dup {
			attrs[name] = html.UnescapeString(val)
		}
	}
	return attrs, len(s)
}

// refusalHint says why a login page came back after the credential POST: a
// proof-of-work captcha block (the gateway never solves one: that is bot
// detection, the owner signs in by hand) and the page's first visible error
// message (an element whose class names an error or validation summary),
// trimmed to 160 bytes. It never returns input values.
func refusalHint(body []byte) string {
	s := string(body)
	low := asciiLower(s)
	var parts []string
	if strings.Contains(low, "captcha-wrapper") || strings.Contains(low, "data-challenge") {
		parts = append(parts, "the site asks for a captcha")
	}
	for i := 0; i < len(low); {
		j := strings.Index(low[i:], "class=")
		if j < 0 {
			break
		}
		j += i
		end := strings.IndexByte(low[j:], '>')
		if end < 0 {
			break
		}
		end += j
		tag := low[j:end]
		i = end + 1
		if !(strings.Contains(tag, "error") || strings.Contains(tag, "validation-summary") || strings.Contains(tag, "alert")) ||
			strings.Contains(tag, "field-validation-valid") || strings.Contains(tag, "validation-summary-valid") {
			continue
		}
		// The element's text up to the next </div (at most 400 bytes), tags
		// dropped: attribute values never reach the hint.
		stop := len(s) - i
		if k := strings.Index(low[i:], "</div"); k >= 0 && k < stop {
			stop = k
		}
		if stop > 400 {
			stop = 400
		}
		var b strings.Builder
		inTag := false
		for _, c := range s[i : i+stop] {
			switch {
			case c == '<':
				inTag = true
				b.WriteByte(' ')
			case c == '>':
				inTag = false
			case !inTag:
				b.WriteRune(c)
			}
		}
		text := strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > 160 {
			text = string(r[:160])
		}
		parts = append(parts, "site says: "+text)
		break
	}
	return strings.Join(parts, "; ")
}

// asciiLower lowercases ASCII letters only, so the result has the same byte
// offsets as s (strings.ToLower can change lengths on some non-ASCII runes).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
