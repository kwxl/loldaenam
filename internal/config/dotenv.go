package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
)

// loadDotEnv loads KEY=VALUE pairs from path into the process environment.
// Missing files are ignored, and existing environment variables take precedence.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if rest, ok := strings.CutPrefix(line, "export"); ok && len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
			line = strings.TrimSpace(rest)
		}

		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNum)
		}

		key = strings.TrimSpace(key)
		if key == "" {
			return fmt.Errorf("%s:%d: empty key", path, lineNum)
		}

		val, err := parseDotEnvValue(rawVal)
		if err != nil {
			return fmt.Errorf("%s:%d: %w", path, lineNum, err)
		}

		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return fmt.Errorf("%s:%d: set %s: %w", path, lineNum, key, err)
		}
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}

	return nil
}

func parseDotEnvValue(raw string) (string, error) {
	s := strings.TrimLeft(raw, " \t")
	if s == "" {
		return "", nil
	}

	if s[0] == '\'' {
		return parseSingleQuoted(s[1:])
	}
	if s[0] == '"' {
		return parseDoubleQuoted(s[1:])
	}

	// Strip inline comments only when preceded by whitespace so unquoted '#' inside values stays intact.
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			s = s[:i]
			break
		}
	}

	return strings.TrimRight(s, " \t"), nil
}

func parseSingleQuoted(s string) (string, error) {
	end := strings.IndexByte(s, '\'')
	if end < 0 {
		return "", errors.New("unterminated single-quoted value")
	}

	if err := validateTrailing(s[end+1:]); err != nil {
		return "", err
	}

	return s[:end], nil
}

func parseDoubleQuoted(s string) (string, error) {
	var b strings.Builder

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 >= len(s) {
				return "", errors.New("unterminated escape sequence")
			}
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"', '\\':
				b.WriteByte(s[i])
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		case '"':
			if err := validateTrailing(s[i+1:]); err != nil {
				return "", err
			}
			return b.String(), nil
		default:
			b.WriteByte(s[i])
		}
	}

	return "", errors.New("unterminated double-quoted value")
}

func validateTrailing(rest string) error {
	trimmed := strings.TrimSpace(rest)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil
	}
	return fmt.Errorf("unexpected trailing characters %q", trimmed)
}
