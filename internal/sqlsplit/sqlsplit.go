// Package sqlsplit splits a SQL script into individual statements so they can be
// executed one by one. It understands the lexical constructs that may hide a
// statement separator: single-quoted strings, escaped quotes (”), C-style
// escape strings (E'...\'), double-quoted identifiers, dollar-quoted strings
// ($$...$$ / $tag$...$tag$), line comments (-- ...) and block comments
// (/* ... */, including nested blocks).
package sqlsplit

import "strings"

const (
	stNormal = iota
	stSingle
	stEscapeSingle
	stDouble
	stLineComment
	stBlockComment
	stDollar
)

// Split returns the list of executable statements in sql.
// Statements are trimmed; empty statements and standalone comments are dropped.
// A trailing semicolon on the last statement is optional.
func Split(sql string) []string {
	var (
		stmts      []string
		cur        strings.Builder
		state      = stNormal
		dollarTag  []rune
		blockDepth int
	)

	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		c := runes[i]

		switch state {
		case stNormal:
			switch {
			case (c == 'E' || c == 'e') && i+1 < len(runes) && runes[i+1] == '\'' && (i == 0 || !isIdentChar(runes[i-1])):
				state = stEscapeSingle
				cur.WriteRune(c)
				cur.WriteRune('\'')
				i++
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
					cur.WriteString(string(tag))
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

		case stEscapeSingle:
			cur.WriteRune(c)
			if c == '\\' && i+1 < len(runes) {
				cur.WriteRune(runes[i+1])
				i++
				continue
			}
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
			if c == '$' && matchRunes(runes[i:], dollarTag) {
				cur.WriteString(string(dollarTag))
				i += len(dollarTag) - 1
				state = stNormal
				continue
			}
			cur.WriteRune(c)
		}
	}

	// Anything left over at EOF is a final statement (trailing ';' optional).
	stmts = appendStatement(stmts, cur.String())
	return stmts
}

// IsComplete reports whether sql ends with a top-level statement terminator ';'
// outside of strings, comments, quoted identifiers, and dollar-quoted blocks.
// Intended for interactive REPL multi-line input detection.
func IsComplete(sql string) bool {
	var (
		state      = stNormal
		dollarTag  []rune
		blockDepth int
		endedSemi  bool
	)

	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		c := runes[i]

		switch state {
		case stNormal:
			switch {
			case (c == 'E' || c == 'e') && i+1 < len(runes) && runes[i+1] == '\'' && (i == 0 || !isIdentChar(runes[i-1])):
				state = stEscapeSingle
				endedSemi = false
				i++
			case c == '\'':
				state = stSingle
				endedSemi = false
			case c == '"':
				state = stDouble
				endedSemi = false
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
					i += len(tag) - 1
					state = stDollar
				}
				endedSemi = false
			case c == ';':
				endedSemi = true
			case c == ' ' || c == '\t' || c == '\n' || c == '\r':
				// preserve endedSemi across trailing whitespace
			default:
				endedSemi = false
			}

		case stSingle:
			if c == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					i++
					continue
				}
				state = stNormal
			}

		case stEscapeSingle:
			if c == '\\' && i+1 < len(runes) {
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					i++
					continue
				}
				state = stNormal
			}

		case stDouble:
			if c == '"' {
				if i+1 < len(runes) && runes[i+1] == '"' {
					i++
					continue
				}
				state = stNormal
			}

		case stLineComment:
			if c == '\n' {
				state = stNormal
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
			if c == '$' && matchRunes(runes[i:], dollarTag) {
				i += len(dollarTag) - 1
				state = stNormal
			}
		}
	}

	return state == stNormal && endedSemi
}

// readDollarTag reports whether runes starts with a valid dollar-quote tag
// ($$ or $tag$) and returns the tag including both '$' characters.
// Per PostgreSQL syntax, a non-empty tag cannot start with a digit (so $1$ is not a tag).
func readDollarTag(runes []rune) ([]rune, bool) {
	if len(runes) == 0 || runes[0] != '$' {
		return nil, false
	}
	for i := 1; i < len(runes); i++ {
		c := runes[i]
		if c == '$' {
			return runes[:i+1], true
		}
		if i == 1 && c >= '0' && c <= '9' {
			return nil, false
		}
		if !isTagRune(c) {
			return nil, false
		}
	}
	return nil, false
}

func matchRunes(haystack, needle []rune) bool {
	if len(haystack) < len(needle) {
		return false
	}
	for i := range needle {
		if haystack[i] != needle[i] {
			return false
		}
	}
	return true
}

func isTagRune(c rune) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isIdentChar(c rune) bool {
	return isTagRune(c) || c == '$'
}

func appendStatement(stmts []string, raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return stmts
	}
	return append(stmts, s)
}

// Statement represents a single executable SQL statement in a script/dump.
// If HasCopy is true, SQL is a "COPY ... FROM stdin" command and CopyData holds
// the raw tab-delimited payload lines up to (not including) the terminating "\.".
type Statement struct {
	SQL      string
	CopyData string
	HasCopy  bool
}

// SplitScript parses a SQL script or plain-SQL pg_dump output into statements,
// preserving inline "COPY ... FROM stdin; ... \." data blocks.
func SplitScript(sql string) []Statement {
	var (
		stmts      []Statement
		cur        strings.Builder
		state      = stNormal
		dollarTag  []rune
		blockDepth int
	)

	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		c := runes[i]

		switch state {
		case stNormal:
			switch {
			case (c == 'E' || c == 'e') && i+1 < len(runes) && runes[i+1] == '\'' && (i == 0 || !isIdentChar(runes[i-1])):
				state = stEscapeSingle
				cur.WriteRune(c)
				cur.WriteRune('\'')
				i++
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
					cur.WriteString(string(tag))
					i += len(tag) - 1
					state = stDollar
				} else {
					cur.WriteRune(c)
				}
			case c == '\\' && (i == 0 || runes[i-1] == '\n'):
				// Psql meta-command line in pg_dump/pg_dumpall output (e.g. \restrict, \connect).
				if strings.TrimSpace(cur.String()) == "" {
					end := i
					for end < len(runes) && runes[end] != '\n' {
						end++
					}
					metaLine := strings.TrimSpace(string(runes[i:end]))
					if metaLine != "" {
						stmts = append(stmts, Statement{SQL: metaLine})
					}
					i = end
					continue
				}
				cur.WriteRune(c)
			case c == ';':
				stmtSQL := strings.TrimSpace(cur.String())
				cur.Reset()
				if stmtSQL == "" {
					continue
				}
				if isCopyFromStdin(stmtSQL) {
					// Consume remainder of current line (if any) then read COPY payload until "\.".
					pos := i + 1
					for pos < len(runes) && runes[pos] != '\n' {
						pos++
					}
					if pos < len(runes) && runes[pos] == '\n' {
						pos++
					}
					copyData, nextIdx := readCopyBlock(runes, pos)
					stmts = append(stmts, Statement{
						SQL:      stmtSQL,
						CopyData: copyData,
						HasCopy:  true,
					})
					i = nextIdx - 1
					continue
				}
				stmts = append(stmts, Statement{SQL: stmtSQL})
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

		case stEscapeSingle:
			cur.WriteRune(c)
			if c == '\\' && i+1 < len(runes) {
				cur.WriteRune(runes[i+1])
				i++
				continue
			}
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
			if c == '$' && matchRunes(runes[i:], dollarTag) {
				cur.WriteString(string(dollarTag))
				i += len(dollarTag) - 1
				state = stNormal
				continue
			}
			cur.WriteRune(c)
		}
	}

	if tail := strings.TrimSpace(cur.String()); tail != "" {
		stmts = append(stmts, Statement{SQL: tail})
	}
	return stmts
}

func isCopyFromStdin(stmtSQL string) bool {
	fields := strings.Fields(strings.ToUpper(stmtSQL))
	if len(fields) < 3 || fields[0] != "COPY" {
		return false
	}
	return fields[len(fields)-2] == "FROM" && fields[len(fields)-1] == "STDIN"
}

func readCopyBlock(runes []rune, start int) (string, int) {
	var data strings.Builder
	i := start
	for i < len(runes) {
		lineStart := i
		for i < len(runes) && runes[i] != '\n' {
			i++
		}
		line := strings.TrimSuffix(string(runes[lineStart:i]), "\r")
		if i < len(runes) && runes[i] == '\n' {
			i++
		}
		if line == `\.` {
			return data.String(), i
		}
		data.WriteString(line)
		data.WriteByte('\n')
	}
	return data.String(), i
}
