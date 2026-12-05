// Package sqlsplit splits a SQL script into individual statements so they can be
// executed one by one. It understands the lexical constructs that may hide a
// statement separator: single-quoted strings, escaped quotes (”), double-quoted
// identifiers, dollar-quoted strings ($$...$$ / $tag$...$tag$), line comments
// (-- ...) and block comments (/* ... */, including nested blocks).
package sqlsplit

import "strings"

// Split returns the list of executable statements in sql.
// Statements are trimmed; empty statements and standalone comments are dropped.
// A trailing semicolon on the last statement is optional.
func Split(sql string) []string {
	const (
		stNormal = iota
		stSingle
		stDouble
		stLineComment
		stBlockComment
		stDollar
	)

	var (
		stmts      []string
		cur        strings.Builder
		state      = stNormal
		dollarTag  string
		blockDepth int
	)

	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		c := runes[i]

		switch state {
		case stNormal:
			switch {
			case c == '\'':
				state = stSingle
				cur.WriteRune(c)
			case c == '"':
				state = stDouble
				cur.WriteRune(c)
			case c == '-' && i+1 < len(runes) && runes[i+1] == '-':
				state = stLineComment
				i++
			case c == '/' && i+1 < len(runes) && runes[i+1] == '*':
				state = stBlockComment
				blockDepth = 1
				i++
			case c == '$':
				if tag, ok := readDollarTag(runes[i:]); ok {
					dollarTag = tag
					cur.WriteString(tag)
					i += len(tag) - 1
					state = stDollar
				} else {
					cur.WriteRune(c)
				}
			case c == ';':
				stmts = appendStatement(stmts, cur.String())
				cur.Reset()
			default:
				cur.WriteRune(c)
			}

		case stSingle:
			cur.WriteRune(c)
			if c == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					cur.WriteRune('\'')
					i++
					continue
				}
				state = stNormal
			}

		case stDouble:
			cur.WriteRune(c)
			if c == '"' {
				if i+1 < len(runes) && runes[i+1] == '"' {
					cur.WriteRune('"')
					i++
					continue
				}
				state = stNormal
			}

		case stLineComment:
			if c == '\n' {
				state = stNormal
				cur.WriteRune(c)
			}

		case stBlockComment:
			switch {
			case c == '/' && i+1 < len(runes) && runes[i+1] == '*':
				blockDepth++
				i++
			case c == '*' && i+1 < len(runes) && runes[i+1] == '/':
				blockDepth--
				i++
				if blockDepth == 0 {
					state = stNormal
				}
			}

		case stDollar:
			if c == '$' {
				rest := string(runes[i:])
				if strings.HasPrefix(rest, dollarTag) {
					cur.WriteString(dollarTag)
					i += len(dollarTag) - 1
					state = stNormal
					continue
				}
			}
			cur.WriteRune(c)
		}
	}

	// Anything left over at EOF is a final statement (trailing ';' optional).
	stmts = appendStatement(stmts, cur.String())
	return stmts
}

// readDollarTag reports whether runes starts with a valid dollar-quote tag
// ($$ or $tag$) and returns the tag including both '$' characters.
func readDollarTag(runes []rune) (string, bool) {
	if len(runes) == 0 || runes[0] != '$' {
		return "", false
	}
	for i := 1; i < len(runes); i++ {
		c := runes[i]
		if c == '$' {
			return string(runes[:i+1]), true
		}
		if !isTagRune(c) {
			return "", false
		}
	}
	return "", false
}

func isTagRune(c rune) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func appendStatement(stmts []string, raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || isOnlyComments(s) {
		return stmts
	}
	return append(stmts, s)
}

// isOnlyComments reports whether s contains nothing but whitespace and comments.
func isOnlyComments(s string) bool {
	runes := []rune(s)
	i := 0
	for i < len(runes) {
		switch {
		case runes[i] == ' ' || runes[i] == '\t' || runes[i] == '\n' || runes[i] == '\r':
			i++
		case runes[i] == '-' && i+1 < len(runes) && runes[i+1] == '-':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
		case runes[i] == '/' && i+1 < len(runes) && runes[i+1] == '*':
			i += 2
			for i < len(runes) && !(runes[i] == '*' && i+1 < len(runes) && runes[i+1] == '/') {
				i++
			}
			i += 2
		default:
			return false
		}
	}
	return true
}
