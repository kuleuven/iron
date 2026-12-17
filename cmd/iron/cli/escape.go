package cli

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// UnescapeString processes Go-style escape sequences in a string.
// Supported sequences:
//   - \n, \r, \t, \b, \f, \v, \a, \0
//   - \xHH (hex byte)
//   - \uHHHH (unicode 16-bit)
//   - \UHHHHHHHH (unicode 32-bit)
//   - \\ (literal backslash)
//
// Invalid escape sequences return an error.
func UnescapeString(s string) (string, error) {
	var result strings.Builder

	i := 0

	for i < len(s) {
		if s[i] == '\\' { //nolint:nestif // Escape parsing is intentionally linear.
			if i+1 >= len(s) {
				return "", fmt.Errorf("invalid escape sequence trailing backslash at position %d", i)
			}

			i++
			switch s[i] {
			case 'n':
				result.WriteByte('\n')
			case 'r':
				result.WriteByte('\r')
			case 't':
				result.WriteByte('\t')
			case 'b':
				result.WriteByte('\b')
			case 'f':
				result.WriteByte('\f')
			case 'v':
				result.WriteByte('\v')
			case 'a':
				result.WriteByte('\a')
			case '0':
				result.WriteByte('\x00')
			case '\\':
				result.WriteByte('\\')
			case 'x', 'u', 'U':
				digits, err := writeNumericEscape(&result, s, i)
				if err != nil {
					return "", err
				}

				i += digits
			default:
				return "", fmt.Errorf("invalid escape sequence '\\%c' at position %d", s[i], i-1)
			}

			i++
		} else {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				result.WriteByte(s[i])
			} else {
				result.WriteRune(r)
			}

			i += size
		}
	}

	return result.String(), nil
}

func writeNumericEscape(result *strings.Builder, s string, i int) (int, error) {
	digits, bits, kind := 4, 32, "unicode"
	switch s[i] {
	case 'x':
		digits, bits, kind = 2, 8, "hex"
	case 'U':
		digits = 8
	}

	value, err := parseEscapeNumber(s, i, digits, bits, kind)
	if err != nil {
		return 0, err
	}

	if s[i] == 'x' {
		result.WriteByte(byte(value))
	} else {
		result.WriteRune(rune(value))
	}

	return digits, nil
}

func parseEscapeNumber(s string, i, digits, bits int, kind string) (uint64, error) {
	if i+digits >= len(s) {
		return 0, fmt.Errorf("invalid %s escape sequence at position %d", kind, i-1)
	}

	hexStr := s[i+1 : i+1+digits]

	value, err := strconv.ParseUint(hexStr, 16, bits)
	if err != nil {
		return 0, fmt.Errorf("invalid %s escape sequence '\\%c%s' at position %d: %w", kind, s[i], hexStr, i-1, err)
	}

	if kind == "unicode" {
		r := rune(value)
		if r > utf8.MaxRune || 0xd800 <= r && r <= 0xdfff {
			return 0, fmt.Errorf("invalid unicode escape sequence '\\%c%s' at position %d", s[i], hexStr, i-1)
		}
	}

	return value, nil
}

// EscapeString returns a representation of the string with special characters escaped.
// This is useful for displaying strings that may contain non-printable characters.
// Escapes the same sequences as UnescapeString can process:
//   - \n, \r, \t, \b, \f, \v, \a, \0
//   - \xHH for other non-printable bytes
//   - \\ for literal backslash
//
// By default, printable Unicode characters are left as-is.
func EscapeString(s string) string {
	var result strings.Builder

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size

		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&result, "\\x%02x", s[i-size])

			continue
		}

		switch r {
		case '\n':
			result.WriteString("\\n")
		case '\r':
			result.WriteString("\\r")
		case '\t':
			result.WriteString("\\t")
		case '\b':
			result.WriteString("\\b")
		case '\f':
			result.WriteString("\\f")
		case '\v':
			result.WriteString("\\v")
		case '\a':
			result.WriteString("\\a")
		case '\x00':
			result.WriteString("\\0")
		case '\\':
			result.WriteString("\\\\")
		default:
			// Keep other printable characters as-is
			if r < 32 || r == 127 {
				fmt.Fprintf(&result, "\\x%02x", r)
			} else {
				result.WriteRune(r)
			}
		}
	}

	return result.String()
}

// Unescape conditionally unescapes a string unless the --literal flag is set.
func (a *App) Unescape(s string) (string, error) {
	if a.Literal {
		return s, nil
	}

	return UnescapeString(s)
}
