package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// span is a half-open byte range in both the original and the cleaned source.
// stripJSONC preserves byte offsets, so a span found in the cleaned bytes is
// valid in the original bytes as well.
type span struct {
	start int
	end   int
}

// document is a parsed top-level JSON/JSONC object that can replace or insert
// one top-level value while preserving every other byte of the file: key
// order, comments, whitespace, and line endings.
type document struct {
	src   []byte
	clean []byte
	eol   []byte

	spans      map[string]span
	hasMembers bool
	closeBrace int
	indentUnit string
}

// parseDocument parses a JSON or JSONC file whose root is an object.
func parseDocument(src []byte) (*document, error) {
	clean := stripJSONC(src)
	if len(bytes.TrimSpace(clean)) == 0 {
		src = []byte("{}")
		clean = []byte("{}")
	}

	dec := json.NewDecoder(bytes.NewReader(clean))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("parse JSON: root value must be an object")
	}

	doc := &document{
		src:   src,
		clean: clean,
		eol:   []byte("\n"),
		spans: make(map[string]span),
	}
	if bytes.Contains(src, []byte("\r\n")) {
		doc.eol = []byte("\r\n")
	}

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("parse JSON: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("parse JSON: object key is not a string")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("parse JSON: %w", err)
		}
		end := int(dec.InputOffset())
		start := end - len(raw)
		if start < 0 || end > len(clean) {
			return nil, errors.New("parse JSON: invalid value offsets")
		}
		doc.spans[key] = span{start: start, end: end}
		doc.hasMembers = true
	}

	tok, err = dec.Token()
	if err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("parse JSON: expected the end of the object")
	}
	doc.closeBrace = int(dec.InputOffset()) - 1
	if doc.closeBrace < 0 || doc.closeBrace >= len(src) || src[doc.closeBrace] != '}' {
		return nil, errors.New("parse JSON: could not locate the end of the object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("parse JSON: unexpected data after the top-level object")
	}

	doc.indentUnit = detectIndentUnit(src)
	return doc, nil
}

// topLevel decodes the cleaned document into top-level raw values.
func (d *document) topLevel() (map[string]json.RawMessage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(d.clean, &top); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	return top, nil
}

// section returns the raw entries of a top-level object key. The boolean
// reports whether the key exists; a present but non-object value is an error.
func (d *document) section(key string) (map[string]json.RawMessage, bool, error) {
	top, err := d.topLevel()
	if err != nil {
		return nil, false, err
	}
	raw, ok := top[key]
	if !ok {
		return nil, false, nil
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, true, fmt.Errorf("%q must be an object: %w", key, err)
	}
	return entries, true, nil
}

// replace returns the document with the top-level key set to value. An
// existing value is replaced in place; a missing key is appended before the
// closing brace using the file's indentation and line ending style.
func (d *document) replace(key string, value []byte) []byte {
	value = bytes.ReplaceAll(value, []byte("\n"), d.eol)

	if sp, ok := d.spans[key]; ok {
		prefix := lineIndent(d.src, sp.start)
		value = indentContinuation(value, prefix, d.eol)
		out := make([]byte, 0, len(d.src)-(sp.end-sp.start)+len(value))
		out = append(out, d.src[:sp.start]...)
		out = append(out, value...)
		out = append(out, d.src[sp.end:]...)
		return out
	}

	// Insert a new member. The whitespace run before the closing brace is
	// replaced so the result has exactly one newline before the brace.
	wsStart := d.closeBrace
	for wsStart > 0 && isJSONSpace(d.src[wsStart-1]) {
		wsStart--
	}
	containerIndent := closeIndent(d.src, d.closeBrace)
	childIndent := append(append([]byte(nil), containerIndent...), []byte(d.indentUnit)...)
	value = indentContinuation(value, childIndent, d.eol)

	var ins bytes.Buffer
	if d.hasMembers {
		ins.WriteByte(',')
		ins.Write(d.eol)
	} else {
		ins.Write(d.eol)
	}
	ins.Write(childIndent)
	ins.WriteString(strconv.Quote(key))
	ins.WriteString(": ")
	ins.Write(value)
	ins.Write(d.eol)
	ins.Write(containerIndent)

	out := make([]byte, 0, len(d.src)-(d.closeBrace-wsStart)+ins.Len())
	out = append(out, d.src[:wsStart]...)
	out = append(out, ins.Bytes()...)
	out = append(out, d.src[d.closeBrace:]...)
	return out
}

// stripJSONC blanks JavaScript-style comments and trailing commas without
// changing the length of the input, so offsets stay valid. Newlines inside
// comments are preserved to keep line numbers intact.
func stripJSONC(src []byte) []byte {
	out := append([]byte(nil), src...)
	if len(out) >= 3 && out[0] == 0xEF && out[1] == 0xBB && out[2] == 0xBF {
		out[0], out[1], out[2] = ' ', ' ', ' '
	}

	inString, escaped := false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}

		switch c {
		case '"':
			inString = true
		case '/':
			if i+1 >= len(out) {
				continue
			}
			switch out[i+1] {
			case '/':
				out[i], out[i+1] = ' ', ' '
				i += 2
				for ; i < len(out) && out[i] != '\n' && out[i] != '\r'; i++ {
					out[i] = ' '
				}
				i--
			case '*':
				out[i], out[i+1] = ' ', ' '
				i += 2
				for ; i < len(out); i++ {
					if out[i] == '*' && i+1 < len(out) && out[i+1] == '/' {
						out[i], out[i+1] = ' ', ' '
						i++
						break
					}
					if out[i] != '\n' && out[i] != '\r' {
						out[i] = ' '
					}
				}
			}
		}
	}

	// Blank commas that are followed only by whitespace and a closing
	// bracket. This accepts JSONC files with trailing commas.
	inString, escaped = false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}

		switch c {
		case '"':
			inString = true
		case ',':
			j := i + 1
			for j < len(out) && isJSONSpace(out[j]) {
				j++
			}
			if j < len(out) && (out[j] == '}' || out[j] == ']') {
				out[i] = ' '
			}
		}
	}

	return out
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// lineIndent returns the leading whitespace of the line containing pos.
func lineIndent(src []byte, pos int) []byte {
	if pos < 0 || pos > len(src) {
		return nil
	}
	start := bytes.LastIndexByte(src[:pos], '\n') + 1
	i := start
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	return src[start:i]
}

// closeIndent returns the indentation of a closing brace that sits on its own
// line, or nil when the brace shares a line with other content.
func closeIndent(src []byte, close int) []byte {
	if close < 0 || close > len(src) {
		return nil
	}
	start := bytes.LastIndexByte(src[:close], '\n') + 1
	prefix := src[start:close]
	for _, c := range prefix {
		if c != ' ' && c != '\t' {
			return nil
		}
	}
	return prefix
}

// detectIndentUnit finds the indentation used by the first member line.
func detectIndentUnit(src []byte) string {
	for _, line := range bytes.Split(src, []byte("\n")) {
		trimmed := bytes.TrimLeft(line, " \t")
		if len(trimmed) == len(line) || len(trimmed) == 0 {
			continue
		}
		if trimmed[0] == '"' {
			return string(line[:len(line)-len(trimmed)])
		}
	}
	return "  "
}

// indentContinuation prepends indent to every line after the first.
func indentContinuation(value, indent, eol []byte) []byte {
	if len(indent) == 0 {
		return value
	}
	lines := bytes.Split(value, eol)
	var out bytes.Buffer
	out.Grow(len(value) + len(indent)*len(lines))
	for i, line := range lines {
		if i > 0 {
			out.Write(eol)
			out.Write(indent)
		}
		out.Write(line)
	}
	return out.Bytes()
}
