package uonet

import (
	"html"
	"strings"
	"unicode/utf8"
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
// message (an element whose class attribute names an error, alert or
// validation summary), trimmed to 160 runes. It never returns attribute
// values, text of form controls (input, textarea, select, option) or user,
// which is masked if the site echoes it. The class comes only from a real
// tag's class attribute (parseAttrs, quote-aware), never from data-class= or
// from text inside another attribute's value; comments and script/style
// bodies are skipped (EG0078). Linear in len(body): every scan moves forward
// and the text window is a fixed 400 bytes, cut back to a rune boundary.
func refusalHint(body []byte, user string) string {
	s := string(body)
	low := asciiLower(s) // same byte offsets as s
	var parts []string
	if strings.Contains(low, "captcha-wrapper") || strings.Contains(low, "data-challenge") {
		parts = append(parts, "the site asks for a captcha")
	}
	for i := 0; i < len(s); {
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
		k := i + 1
		for k < len(s) && isNameByte(s[k]) {
			k++
		}
		if k == i+1 { // a closing tag or a bare '<'
			i++
			continue
		}
		name := low[i+1 : k]
		attrs, next := parseAttrs(s, k)
		if next >= len(s) { // an unterminated tag, or nothing after it
			break
		}
		i = next
		if name == "script" || name == "style" {
			end := strings.Index(low[i:], "</"+name)
			if end < 0 {
				break
			}
			i += end
			continue
		}
		if !hintClass(asciiLower(attrs["class"])) {
			continue
		}
		end := min(len(s), i+400)
		for end > i && end < len(s) && !utf8.RuneStart(s[end]) {
			end--
		}
		text := visibleText(s[i:end])
		if user != "" {
			text = replaceFold(text, user, "***")
		}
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

// hintClass: a class list naming an error message, an alert or a validation
// summary with errors; ASP.NET's empty placeholders (*-valid) are skipped.
func hintClass(cls string) bool {
	for _, c := range strings.Fields(cls) {
		switch {
		case c == "field-validation-valid" || c == "validation-summary-valid":
			return false
		case strings.Contains(c, "error"), c == "alert", strings.HasPrefix(c, "alert-"),
			strings.HasPrefix(c, "validation-summary"):
			return true
		}
	}
	return false
}

// visibleText is the text of an HTML fragment up to its first </div or form
// control, tags dropped (quote-aware, so no attribute value leaks), entities
// decoded and whitespace collapsed.
func visibleText(frag string) string {
	low := asciiLower(frag)
	for _, stop := range []string{"</div", "<input", "<textarea", "<select", "<option", "<script", "<style"} {
		if k := strings.Index(low, stop); k >= 0 {
			frag, low = frag[:k], low[:k]
		}
	}
	var b strings.Builder
	inTag := false
	var quote rune
	for _, c := range frag {
		switch {
		case inTag && quote != 0:
			if c == quote {
				quote = 0
			}
		case inTag && (c == '"' || c == '\''):
			quote = c
		case c == '<':
			inTag = true
			b.WriteByte(' ')
		case c == '>':
			inTag = false
		case !inTag:
			b.WriteRune(c)
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}

// replaceFold replaces every case-insensitive occurrence of old in s.
func replaceFold(s, old, repl string) string {
	if old == "" {
		return s
	}
	ls, lo := strings.ToLower(s), strings.ToLower(old)
	if len(ls) != len(s) || len(lo) != len(old) {
		// Case folding changed byte lengths (rare non-ASCII): drop the text
		// rather than risk an unmasked echo.
		if strings.Contains(ls, lo) {
			return ""
		}
		return s
	}
	var b strings.Builder
	for {
		k := strings.Index(ls, lo)
		if k < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:k])
		b.WriteString(repl)
		s, ls = s[k+len(old):], ls[k+len(old):]
	}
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
