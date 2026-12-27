package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestParseEnvFile(t *testing.T) {
	text := "  # 注释 A=ignored\r\n\t \r" +
		"\texport\t_Flag2 = one=two==  # end\r" +
		"EMPTY=\nONLY_COMMENT= # comment\n" +
		"exportFOO=#literal\r\nURL=https://example.org/?a=b#part\t# end\n" +
		"SINGLE= '  中文 # \" =  '   # comment\n" +
		"DOUBLE=\" \t ' # \"\t# comment\n" +
		"API_KEY=${secret.DOCS}\n" +
		"LITERAL=\"$HOME $(echo a) \\n \\t \\\\\"\n" +
		"export=ordinary"
	want := []envEntry{
		{"_Flag2", "one=two=="},
		{"EMPTY", ""},
		{"ONLY_COMMENT", ""},
		{"exportFOO", "#literal"},
		{"URL", "https://example.org/?a=b#part"},
		{"SINGLE", "  中文 # \" =  "},
		{"DOUBLE", " \t ' # "},
		{"API_KEY", "${secret.DOCS}"},
		{"LITERAL", "$HOME $(echo a) \\n \\t \\\\"},
		{"export", "ordinary"},
	}
	rows, err := parseEnvFile(text)
	if err != nil || !slices.Equal(rows, want) {
		t.Fatalf("parse mismatch: %#v, %v", rows, err)
	}
	if rows, err := parseEnvFile("\r\n  # X=y\r \t\n"); err != nil || len(rows) != 0 {
		t.Fatal("empty input should allow clearing all entries")
	}
}

func TestIsEnvFilePaste(t *testing.T) {
	for _, text := range []string{
		"A=", " export\t_K2 = value", "note\r# disabled\r\nX=1", "X='unfinished", "PATH=/tmp",
	} {
		if !isEnvFilePaste(text) {
			t.Errorf("missed assignment prefix in %q", text)
		}
	}
	for _, text := range []string{
		"", "first\nsecond", "#X=ignored\r  # export Y=2", "export A", "=value",
		"9KEY=x", "A.B=y", "A-B=x", "A B=1", "https://example.org/?k=v", "note: X=y",
		strings.Repeat("A", 65) + "=x",
	} {
		if isEnvFilePaste(text) {
			t.Errorf("false assignment prefix in %q", text)
		}
	}
}

func checkEnvFileError(t *testing.T, err error, line int) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("第 %d 行", line)) {
		t.Fatalf("missing error on line %d: %v", line, err)
	}
	if strings.Contains(err.Error(), "private-marker") {
		t.Fatal("error exposed input text")
	}
}

func TestParseEnvFileErrors(t *testing.T) {
	for _, bad := range []string{
		"private-marker", "export 1=private-marker", "=private-marker",
		"1KEY=private-marker", "private-marker=x", "A B=private-marker",
		"A='private-marker", "A=\"private-marker\" extra", "A=\"private-marker\"#tail",
		"A=\"private-marker\nB=2\"", "A=private-marker\x1b[2J", "A=private-marker\x00",
	} {
		rows, err := parseEnvFile("OK=1\r\n # comment\r\r\n" + bad)
		if rows != nil {
			t.Fatal("partial parse returned on error")
		}
		checkEnvFileError(t, err, 4)
	}
}

func TestEnvFileDuplicateKey(t *testing.T) {
	_, err := parseEnvFile("# comment\r\nFLAG=private-marker-1\r\n\rexport FLAG=private-marker-2")
	checkEnvFileError(t, err, 4)
	for _, part := range []string{"重复", "FLAG", "第 2 行"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("duplicate message lacks %s: %v", part, err)
		}
	}
	rows := []envEntry{{"FLAG", "private-marker-1"}, {"FLAG", "private-marker-2"}}
	checkEnvFileError(t, validateEnvRows(rows), 2)
	text, err := formatEnvFile(rows)
	checkEnvFileError(t, err, 2)
	if text != "" {
		t.Fatal("formatted a duplicate key")
	}
}

func TestFormatEnvFileRoundTrip(t *testing.T) {
	rows := []envEntry{
		{"ZERO", ""}, {"RAW", "#start=a==b"}, {"SPACES", "  x "}, {"HASH", "x # y"},
		{"DOUBLE", "\"quoted\""}, {"SINGLE", "'x'"}, {"MIXED", "it's \"fine\""},
		{"REF", "${secret.DOCS}"}, {"END", "\t中文\t"},
	}
	want := "ZERO=\nRAW=#start=a==b\nSPACES=\"  x \"\nHASH=\"x # y\"\n" +
		"DOUBLE=\"\"quoted\"\"\nSINGLE=\"'x'\"\nMIXED=it's \"fine\"\n" +
		"REF=${secret.DOCS}\nEND=\"\t中文\t\""
	text, err := formatEnvFile(rows)
	if err != nil || text != want {
		t.Fatalf("unexpected encoding: %q, %v", text, err)
	}
	got, err := parseEnvFile(text)
	if err != nil || !slices.Equal(got, rows) {
		t.Fatalf("round trip changed entries: %v", err)
	}
	if text, err := formatEnvFile(nil); text != "" || err != nil {
		t.Fatal("empty entries should format as empty text")
	}
}

func TestEnvFileInnerQuotes(t *testing.T) {
	rows := []envEntry{{"JSON", `{"raw":"example # value"}`}, {"TXT", " a'b\"c "}, {"HASH", "foo\" #bar"}, {"export", "one"}}
	text, err := formatEnvFile(rows)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseEnvFile(text)
	if err != nil || !slices.Equal(rows, got) {
		t.Fatalf("lost literal quotes or hash: %v", err)
	}
	got, err = parseEnvFile("export =x\nALT=\"abc\"def\" # comment")
	if err != nil || !slices.Equal(got, []envEntry{{"export", "x"}, {"ALT", "abc\"def"}}) {
		t.Fatal("embedded quotes and plain export key must round-trip", err)
	}
}

func TestFormatEnvFileRejectsLoss(t *testing.T) {
	for _, value := range []string{
		"a\" #b' #c", " x' # z\" # y",
		"\nB=2", "\rB=2", "\r\n", "\x00", "\x1b[2J", "\b", "\x7f", "\u009b",
		"\u202e", "\u2066", "\u2028", "\u2029", "\xff",
	} {
		rows := []envEntry{{"OK", "1"}, {"BAD", value + "private-marker"}}
		before := slices.Clone(rows)
		text, err := formatEnvFile(rows)
		checkEnvFileError(t, err, 2)
		if text != "" || !slices.Equal(rows, before) {
			t.Fatal("conversion failure must preserve the original rows and return no text")
		}
	}
	for _, key := range []string{"", " A", "A=B", "A\nB", "private-marker"} {
		text, err := formatEnvFile([]envEntry{{key, "private-marker"}})
		checkEnvFileError(t, err, 1)
		if text != "" {
			t.Fatal("invalid key produced output")
		}
	}
}

func FuzzEnvFileRoundTrip(f *testing.F) {
	for _, text := range []string{
		"", "export K=foo\r\n# comment\rB=", "X='a # b'\t# end", "Y=\" ' \"",
		"Z=#literal", "A=1\nA=2", "A=broken\x1b", "export=export",
	} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		rows, err := parseEnvFile(text)
		if err != nil {
			return
		}
		if len(rows) > 0 && !isEnvFilePaste(text) {
			t.Fatal("assignment missed during paste detection")
		}
		encoded, err := formatEnvFile(rows)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseEnvFile(encoded)
		if err != nil || !slices.Equal(got, rows) {
			t.Fatal("parsed rows changed on round trip")
		}
	})
}

func TestValidateEnvRows(t *testing.T) {
	good := []envEntry{
		{"A", ""}, {"a", "different"}, {"A2", "line one\nline two"},
		{"API_KEY", "${secret.KEY}"}, {"AUTHORIZATION", "Bearer ${secret.KEY}"},
		{"MAX_TOKENS", "500"}, {strings.Repeat("K", 64), strings.Repeat("a", 16384)},
	}
	if err := validateEnvRows(good); err != nil {
		t.Fatal(err)
	}
	if err := validateEnvRows(nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []envEntry{
		{}, {" a ", "x"}, {"private-marker", "x"}, {strings.Repeat("K", 65), ""},
		{"pAtH", "private-marker"}, {"Baton_x", "private-marker"}, {"LD_X", ""},
		{"TOKEN", "private-marker"}, {"PASSWORD", ""}, {"API_KEY", "prefix${secret.KEY}"},
		{"X", "${private-marker}"}, {"X", "${secret.1KEY}"}, {"X", "private-marker\x00"},
		{"X", strings.Repeat("a", 16385)}, {"X", "\xff"},
	} {
		checkEnvFileError(t, validateEnvRows([]envEntry{{"OK", "1"}, bad}), 2)
	}
	rows := make([]envEntry, 257)
	for i := range rows {
		rows[i].Key = fmt.Sprintf("FIELD_%d", i)
	}
	if err := validateEnvRows(rows[:256]); err != nil {
		t.Fatal(err)
	}
	checkEnvFileError(t, validateEnvRows(rows), 257)
}
