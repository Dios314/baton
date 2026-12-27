package tui

import (
	"fmt"
	"iter"
	"strings"
	"unicode"
	"unicode/utf8"

	"alwayson/internal/core"
)

type envEntry struct {
	Key, Value string
}

// 记录原始行号。只有通过键名语法检查的名字才能出现在重复提示中。
type envKeyLines map[string]int

func (seen envKeyLines) add(key string, line int) error {
	if !core.IsEnvKey(key) {
		return fmt.Errorf("第 %d 行的变量名无效", line)
	}
	if first := seen[key]; first != 0 {
		return fmt.Errorf("第 %d 行的变量 %s 重复，首次出现在第 %d 行", line, key, first)
	}
	seen[key] = line
	return nil
}

func envFileLines(text string) iter.Seq[string] {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n")
}

func safeEnvFileText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029')
	}) < 0
}

func splitEnvAssignment(line string) (key, raw string, ok bool) {
	head, raw, ok := strings.Cut(line, "=")
	if !ok || !safeEnvFileText(head) {
		return "", "", false
	}
	head = strings.TrimLeftFunc(head, unicode.IsSpace)
	// export=... 是普通变量，只有后接空白的 export 才是前缀。
	if rest, found := strings.CutPrefix(head, "export"); found && strings.TrimLeft(rest, " \t") != rest && strings.TrimSpace(rest) != "" {
		head = rest
	}
	return strings.TrimSpace(head), raw, true
}

func isEnvFilePaste(text string) bool {
	for line := range envFileLines(text) {
		if key, _, ok := splitEnvAssignment(line); ok && core.IsEnvKey(key) {
			return true
		}
	}
	return false
}

// 引号只包裹完整的值。反斜杠、变量引用和命令替换都按字面量处理。
func parseEnvFileValue(raw string) (string, bool) {
	s := strings.TrimLeftFunc(raw, unicode.IsSpace)
	if len(s) != 0 && (s[0] == '"' || s[0] == '\'') {
		// 只有后面是行尾或空白加注释的同种引号才能结束值。
		for i := 1; i < len(s); i++ {
			if s[i] != s[0] {
				continue
			}
			tail := s[i+1:]
			rest := strings.TrimLeft(tail, " \t")
			if rest == "" || len(rest) < len(tail) && strings.HasPrefix(rest, "#") {
				return s[1:i], true
			}
		}
		return "", false
	}

	// 保留等号后的空白来区分 KEY=#字面值 和 KEY= #注释。
	space := false
	for i, r := range raw {
		if space && r == '#' {
			raw = raw[:i]
			break
		}
		space = unicode.IsSpace(r)
	}
	return strings.TrimSpace(raw), true
}

// parseEnvFile 只解析文本。两种编辑模式在保存前统一调用 validateEnvRows。
func parseEnvFile(text string) ([]envEntry, error) {
	var rows []envEntry
	seen := envKeyLines{}
	lineNo := 0
	for line := range envFileLines(text) {
		lineNo++
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, raw, ok := splitEnvAssignment(line)
		if !ok {
			return nil, fmt.Errorf("第 %d 行应为 KEY=值", lineNo)
		}
		if err := seen.add(key, lineNo); err != nil {
			return nil, err
		}
		if !safeEnvFileText(raw) {
			return nil, fmt.Errorf("第 %d 行含有控制字符或无效文本", lineNo)
		}
		value, ok := parseEnvFileValue(raw)
		if !ok {
			return nil, fmt.Errorf("第 %d 行的引号未闭合或引号后有多余内容", lineNo)
		}
		rows = append(rows, envEntry{key, value})
	}
	return rows, nil
}

func formatEnvFile(rows []envEntry) (string, error) {
	seen := envKeyLines{}
	lines := make([]string, 0, len(rows))
nextRow:
	for i, row := range rows {
		if err := seen.add(row.Key, i+1); err != nil {
			return "", err
		}
		if !safeEnvFileText(row.Value) {
			return "", fmt.Errorf("第 %d 行含有换行、控制字符或无效文本，请保留逐条模式", i+1)
		}
		// 逐行试读，避免切换模式时丢失空白、引号或注释后的内容。
		for _, quote := range []string{"", "\"", "'"} {
			candidate := row.Key + "=" + quote + row.Value + quote
			parsed, err := parseEnvFile(candidate)
			if err == nil && len(parsed) == 1 && parsed[0] == row {
				lines = append(lines, candidate)
				continue nextRow
			}
		}
		return "", fmt.Errorf("第 %d 行的引号冲突，无法无损转换，请保留逐条模式", i+1)
	}
	return strings.Join(lines, "\n"), nil
}

func validateEnvRows(rows []envEntry) error {
	seen := envKeyLines{}
	vars := make(map[string]string, len(rows))
	for i, row := range rows {
		if err := seen.add(row.Key, i+1); err != nil {
			return err
		}
		if !utf8.ValidString(row.Value) {
			return fmt.Errorf("第 %d 行的值不是有效的 UTF-8 文本", i+1)
		}
		vars[row.Key] = row.Value
	}
	if core.ValidateEnvVariables(vars) == nil {
		return nil
	}
	// 仅失败时按输入顺序定位，避免依赖 map 遍历顺序或回显底层错误。
	for i, row := range rows {
		if core.IsReservedEnvKey(row.Key) {
			return fmt.Errorf("第 %d 行使用了系统保留的变量名", i+1)
		}
		if core.ValidateEnvVariables(map[string]string{row.Key: row.Value}) != nil {
			return fmt.Errorf("第 %d 行的值无效，请检查长度和密钥引用", i+1)
		}
	}
	return fmt.Errorf("截至第 %d 行，环境变量总数已超出上限", len(rows))
}
